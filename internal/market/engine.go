package market

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"stocksf/internal/config"
)

const (
	maxConcurrentFetches = 6
	perSymbolTimeout     = 10 * time.Second
	refreshTimeout       = 25 * time.Second
	rateLimitBackoff     = 30 * time.Second
	maxThrottleBackoff   = 5 * time.Minute
	maxDiagnostics       = 64
	clientTimeout        = 12 * time.Second
	cacheSaveMinInterval = 60 * time.Second
)

type pubItem struct {
	snap    Snapshot
	subs    []func(Snapshot)
	shallow bool
}

type manualBatch struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	waiters int
	started bool
}

// proxySwitch lets SetProxy install a freshly built transport while the
// engine's *http.Client stays stable (search and the UI hold that pointer).
// http.Transport is concurrency-safe; the switch only guards the pointer.
type proxySwitch struct {
	mu      sync.RWMutex
	current http.RoundTripper
}

func (s *proxySwitch) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.RLock()
	rt := s.current
	s.mu.RUnlock()
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(req)
}

func (s *proxySwitch) swap(tr http.RoundTripper) {
	s.mu.Lock()
	previous := s.current
	s.current = tr
	s.mu.Unlock()
	if closer, ok := previous.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// Engine fetches every instrument concurrently and publishes immutable
// snapshots. All of its state is guarded; nothing here touches the UI.
type Engine struct {
	mu                   sync.RWMutex
	snap                 Snapshot
	symbols              []string // watchlist + converter rate symbols, de-duplicated
	watchlist            []string
	interval             time.Duration
	subs                 []func(Snapshot)
	fetcher              Fetcher
	backoffUntil         time.Time
	consecutiveThrottles int

	// v0.3: proxy routing, disk cache and provenance.
	client        *http.Client
	switcher      *proxySwitch
	proxyState    string
	proxyMode     string
	proxyCustom   string
	cachePath     string
	cached        bool // quotes currently in memory came from the disk cache
	customFetcher bool // SetFetcher installed a test/source-specific fetcher

	// v0.4: hybrid WebSocket streaming + lifecycle-aware smart polling.
	suspended             bool
	foreground            bool
	smartPower            bool
	wsEnabled             bool
	intervalCh            chan struct{}
	lastRESTFetch         map[string]time.Time
	wsEndpoints           []string
	wsEndpointsSet        bool
	wsFuturesEndpoints    []string
	wsFuturesEndpointsSet bool
	wsConnected           bool
	wsReconnecting        bool
	wsSpotConnected       bool
	wsSpotReconnecting    bool
	wsFuturesConnected    bool
	wsFuturesReconnecting bool
	wsLastTick            map[string]time.Time
	wsLastPublish         time.Time
	wsReload              chan struct{}
	wsFuturesReload       chan struct{}
	wsPingInterval        time.Duration
	wsReadTimeout         time.Duration
	wsBackoffInit         time.Duration
	wsBackoffMax          time.Duration
	wsPublishGap          time.Duration

	// Monotonic snapshot sequence & ordered subscriber publication queue.
	nextSeq       uint64
	pubQueue      []pubItem
	pubMu         sync.Mutex
	lastCacheSave time.Time
	cacheMu       sync.Mutex

	// Coalesced refresh scheduling: one refresh pass runs at a time, while
	// overlapping manual Refresh requests coalesce into a single follow-up pass.
	runCtx         context.Context
	pendingMu      sync.Mutex
	refreshRunning bool
	pendingManual  *manualBatch
}

// enqueuePublishLocked stamps e.snap with the next monotonic sequence number
// and queues an ordered delivery to current subscribers. Caller holds e.mu.Lock().
func (e *Engine) enqueuePublishLocked(shallow bool) {
	e.nextSeq++
	e.snap.Seq = e.nextSeq
	if len(e.subs) == 0 {
		return
	}
	var queued Snapshot
	if shallow {
		queued = e.snap.shallowClone()
	} else {
		queued = e.snap.Clone()
	}
	subs := make([]func(Snapshot), len(e.subs))
	copy(subs, e.subs)
	e.pubQueue = append(e.pubQueue, pubItem{
		snap:    queued,
		subs:    subs,
		shallow: shallow,
	})
}

// drainPublications delivers queued snapshots in strict Seq order outside e.mu,
// guaranteeing subscribers never observe stale out-of-order updates.
func (e *Engine) drainPublications() {
	e.pubMu.Lock()
	defer e.pubMu.Unlock()
	for {
		e.mu.Lock()
		if len(e.pubQueue) == 0 {
			e.mu.Unlock()
			return
		}
		item := e.pubQueue[0]
		copy(e.pubQueue, e.pubQueue[1:])
		e.pubQueue[len(e.pubQueue)-1] = pubItem{}
		e.pubQueue = e.pubQueue[:len(e.pubQueue)-1]
		e.mu.Unlock()

		for _, fn := range item.subs {
			if item.shallow {
				fn(item.snap.shallowClone())
			} else {
				fn(item.snap.Clone())
			}
		}
	}
}

// diagnosticFetcher is the optional richer Fetcher contract. Chain
// implements it; hand-written test fetchers just implement Fetch.
type diagnosticFetcher interface {
	FetchWithDiagnostics(ctx context.Context, symbol string) (Quote, []Diagnostic, error)
}

// New creates an engine. A nil client gets the proxy-aware default client;
// an explicitly supplied client has its transport wrapped so SetProxy can
// still re-route it without changing the pointer handed to the UI.
func New(interval time.Duration, client *http.Client) *Engine {
	e, err := NewWithProxy(interval, config.ProxySystem, "")
	if err != nil {
		// system mode never fails today, but startup must never die on a
		// proxy configuration error.
		e, _ = NewWithProxy(interval, config.ProxyDirect, "")
	}
	if client != nil {
		base := client.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		sw := &proxySwitch{current: base}
		injected := *client
		injected.Transport = sw
		e.mu.Lock()
		e.client = &injected
		e.switcher = sw
		e.proxyState = "direct"
		e.snap.ProxyState = "direct"
		e.fetcher = NewChain(&injected)
		e.mu.Unlock()
	}
	return e
}

// NewWithProxy builds an engine with an explicit proxy mode
// (config.ProxySystem / ProxyCustom / ProxyDirect) and custom URL. It
// returns a descriptive error for an invalid custom URL.
func NewWithProxy(interval time.Duration, mode, customURL string) (*Engine, error) {
	tr, state, err := BuildTransport(mode, customURL)
	if err != nil {
		return nil, err
	}
	sw := &proxySwitch{current: tr}
	client := &http.Client{Transport: sw, Timeout: clientTimeout}
	return newEngine(interval, client, sw, state, normalizeMode(mode), customURL), nil
}

func newEngine(interval time.Duration, client *http.Client, sw *proxySwitch,
	state, mode, custom string) *Engine {
	if interval <= 0 {
		interval = 60 * time.Second
	}
	if client == nil {
		client = DefaultHTTPClient()
	}
	e := &Engine{
		interval:           interval,
		fetcher:            NewChain(client),
		client:             client,
		switcher:           sw,
		proxyState:         state,
		proxyMode:          mode,
		proxyCustom:        custom,
		snap:               Snapshot{BySymbol: map[string]Quote{}},
		watchlist:          []string{},
		smartPower:         true,
		wsEnabled:          true,
		lastRESTFetch:      make(map[string]time.Time),
		wsEndpoints:        append([]string(nil), defaultBinanceWSEndpoints...),
		wsFuturesEndpoints: append([]string(nil), defaultBinanceFuturesWSEndpoints...),
		wsLastTick:         make(map[string]time.Time),
		wsReload:           make(chan struct{}, 1),
		wsFuturesReload:    make(chan struct{}, 1),
		intervalCh:         make(chan struct{}, 1),
		runCtx:             context.Background(),
	}
	e.snap.ProxyState = state
	e.SetSymbols(nil)
	return e
}

func normalizeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case config.ProxyCustom:
		return config.ProxyCustom
	case config.ProxyDirect:
		return config.ProxyDirect
	default:
		return config.ProxySystem
	}
}

