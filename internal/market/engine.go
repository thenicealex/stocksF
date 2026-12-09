package market

import (
	"context"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxConcurrentFetches = 6
	perSymbolTimeout     = 10 * time.Second
	refreshTimeout       = 25 * time.Second
	rateLimitBackoff     = 30 * time.Second
	maxThrottleBackoff   = 5 * time.Minute
)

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

	refreshMu sync.Mutex // one refresh at a time
}

// New creates an engine. A nil client gets a conservative default.
func New(interval time.Duration, client *http.Client) *Engine {
	if interval <= 0 {
		interval = 60 * time.Second
	}
	e := &Engine{
		interval:  interval,
		fetcher:   NewHTTPFetcher(client),
		snap:      Snapshot{BySymbol: map[string]Quote{}},
		watchlist: []string{},
	}
	e.SetSymbols(nil)
	return e
}

// SetFetcher swaps the data source (used by tests and offline mode).
func (e *Engine) SetFetcher(f Fetcher) {
	if f == nil {
		return
	}
	e.mu.Lock()
	e.fetcher = f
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
	e.watchlist, e.symbols = watch, all
	e.mu.Unlock()
}

// SetInterval changes the auto-refresh cadence; the running loop picks it
// up after its next tick.
func (e *Engine) SetInterval(d time.Duration) {
	if d < 5*time.Second {
		d = 5 * time.Second
	}
	e.mu.Lock()
	e.interval = d
	e.mu.Unlock()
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

// Run refreshes once immediately, then on the configured interval until
// ctx is cancelled. It is meant to be started in its own goroutine.
func (e *Engine) Run(ctx context.Context) {
	e.refresh(ctx, true)
	current := e.Interval()
	ticker := time.NewTicker(current)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		e.refresh(ctx, true)
		if d := e.Interval(); d != current {
			current = d
			ticker.Reset(current)
		}
	}
}

// Refresh performs one concurrent fetch pass. It is the manual trigger, so
// it deliberately ignores the automatic throttle backoff: pressing Refresh
// always gets one attempt. Overlapping calls are dropped rather than queued.
func (e *Engine) Refresh(ctx context.Context) { e.refresh(ctx, false) }

// refresh is the shared implementation. respectBackoff applies only to the
// automatic ticker; a sustained 403/429 geo block escalates the pause so a
// menu bar agent stays idle instead of hammering the endpoint every minute.
func (e *Engine) refresh(ctx context.Context, respectBackoff bool) {
	if !e.refreshMu.TryLock() {
		return
	}
	defer e.refreshMu.Unlock()

	e.mu.RLock()
	if respectBackoff && time.Now().Before(e.backoffUntil) {
		e.mu.RUnlock()
		return
	}
	symbols := append([]string(nil), e.symbols...)
	watchlist := append([]string(nil), e.watchlist...)
	fetcher := e.fetcher
	previous := e.snap.Clone()
	e.mu.RUnlock()

	if ctx.Err() != nil || len(symbols) == 0 {
		return
	}
	fetchCtx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	type result struct {
		symbol string
		quote  Quote
		err    error
	}
	results := make(chan result, len(symbols))
	sem := make(chan struct{}, maxConcurrentFetches)
	var wg sync.WaitGroup
	for _, symbol := range symbols {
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
			q, err := fetcher.Fetch(one, sym)
			results <- result{symbol: sym, quote: q, err: err}
		}(symbol)
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	bySymbol := make(map[string]Quote, len(symbols))
	errors := 0
	throttled := false
	now := time.Now()
	for r := range results {
		q := r.quote
		if r.err != nil || !validPrice(q.Price) {
			errors++
			if isRateLimit(r.err) {
				throttled = true
			}
			if cached, ok := previous.BySymbol[r.symbol]; ok {
				cached.Stale = true
				cached.Err = errorText(r.err)
				bySymbol[r.symbol] = cached
			} else {
				q = DemoQuote(r.symbol, now)
				q.Err = errorText(r.err)
				bySymbol[r.symbol] = q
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
	}

	quotes := make([]Quote, 0, len(watchlist))
	for _, sym := range watchlist {
		if q, ok := bySymbol[sym]; ok {
			quotes = append(quotes, q)
		}
	}
	updated := now
	if errors == len(symbols) && !previous.Updated.IsZero() {
		updated = previous.Updated
	}
	snap := Snapshot{
		Quotes:   quotes,
		BySymbol: bySymbol,
		Updated:  updated,
		Errors:   errors,
		Offline:  len(symbols) > 0 && errors == len(symbols),
	}

	// Opt-in diagnostics for a headless menu bar app: STOCKSF_DEBUG logs
	// which feeds failed on each refresh, so a rate-limit burst is easy to
	// tell apart from a parsing regression.
	if errors > 0 && os.Getenv("STOCKSF_DEBUG") != "" {
		log.Printf("stocksF: %d/%d quotes failed", errors, len(symbols))
		failed := make([]string, 0, errors)
		for sym, q := range bySymbol {
			if q.Stale {
				failed = append(failed, sym+"="+q.Err)
			}
		}
		sort.Strings(failed)
		for _, line := range failed {
			log.Printf("stocksF:   %s", line)
		}
	}

	e.mu.Lock()
	e.snap = snap.Clone()
	// A systemic failure is an explicit 403/429 or more than half the
	// instruments failing (timeouts during a geo block look like that).
	// One bad symbol alone must not pause the whole agent.
	systemic := throttled || errors >= (len(symbols)+1)/2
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
	subs := make([]func(Snapshot), len(e.subs))
	copy(subs, e.subs)
	e.mu.Unlock()

	for _, fn := range subs {
		fn(snap.Clone())
	}
}

// isRateLimit covers both explicit rate limiting (429) and Yahoo's
// intermittent mainland-China geo block (403), which behaves the same way:
// retrying immediately never helps, backing off does.
func isRateLimit(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "429") || strings.Contains(s, "rate limited") ||
		strings.Contains(s, "HTTP 403")
}

func errorText(err error) string {
	if err == nil {
		return "no data"
	}
	return err.Error()
}
