package market

import (
	"context"
	"net/http"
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
	suspended                bool
	foreground               bool
	smartPower               bool
	wsEnabled                bool
	intervalCh               chan struct{}
	lastRESTFetch            map[string]time.Time
	wsEndpoints              []string
	wsEndpointsSet           bool
	wsFuturesEndpoints       []string
	wsFuturesEndpointsSet    bool
	wsOKXFuturesEndpoints    []string
	wsOKXFuturesEndpointsSet bool
	wsConnected              bool
	wsReconnecting           bool
	wsSpotConnected          bool
	wsSpotReconnecting       bool
	wsFuturesConnected       bool
	wsFuturesReconnecting    bool
	wsLastTick               map[string]time.Time
	wsLastPublish            time.Time
	wsReload                 chan struct{}
	wsFuturesReload          chan struct{}
	wsPingInterval           time.Duration
	wsReadTimeout            time.Duration
	wsBackoffInit            time.Duration
	wsBackoffMax             time.Duration
	wsPublishGap             time.Duration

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
		interval:              interval,
		fetcher:               NewChain(client),
		client:                client,
		switcher:              sw,
		proxyState:            state,
		proxyMode:             mode,
		proxyCustom:           custom,
		snap:                  Snapshot{BySymbol: map[string]Quote{}},
		watchlist:             []string{},
		smartPower:            true,
		wsEnabled:             true,
		lastRESTFetch:         make(map[string]time.Time),
		wsEndpoints:           append([]string(nil), defaultBinanceWSEndpoints...),
		wsFuturesEndpoints:    append([]string(nil), defaultBinanceFuturesWSEndpoints...),
		wsOKXFuturesEndpoints: append([]string(nil), defaultOKXFuturesWSEndpoints...),
		wsLastTick:            make(map[string]time.Time),
		wsReload:              make(chan struct{}, 1),
		wsFuturesReload:       make(chan struct{}, 1),
		intervalCh:            make(chan struct{}, 1),
		runCtx:                context.Background(),
	}
	e.snap.ProxyState = state
	e.SetSymbols(nil)
	return e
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