// SetProxy rebuilds the transport in place, updates ProxyState and clears
// the escalating backoff so the next refresh immediately uses the new route.
func (e *Engine) SetProxy(mode, customURL string) error {
	tr, state, err := BuildTransport(mode, customURL)
	if err != nil {
		return err
	}
	e.mu.Lock()
	if e.switcher != nil {
		e.switcher.swap(tr)
	} else {
		e.client = &http.Client{Transport: tr, Timeout: clientTimeout}
		if !e.customFetcher {
			e.fetcher = NewChain(e.client)
		}
	}
	e.proxyState = state
	e.proxyMode = normalizeMode(mode)
	e.proxyCustom = customURL
	e.snap.ProxyState = state
	e.backoffUntil = time.Time{}
	e.consecutiveThrottles = 0
	fetcher := e.fetcher
	e.enqueuePublishLocked(true)
	e.mu.Unlock()
	if rs, ok := fetcher.(interface{ ResetSession() }); ok {
		rs.ResetSession()
	}
	e.signalWS()
	e.drainPublications()
	return nil
}

// refreshSystemProxy re-probes system proxy settings (env + macOS scutil) when
// running in ProxySystem mode, swapping the transport if the active route changed
// (e.g. user toggled VPN/Clash or woke from sleep).
func (e *Engine) refreshSystemProxy() {
	e.mu.RLock()
	mode := e.proxyMode
	prevState := e.proxyState
	custom := e.customFetcher
	e.mu.RUnlock()
	if mode != config.ProxySystem || custom {
		return
	}
	tr, state, err := BuildTransport(config.ProxySystem, "")
	if err != nil || state == prevState {
		return
	}
	e.mu.Lock()
	if e.proxyMode != config.ProxySystem {
		e.mu.Unlock()
		return
	}
	if e.switcher != nil {
		e.switcher.swap(tr)
	}
	e.proxyState = state
	e.snap.ProxyState = state
	e.backoffUntil = time.Time{}
	e.consecutiveThrottles = 0
	fetcher := e.fetcher
	e.enqueuePublishLocked(true)
	e.mu.Unlock()
	if rs, ok := fetcher.(interface{ ResetSession() }); ok {
		rs.ResetSession()
	}
	e.signalWS()
	e.drainPublications()
}

