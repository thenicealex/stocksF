package market

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxProviderDiagnostics bounds how much detail one symbol can contribute
// to a snapshot. Each provider contributes its last failed attempt.
const maxProviderDiagnostics = 8

// Chain tries the ordered providers for one symbol and returns the first
// success. All failed attempts become actionable Diagnostics. A
// singleflight-style call map de-duplicates concurrent requests for the
// same symbol, so overlapping refreshes never issue the same request twice.
type Chain struct {
	client    *http.Client
	providers []QuoteProvider

	mu    sync.Mutex
	calls map[string]*chainCall
}

type chainCall struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	finished bool
	quote    Quote
	diags    []Diagnostic
	err      error
}

type chainError struct {
	symbol  string
	reasons []string
	errs    []error
}

func (e *chainError) Error() string {
	return fmt.Sprintf("%s: all providers failed (%s)",
		e.symbol, strings.Join(e.reasons, "; "))
}

func (e *chainError) Unwrap() []error { return e.errs }

// NewChain builds the default provider set. A nil client uses the shared
// system-proxy-aware client.
func NewChain(client *http.Client) *Chain {
	if client == nil {
		client = DefaultHTTPClient()
	}
	crumbs := newCrumbManager(client)
	return &Chain{
		client: client,
		providers: []QuoteProvider{
			&YahooProvider{client: client, crumbs: crumbs},
			&StooqProvider{client: client},
			&FrankfurterProvider{client: client},
			&ExchangeRateProvider{client: client},
			&BinanceProvider{client: client},
			&BinanceFuturesProvider{client: client},
			&OKXFuturesProvider{client: client},
			&CoinGeckoProvider{client: client},
		},
		calls: make(map[string]*chainCall),
	}
}

// Providers returns a copy of the configured providers (tests and the
// diagnostics panel can inspect the chain without mutating it).
func (c *Chain) Providers() []QuoteProvider {
	return c.providerList()
}

// SetProviders replaces the chain's providers (used by unit tests).
func (c *Chain) SetProviders(providers []QuoteProvider) {
	c.mu.Lock()
	c.providers = append([]QuoteProvider(nil), providers...)
	c.mu.Unlock()
}

func (c *Chain) providerList() []QuoteProvider {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]QuoteProvider(nil), c.providers...)
}

// ResetSession clears provider session cookies/crumbs and circuit breakers
// (e.g. after a proxy swap).
func (c *Chain) ResetSession() {
	for _, p := range c.providerList() {
		switch tp := p.(type) {
		case *YahooProvider:
			if tp.crumbs != nil {
				tp.crumbs.Reset()
			}
		case *BinanceFuturesProvider:
			tp.ResetCooldown()
		}
	}
}

// Fetch implements Fetcher for the engine.
func (c *Chain) Fetch(ctx context.Context, symbol string) (Quote, error) {
	q, _, err := c.FetchAt(ctx, symbol, time.Now())
	return q, err
}

// FetchWithDiagnostics implements the engine's optional richer interface.
func (c *Chain) FetchWithDiagnostics(ctx context.Context, symbol string) (Quote, []Diagnostic, error) {
	return c.FetchAt(ctx, symbol, time.Now())
}

// providersFor orders providers by asset class. Fiat goes to the ECB feed
// first (it works without a proxy), crypto to the always-available Binance
// data mirror, and equities to Yahoo with Stooq as the best-effort backup.
// Any remaining Supports() provider is appended so a new feed is never
// silently skipped.
func (c *Chain) providersFor(symbol string) []QuoteProvider {
	var preferred []string
	switch Classify(symbol) {
	case CategoryForex:
		preferred = []string{providerFrankfurter, providerExchange, providerYahoo}
	case CategoryCrypto:
		if IsCryptoFutures(symbol) {
			preferred = []string{providerBinanceFutures, providerOKXFutures}
		} else {
			preferred = []string{providerBinance, providerBinanceFutures, providerOKXFutures, providerCoinGecko, providerYahoo}
		}
	default:
		preferred = []string{providerYahoo, providerStooq}
	}
	all := c.providerList()
	byName := make(map[string]QuoteProvider, len(all))
	for _, p := range all {
		byName[p.Name()] = p
	}
	ordered := make([]QuoteProvider, 0, len(all))
	seen := make(map[string]bool, len(all))
	for _, name := range preferred {
		if p, ok := byName[name]; ok && !seen[name] && p.Supports(symbol) {
			ordered = append(ordered, p)
			seen[name] = true
		}
	}
	for _, p := range all {
		if !seen[p.Name()] && p.Supports(symbol) {
			ordered = append(ordered, p)
			seen[p.Name()] = true
		}
	}
	return ordered
}

