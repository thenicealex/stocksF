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
)

type manualBatch struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	waiters int
	started bool
}

// diagnosticFetcher is the optional richer Fetcher contract. Chain
// implements it; hand-written test fetchers just implement Fetch.
type diagnosticFetcher interface {
	FetchWithDiagnostics(ctx context.Context, symbol string) (Quote, []Diagnostic, error)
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