// ProxyState is the human-readable route shown in the diagnostics panel.
func (e *Engine) ProxyState() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.proxyState == "" {
		return "direct"
	}
	return e.proxyState
}

// HTTPClient exposes the engine's proxy-aware client so symbol search uses
// exactly the same route as quotes. The pointer stays stable across
// SetProxy calls.
func (e *Engine) HTTPClient() *http.Client {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.client
}

// SetFetcher swaps the data source (used by tests and offline mode).
// While a custom fetcher is installed the provider chain defers to it.
func (e *Engine) SetFetcher(f Fetcher) {
	if f == nil {
		return
	}
	e.mu.Lock()
	e.fetcher = f
	e.customFetcher = true
	e.mu.Unlock()
}

// SetSymbols replaces the watchlist. Converter rate symbols are always
// fetched too, so changing the watchlist never breaks the converter.
func (e *Engine) SetSymbols(symbols []string) {
	seen := map[string]bool{}
	all := make([]string, 0, len(symbols)+len(RateSymbols()))
	watch := make([]string, 0, len(symbols))
	add := func(s string) {
		s = NormalizeSymbol(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		all = append(all, s)
	}
	for _, s := range symbols {
		s = NormalizeSymbol(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		watch = append(watch, s)
		all = append(all, s)
	}
	for _, s := range RateSymbols() {
		add(s)
	}
	e.mu.Lock()
	spotWSChanged := !sameWSSymbolSet(e.symbols, all)
	futuresWSChanged := !sameFuturesWSSymbolSet(e.symbols, all)
	e.watchlist, e.symbols = watch, all
	if len(e.snap.Quotes) > 0 || len(e.snap.BySymbol) > 0 {
		bySym := make(map[string]Quote, len(e.snap.BySymbol)+len(e.snap.Quotes))
		for k, q := range e.snap.BySymbol {
			bySym[k] = q
		}
		for _, q := range e.snap.Quotes {
			bySym[q.Symbol] = q
		}
		ordered := make([]Quote, 0, len(watch))
		for _, sym := range watch {
			if q, ok := bySym[sym]; ok {
				ordered = append(ordered, q)
			}
		}
		kept := make(map[string]Quote, len(all))
		for _, sym := range all {
			if q, ok := bySym[sym]; ok {
				kept[sym] = q
			}
		}
		e.snap.Quotes = ordered
		e.snap.BySymbol = kept
	}
	for sym := range e.wsLastTick {
		if !seen[sym] {
			delete(e.wsLastTick, sym)
		}
	}
	for sym := range e.lastRESTFetch {
		if !seen[sym] {
			delete(e.lastRESTFetch, sym)
		}
	}
	e.mu.Unlock()
	if spotWSChanged {
		e.signalSpotWS()
	}
	if futuresWSChanged {
		e.signalFuturesWS()
	}
}

// sameFuturesWSSymbolSet reports whether two symbol lists contain the exact
// same set of USDT-margined perpetual futures symbols (ignoring order).
func sameFuturesWSSymbolSet(a, b []string) bool {
	setA := make(map[string]struct{})
	for _, s := range a {
		if IsCryptoFutures(s) {
			setA[s] = struct{}{}
		}
	}
	seenB := make(map[string]struct{}, len(setA))
	for _, s := range b {
		if !IsCryptoFutures(s) {
			continue
		}
		if _, ok := seenB[s]; ok {
			continue
		}
		seenB[s] = struct{}{}
		if _, ok := setA[s]; !ok {
			return false
		}
	}
	return len(seenB) == len(setA)
}

// sameWSSymbolSet reports whether two symbol lists contain the exact same set
// of streamable crypto symbols (ignoring order), so pure watchlist reorders
// do not tear down and reconnect the live WebSocket stream.
func sameWSSymbolSet(a, b []string) bool {
	setA := make(map[string]struct{})
	for _, s := range a {
		if isStreamableCrypto(s) {
			setA[s] = struct{}{}
		}
	}
	seenB := make(map[string]struct{}, len(setA))
	for _, s := range b {
		if !isStreamableCrypto(s) {
			continue
		}
		if _, ok := seenB[s]; ok {
			continue
		}
		seenB[s] = struct{}{}
		if _, ok := setA[s]; !ok {
			return false
		}
	}
	return len(seenB) == len(setA)
}

const foregroundRefreshInterval = 5 * time.Second

// SetInterval changes the auto-refresh cadence and immediately wakes the
// running loop so shorter intervals take effect without waiting for the
// previous ticker to expire.
func (e *Engine) SetInterval(d time.Duration) {
	if d < 5*time.Second {
		d = 5 * time.Second
	}
	e.mu.Lock()
	e.interval = d
	e.mu.Unlock()
	e.signalInterval()
}

// Context returns the lifecycle context bound to Run(ctx), falling back to
// context.Background() when Run has not been started (e.g. unit tests).
func (e *Engine) Context() context.Context {
	e.mu.RLock()
	ctx := e.runCtx
	e.mu.RUnlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// SetForeground boosts REST polling to 5s while the flyout popover is open
// and relaxes back to the configured background interval when closed.
func (e *Engine) SetForeground(active bool) {
	now := time.Now()
	e.mu.Lock()
	changed := e.foreground != active
	e.foreground = active
	updated := e.snap.Updated
	suspended := e.suspended
	backedOff := now.Before(e.backoffUntil)
	ctx := e.runCtx
	e.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if changed {
		e.signalInterval()
	}
	if active && !suspended && !backedOff && (updated.IsZero() || now.Sub(updated) >= 3*time.Second) {
		go e.refreshMode(ctx, refreshLightweight)
	}
}

func (e *Engine) effectiveInterval() time.Duration {
	e.mu.RLock()
	d := e.interval
	fg := e.foreground
	e.mu.RUnlock()
	if fg && d > foregroundRefreshInterval {
		return foregroundRefreshInterval
	}
	return d
}

func (e *Engine) signalInterval() {
	if e.intervalCh == nil {
		return
	}
	select {
	case e.intervalCh <- struct{}{}:
	default:
	}
}

func (e *Engine) Interval() time.Duration {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.interval
}

// Snapshot returns a deep copy, safe for any goroutine to hold.
func (e *Engine) Snapshot() Snapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.snap.Clone()
}

// Subscribe registers a callback invoked on the engine goroutine after
// every refresh. Subscribers must not block; MyGo's RunOnMain is async.
func (e *Engine) Subscribe(fn func(Snapshot)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.subs = append(e.subs, fn)
	e.mu.Unlock()
}

// Suspend pauses background REST polling and disconnects the crypto WebSocket
// stream while the Mac is asleep. It is a no-op when Smart Power Saving is off.
func (e *Engine) Suspend() {
	e.mu.Lock()
	if !e.smartPower {
		e.mu.Unlock()
		return
	}
	e.suspended = true
	e.mu.Unlock()
	e.signalWS()
}

// IsSuspended reports whether background polling is currently paused for sleep.
func (e *Engine) IsSuspended() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.suspended
}

// Resume re-enables polling and WebSocket streaming after Mac wake, clearing
// any sleep-induced throttle backoff and triggering an immediate lightweight
// refresh when data is older than the configured interval.
func (e *Engine) Resume(ctx context.Context) {
	e.mu.Lock()
	e.suspended = false
	e.backoffUntil = time.Time{}
	e.consecutiveThrottles = 0
	e.mu.Unlock()
	e.signalWS()
	go func() {
		e.refreshSystemProxy()
		e.RefreshIfStale(ctx)
	}()
}

// RefreshIfStale performs an immediate lightweight refresh when the current
// snapshot is empty, cached, offline, missing a symbol, or older than the
// configured refresh interval. It returns true when a refresh was triggered.
func (e *Engine) RefreshIfStale(ctx context.Context) bool {
	now := time.Now()
	e.mu.RLock()
	if e.suspended || now.Before(e.backoffUntil) {
		e.mu.RUnlock()
		return false
	}
	stale := len(e.snap.BySymbol) == 0 || e.snap.Offline || e.snap.Cached ||
		e.snap.Updated.IsZero() || now.Sub(e.snap.Updated) >= e.interval
	if !stale {
		for _, sym := range e.symbols {
			q, ok := e.snap.BySymbol[sym]
			if !ok || q.Stale {
				stale = true
				break
			}
		}
	}
	e.mu.RUnlock()
	if !stale {
		return false
	}
	e.refreshMode(ctx, refreshLightweight)
	return true
}

// closedMarketInterval returns the slowed cadence used for instruments whose
// market session is currently SessionClosed.
func closedMarketInterval(base time.Duration) time.Duration {
	d := base * 5
	if d < 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

// Run starts the crypto WebSocket stream alongside the lifecycle-aware REST
// poller until ctx is cancelled. It is meant to be started in its own goroutine.
func (e *Engine) Run(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.runCtx = runCtx
	e.mu.Unlock()
	defer cancel()

	go e.runCryptoStream(runCtx)
	go e.runFuturesStream(runCtx)
	e.refreshMode(runCtx, refreshAutomatic)
	current := e.effectiveInterval()
	ticker := time.NewTicker(current)
	defer ticker.Stop()
	for {
		select {
		case <-runCtx.Done():
			return
		case <-e.intervalCh:
			if d := e.effectiveInterval(); d != current {
				current = d
				ticker.Reset(current)
			}
			continue
		case <-ticker.C:
		}
		e.refreshMode(runCtx, refreshAutomatic)
		if d := e.effectiveInterval(); d != current {
			current = d
			ticker.Reset(current)
		}
	}
}

// Refresh performs one full concurrent fetch pass. It is the manual trigger,
// so it ignores automatic throttle backoff, closed-market slowdown, and WS
// skip: pressing Refresh always gets a fresh attempt for every symbol.
func (e *Engine) Refresh(ctx context.Context) { e.refreshMode(ctx, refreshManual) }

// RefreshAuto runs one lifecycle-aware automatic poll pass (respecting sleep
// suspension, closed-market slowdown, active WebSocket streams, and backoff).
func (e *Engine) RefreshAuto(ctx context.Context) { e.refreshMode(ctx, refreshAutomatic) }

func (e *Engine) refresh(ctx context.Context, respectBackoff bool) {
	if respectBackoff {
		e.refreshMode(ctx, refreshAutomatic)
		return
	}
	e.refreshMode(ctx, refreshManual)
}

type refreshKind int

const (
	refreshManual refreshKind = iota
	refreshAutomatic
	refreshLightweight
)

// refreshMode coordinates manual, automatic, and wake/flyout-open lightweight
// refreshes. Overlapping automatic/lightweight passes are dropped, while
// overlapping manual refreshes coalesce into one immediate follow-up pass.
func (e *Engine) refreshMode(ctx context.Context, kind refreshKind) {
	if ctx.Err() != nil {
		return
	}

	e.pendingMu.Lock()
	if e.refreshRunning {
		if kind != refreshManual {
			e.pendingMu.Unlock()
			return
		}
		b := e.pendingManual
		if b == nil {
			bCtx, bCancel := context.WithCancel(e.Context())
			b = &manualBatch{
				ctx:    bCtx,
				cancel: bCancel,
				done:   make(chan struct{}),
			}
			e.pendingManual = b
		}
		b.waiters++
		e.pendingMu.Unlock()

		select {
		case <-b.done:
			return
		case <-ctx.Done():
			e.pendingMu.Lock()
			b.waiters--
			cancelBatch := b.waiters <= 0
			if cancelBatch && !b.started && e.pendingManual == b {
				e.pendingManual = nil
			}
			e.pendingMu.Unlock()
			if cancelBatch {
				b.cancel()
			}
			return
		}
	}
	e.refreshRunning = true
	e.pendingMu.Unlock()

	e.runRefreshPass(ctx, kind)

	for {
		e.pendingMu.Lock()
		b := e.pendingManual
		if b == nil {
			e.refreshRunning = false
			e.pendingMu.Unlock()
			return
		}
		e.pendingManual = nil
		b.started = true
		e.pendingMu.Unlock()

		e.runRefreshPass(b.ctx, refreshManual)
		b.cancel()
		close(b.done)
	}
}

func (e *Engine) runRefreshPass(ctx context.Context, kind refreshKind) {
	nowStart := time.Now()
	e.mu.RLock()
	if kind != refreshManual {
		if e.suspended || nowStart.Before(e.backoffUntil) {
			e.mu.RUnlock()
			return
		}
	}
	symbols := append([]string(nil), e.symbols...)
	fetcher := e.fetcher
	previous := e.snap.shallowClone()
	proxyState := e.proxyState
	customFetcher := e.customFetcher
	interval := e.interval
	smartPower := e.smartPower
	wsConnected := e.wsConnected
	wsSpotConnected := e.wsSpotConnected || (e.wsConnected && !e.wsFuturesConnected)
	wsFuturesConnected := e.wsFuturesConnected
	wsTicks := make(map[string]time.Time, len(e.wsLastTick))
	for k, v := range e.wsLastTick {
		wsTicks[k] = v
	}
	lastREST := make(map[string]time.Time, len(e.lastRESTFetch))
	for k, v := range e.lastRESTFetch {
		lastREST[k] = v
	}
	e.mu.RUnlock()

	if ctx.Err() != nil || len(symbols) == 0 {
		return
	}

	// Decide which symbols actually need a REST call on this pass.
	toFetch := make([]string, 0, len(symbols))
	preserved := make(map[string]Quote)
	closedCadence := closedMarketInterval(interval)
	wsFreshWindow := min(interval, 30*time.Second)
	if kind == refreshLightweight {
		wsFreshWindow = 10 * time.Second
	}

	for _, sym := range symbols {
		prev, hasPrev := previous.BySymbol[sym]
		if kind != refreshManual && hasPrev && !prev.Stale && prev.Err == "" {
			// Skip redundant REST polling for crypto symbols actively receiving
			// live Binance WebSocket ticks (periodically refresh candle history).
			if (wsSpotConnected && isStreamableCrypto(sym)) ||
				(wsFuturesConnected && IsCryptoFutures(sym)) ||
				(wsConnected && isStreamableCrypto(sym)) {
				tickAt := wsTicks[sym]
				restAt := lastREST[sym]
				if !tickAt.IsZero() && nowStart.Sub(tickAt) <= wsFreshWindow &&
					!restAt.IsZero() && nowStart.Sub(restAt) < wsHistoryRefreshTTL {
					preserved[sym] = prev
					continue
				}
			}
			// Slow down background REST polling for closed markets (Smart Power).
			if smartPower && kind == refreshAutomatic && prev.Session == SessionClosed {
				restAt := lastREST[sym]
				if !restAt.IsZero() && nowStart.Sub(restAt) < closedCadence {
					preserved[sym] = prev
					continue
				}
			}
		}
		toFetch = append(toFetch, sym)
	}

	// Nothing needed a REST request on this automatic/lightweight pass.
	if len(toFetch) == 0 {
		return
	}

	fetchCtx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	type result struct {
		symbol string
		quote  Quote
		diags  []Diagnostic
		err    error
	}
	results := make(chan result, len(toFetch))
	sem := make(chan struct{}, maxConcurrentFetches)
	var wg sync.WaitGroup
	for _, symbol := range toFetch {
		wg.Add(1)
		go func(sym string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-fetchCtx.Done():
				results <- result{symbol: sym, err: fetchCtx.Err()}
				return
			}
			defer func() { <-sem }()
			one, oneCancel := context.WithTimeout(fetchCtx, perSymbolTimeout)
			defer oneCancel()
			q, diags, err := fetchOne(fetcher, one, sym)
			results <- result{symbol: sym, quote: q, diags: diags, err: err}
		}(symbol)
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	bySymbol := make(map[string]Quote, len(symbols))
	for sym, q := range preserved {
		bySymbol[sym] = q
	}
	diagnostics := make([]Diagnostic, 0, len(toFetch)*2)
	errors := 0
	throttled := false
	now := time.Now()
	fetchedOK := make([]string, 0, len(toFetch))
	for r := range results {
		q := r.quote
		if r.err != nil || !validPrice(q.Price) {
			errors++
			if isRateLimit(r.err) {
				throttled = true
			}
			diagnostics = append(diagnostics, r.diags...)
			if len(r.diags) == 0 {
				diagnostics = append(diagnostics, Diagnostic{
					Symbol: r.symbol, Provider: "engine",
					Status: statusOf(r.err), Reason: errorText(r.err), At: now,
				})
			}
			// Never fabricate a quote. A previously cached real quote is
			// kept badged Stale; with no cache the symbol is simply absent
			// so the UI shows its empty/error state.
			if cached, ok := previous.BySymbol[r.symbol]; ok {
				cached.Stale = true
				cached.Err = errorText(r.err)
				bySymbol[r.symbol] = cached
			}
			continue
		}
		q.Symbol = r.symbol
		q.Name = DisplayName(r.symbol)
		q.Category = Classify(r.symbol)
		q.Currency = Currency(r.symbol)
		q.Stale = false
		q.Err = ""
		bySymbol[r.symbol] = q
		fetchedOK = append(fetchedOK, r.symbol)
	}

	if len(diagnostics) > maxDiagnostics {
		diagnostics = diagnostics[:maxDiagnostics]
	}

	// Atomically merge any newer WebSocket ticks that arrived while REST was in
	// flight, update engine state, and enqueue an ordered Seq publication in a
	// single write-lock critical section so no WS tick can be overwritten.
	e.mu.Lock()
	activeSet := make(map[string]bool, len(e.symbols))
	for _, s := range e.symbols {
		activeSet[s] = true
	}
	for sym, tickAt := range e.wsLastTick {
		if !tickAt.After(nowStart) || !activeSet[sym] {
			continue
		}
		liveQ, exists := e.snap.BySymbol[sym]
		if !exists || !validPrice(liveQ.Price) {
			continue
		}
		if q, hasREST := bySymbol[sym]; hasREST {
			q.Price = liveQ.Price
			q.Change = liveQ.Change
			q.ChangePct = liveQ.ChangePct
			q.Updated = liveQ.Updated
			q.Stale = false
			q.Err = ""
			if q.History != nil {
				day := trimLiveRange1D(withLiveTick(q.History[Range1D], liveQ.Price, liveQ.Updated), now)
				q.History[Range1D] = day
				if len(day.Points) >= 2 {
					q.Sparkline = day.Downsample(32)
				}
			}
			bySymbol[sym] = q
		} else {
			bySymbol[sym] = cloneQuoteShallow(liveQ)
		}
	}

	quotes := make([]Quote, 0, len(e.watchlist))
	for _, sym := range e.watchlist {
		if q, ok := bySymbol[sym]; ok {
			quotes = append(quotes, q)
		}
	}
	hasFresh := len(preserved) > 0
	if !hasFresh {
		for _, q := range bySymbol {
			if !q.Stale && validPrice(q.Price) {
				hasFresh = true
				break
			}
		}
	}
	updated := now
	if errors == len(toFetch) && !hasFresh && !previous.Updated.IsZero() {
		updated = previous.Updated
	}
	if e.proxyState != "" {
		proxyState = e.proxyState
	}
	snap := Snapshot{
		Quotes:         quotes,
		BySymbol:       bySymbol,
		Updated:        updated,
		Errors:         errors,
		Offline:        len(toFetch) > 0 && errors == len(toFetch) && !hasFresh,
		Diagnostics:    diagnostics,
		ProxyState:     proxyState,
		Cached:         e.cached && errors > 0,
		WSConnected:    e.wsConnected,
		WSReconnecting: e.wsReconnecting,
	}

	e.snap = snap.shallowClone()
	if e.lastRESTFetch == nil {
		e.lastRESTFetch = make(map[string]time.Time)
	}
	for _, sym := range fetchedOK {
		e.lastRESTFetch[sym] = now
	}
	if errors == 0 {
		e.cached = false // live data fully replaced the cache
		e.snap.Cached = false
	}
	// A systemic failure is an explicit 403/429 or more than half the
	// instruments failing (timeouts during a geo block look like that).
	// One bad symbol alone must not pause the whole agent.
	systemic := throttled || errors >= (len(toFetch)+1)/2
	switch {
	case errors == 0:
		e.consecutiveThrottles = 0
		e.backoffUntil = time.Time{}
	case systemic:
		e.consecutiveThrottles++
		shift := min(e.consecutiveThrottles-1, 4)
		backoff := min(rateLimitBackoff*time.Duration(1<<shift), maxThrottleBackoff)
		e.backoffUntil = now.Add(backoff)
	}

	shouldSaveCache := false
	var snapToSave Snapshot
	if errors == 0 && len(bySymbol) > 0 && !customFetcher {
		if kind == refreshManual || e.lastCacheSave.IsZero() || now.Sub(e.lastCacheSave) >= cacheSaveMinInterval {
			e.lastCacheSave = now
			shouldSaveCache = true
			snapToSave = e.snap.shallowClone()
		}
	}
	e.enqueuePublishLocked(true)
	e.mu.Unlock()

	// Opt-in diagnostics for a headless menu bar app: STOCKSF_DEBUG logs
	// which feeds failed on each refresh, so a rate-limit burst is easy to
	// tell apart from a parsing regression.
	if errors > 0 && os.Getenv("STOCKSF_DEBUG") != "" {
		log.Printf("stocksF: %d/%d quotes failed (proxy %s)", errors, len(toFetch), proxyState)
		failed := make([]string, 0, errors)
		for sym, q := range snap.BySymbol {
			if q.Stale {
				failed = append(failed, sym+"="+q.Err)
			}
		}
		sort.Strings(failed)
		for _, line := range failed {
			log.Printf("stocksF:   %s", line)
		}
		for _, d := range diagnostics {
			log.Printf("stocksF:   %s/%s %s", d.Symbol, d.Provider, d.ReasonLabel())
		}
	}

	e.drainPublications()

	if systemic && !customFetcher {
		e.refreshSystemProxy()
	}

	// Persist the last-known-good snapshot outside locks and throttled on
	// background passes. Test fetchers never touch the user's cache directory.
	if shouldSaveCache {
		if path := e.CachePath(); path != "" {
			e.cacheMu.Lock()
			err := SaveSnapshot(path, snapToSave)
			e.cacheMu.Unlock()
			if err != nil && os.Getenv("STOCKSF_DEBUG") != "" {
				log.Printf("stocksF: save cache: %v", err)
			}
		}
	}
}

func fetchOne(f Fetcher, ctx context.Context, symbol string) (Quote, []Diagnostic, error) {
	if df, ok := f.(diagnosticFetcher); ok {
		return df.FetchWithDiagnostics(ctx, symbol)
	}
	q, err := f.Fetch(ctx, symbol)
	return q, nil, err
}

func statusOf(err error) int {
	var se *statusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// isRateLimit covers both explicit rate limiting (429) and Yahoo's
// intermittent geo-blocks (403/451/HTML challenge), which behave the same way:
// retrying immediately never helps, backing off does. It checks structured
// error types first and never matches bare "429" inside URLs (e.g. 0429.HK).
func isRateLimit(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrRateLimited) || errors.Is(err, ErrGeoBlocked) {
		return true
	}
	switch x := err.(type) {
	case *statusError:
		return x.Code == http.StatusTooManyRequests ||
			x.Code == http.StatusForbidden ||
			x.Code == http.StatusUnavailableForLegalReasons
	case *url.Error:
		return isRateLimit(x.Err)
	case interface{ Unwrap() []error }:
		for _, child := range x.Unwrap() {
			if isRateLimit(child) {
				return true
			}
		}
		return false
	case interface{ Unwrap() error }:
		if inner := x.Unwrap(); inner != nil {
			if isRateLimit(inner) {
				return true
			}
			var ue *url.Error
			var se *statusError
			if errors.As(inner, &ue) || errors.As(inner, &se) {
				return false
			}
		}
	}
	s := err.Error()
	return strings.Contains(s, "HTTP 429") ||
		strings.Contains(s, "HTTP 403") ||
		strings.Contains(s, "HTTP 451") ||
		strings.Contains(strings.ToLower(s), "rate limited")
}

func errorText(err error) string {
	if err == nil {
		return "no data"
	}
	return err.Error()
}