// FetchAt resolves one symbol with an explicit clock. Concurrent callers
// for the same symbol share the in-flight call; every caller (leader and
// followers alike) receives a deep copy so no Quote/History map or slice is
// ever shared across goroutines. Underlying provider requests stay alive as
// long as at least one caller's context has not been cancelled.
func (c *Chain) FetchAt(ctx context.Context, symbol string, now time.Time) (Quote, []Diagnostic, error) {
	if err := ctx.Err(); err != nil {
		return Quote{}, nil, err
	}
	c.mu.Lock()
	call, joined := c.calls[symbol]
	if joined {
		call.waiters++
		c.mu.Unlock()
	} else {
		sharedCtx, cancel := context.WithCancel(context.Background())
		call = &chainCall{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		c.calls[symbol] = call
		c.mu.Unlock()

		go func() {
			quote, diags, err := c.fetchProviders(sharedCtx, symbol, now)
			c.mu.Lock()
			call.quote, call.diags, call.err = quote, diags, err
			call.finished = true
			if c.calls[symbol] == call {
				delete(c.calls, symbol)
			}
			close(call.done)
			c.mu.Unlock()
			cancel()
		}()
	}

	select {
	case <-call.done:
		return cloneQuote(call.quote), append([]Diagnostic(nil), call.diags...), call.err
	case <-ctx.Done():
		c.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters <= 0 && !call.finished
		if shouldCancel && c.calls[symbol] == call {
			delete(c.calls, symbol)
		}
		c.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return Quote{}, nil, ctx.Err()
	}
}

func (c *Chain) fetchProviders(ctx context.Context, symbol string, now time.Time) (Quote, []Diagnostic, error) {
	providers := c.providersFor(symbol)
	if len(providers) == 0 {
		return Quote{}, nil, fmt.Errorf("%s: no provider supports this symbol", symbol)
	}
	diags := make([]Diagnostic, 0, len(providers))
	reasons := make([]string, 0, len(providers))
	errs := make([]error, 0, len(providers))
	for _, p := range providers {
		if err := ctx.Err(); err != nil {
			diags = append(diags, Diagnostic{
				Symbol: symbol, Provider: p.Name(), Reason: err.Error(), At: time.Now(),
			})
			errs = append(errs, err)
			reasons = append(reasons, p.Name()+": "+err.Error())
			break
		}
		quote, err := p.Fetch(ctx, symbol, now)
		if err == nil && validPrice(quote.Price) {
			return quote, diags, nil
		}
		if err == nil {
			err = errors.New("provider returned an invalid price")
		}
		diags = append(diags, diagnosticFor(symbol, p.Name(), err, time.Now()))
		reasons = append(reasons, p.Name()+": "+err.Error())
		errs = append(errs, err)
	}
	if len(diags) > maxProviderDiagnostics {
		diags = diags[:maxProviderDiagnostics]
	}
	sort.SliceStable(diags, func(i, j int) bool { return diags[i].At.Before(diags[j].At) })
	return Quote{}, diags, &chainError{
		symbol:  symbol,
		reasons: reasons,
		errs:    errs,
	}
}

func diagnosticFor(symbol, provider string, err error, at time.Time) Diagnostic {
	d := Diagnostic{Symbol: symbol, Provider: provider, At: at}
	var se *statusError
	if errors.As(err, &se) {
		d.Status = se.Code
		d.Reason = truncateReason(se.Error())
		return d
	}
	d.Reason = truncateReason(err.Error())
	return d
}

func truncateReason(s string) string {
	const max = 180
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

// cloneQuote deep-copies the mutable parts of a Quote. Snapshot.Clone()
// does the same for whole snapshots; singleflight followers need it too.
func cloneQuote(q Quote) Quote {
	q.Sparkline = append([]float64(nil), q.Sparkline...)
	if q.History != nil {
		history := make(map[string]Series, len(q.History))
		for k, s := range q.History {
			s.Points = append([]Point(nil), s.Points...)
			history[k] = s
		}
		q.History = history
	}
	return q
}
