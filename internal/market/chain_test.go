package market

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedProvider is a deterministic QuoteProvider for chain tests.
type scriptedProvider struct {
	name     string
	supports bool
	quote    Quote
	err      error
	mu       sync.Mutex
	calls    int
	order    *[]string
	orderMu  *sync.Mutex
	delay    time.Duration
}

func (p *scriptedProvider) Name() string         { return p.name }
func (p *scriptedProvider) Supports(string) bool { return p.supports }

func (p *scriptedProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if p.order != nil {
		p.orderMu.Lock()
		*p.order = append(*p.order, p.name)
		p.orderMu.Unlock()
	}
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return Quote{}, ctx.Err()
		}
	}
	if p.err != nil {
		return Quote{}, p.err
	}
	return p.quote, nil
}

func (p *scriptedProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func newTestChain(providers ...*scriptedProvider) (*Chain, *[]string, *sync.Mutex) {
	c := NewChain(&http.Client{})
	list := make([]string, 0, len(providers))
	orderMu := &sync.Mutex{}
	all := make([]QuoteProvider, 0, len(providers))
	for _, p := range providers {
		p.order, p.orderMu = &list, orderMu
		all = append(all, p)
	}
	c.SetProviders(all)
	return c, &list, orderMu
}

func TestChainOrderByAssetClass(t *testing.T) {
	now := time.Now()
	good := Quote{Price: 100}
	fx := []*scriptedProvider{
		{name: providerYahoo, supports: true, err: errors.New("down")},
		{name: providerStooq, supports: true, err: errors.New("down")},
		{name: providerFrankfurter, supports: true, err: errors.New("down")},
		{name: providerExchange, supports: true, quote: good},
		{name: providerBinance, supports: false, err: errors.New("down")},
		{name: providerCoinGecko, supports: false, err: errors.New("down")},
	}
	c, order, mu := newTestChain(fx...)
	q, diags, err := c.FetchAt(context.Background(), "USDCNY=X", now)
	if err != nil || q.Price != 100 {
		t.Fatalf("chain should stop at the first success: %+v, %v", q, err)
	}
	mu.Lock()
	got := append([]string(nil), (*order)...)
	mu.Unlock()
	if strings.Join(got, ",") != providerFrankfurter+","+providerExchange {
		t.Fatalf("FX provider order = %v", got)
	}
	if len(diags) != 1 || diags[0].Provider != providerFrankfurter || diags[0].Symbol != "USDCNY=X" {
		t.Fatalf("diagnostics = %+v", diags)
	}
	if fx[0].count() != 0 || fx[1].count() != 0 {
		t.Fatal("non-supporting/lower-priority providers must not be called")
	}

	stocks := []*scriptedProvider{
		{name: providerYahoo, supports: true, err: errors.New("down")},
		{name: providerStooq, supports: true, quote: good},
		{name: providerFrankfurter, supports: false, err: errors.New("down")},
	}
	c2, order2, mu2 := newTestChain(stocks...)
	if _, _, err := c2.FetchAt(context.Background(), "AAPL", now); err != nil {
		t.Fatal(err)
	}
	mu2.Lock()
	got2 := append([]string(nil), (*order2)...)
	mu2.Unlock()
	if strings.Join(got2, ",") != providerYahoo+","+providerStooq {
		t.Fatalf("stock provider order = %v", got2)
	}
}

func TestChainCollectsLastAttemptDiagnosticsAndBoundedErrors(t *testing.T) {
	providers := make([]*scriptedProvider, 0, 6)
	names := []string{providerYahoo, providerStooq, providerFrankfurter,
		providerExchange, providerBinance, providerCoinGecko}
	for _, name := range names {
		providers = append(providers, &scriptedProvider{
			name: name, supports: true,
			err: &statusError{Code: http.StatusTooManyRequests, Body: "", RetryAfter: "5"},
		})
	}
	c, _, _ := newTestChain(providers...)
	_, diags, err := c.FetchAt(context.Background(), "AAPL", time.Now())
	if err == nil || !isRateLimit(err) {
		t.Fatalf("chain error must expose the rate limit: %v", err)
	}
	if len(diags) == 0 || len(diags) > maxProviderDiagnostics {
		t.Fatalf("diagnostics not bounded: %d", len(diags))
	}
	for _, d := range diags {
		if d.Status != http.StatusTooManyRequests || d.Reason == "" || d.At.IsZero() || d.Provider == "" {
			t.Fatalf("incomplete diagnostic: %+v (label %q)", d, d.ReasonLabel())
		}
	}
}

func TestChainDeduplicatesConcurrentSymbolRequests(t *testing.T) {
	p := &scriptedProvider{
		name: providerYahoo, supports: true, delay: 200 * time.Millisecond,
		quote: Quote{Price: 100, History: map[string]Series{
			Range1D: NewSeries([]Point{{Time: time.Now(), Value: 100}}),
		}},
	}
	c, _, _ := newTestChain(p)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			q, _, err := c.FetchAt(context.Background(), "AAPL", time.Now())
			if err == nil && q.Price != 100 {
				err = errors.New("wrong price")
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("follower failed: %v", err)
		}
	}
	if got := p.count(); got != 1 {
		t.Fatalf("per-symbol dedup failed: %d requests for one symbol", got)
	}
}

func TestDefaultProviderSetCoversAllAssetClasses(t *testing.T) {
	c := NewChain(&http.Client{})
	for _, symbol := range []string{"AAPL", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"} {
		providers := c.providersFor(symbol)
		if len(providers) < 2 {
			t.Fatalf("%s has too few fallbacks: %v", symbol, providers)
		}
		seen := map[string]bool{}
		for _, p := range providers {
			if seen[p.Name()] {
				t.Fatalf("%s has duplicate provider %s", symbol, p.Name())
			}
			seen[p.Name()] = true
		}
	}
	fx := c.providersFor("USDCNY=X")
	if fx[0].Name() != providerFrankfurter {
		t.Fatalf("FX must prefer the direct ECB feed, got %s", fx[0].Name())
	}
	stocks := c.providersFor("AAPL")
	if stocks[0].Name() != providerYahoo || stocks[1].Name() != providerStooq {
		t.Fatalf("stock order = %s, %s", stocks[0].Name(), stocks[1].Name())
	}
	crypto := c.providersFor("BTCUSDT")
	if len(crypto) < 4 || crypto[0].Name() != providerBinance ||
		crypto[1].Name() != providerBinanceFutures ||
		crypto[2].Name() != providerOKXFutures ||
		crypto[3].Name() != providerCoinGecko {
		t.Fatalf("crypto order = %v", crypto)
	}
}

func TestChainProvidersConcurrentWithSetProviders(t *testing.T) {
	c := NewChain(&http.Client{})
	p1 := &scriptedProvider{name: providerYahoo, supports: true}
	p2 := &scriptedProvider{name: providerStooq, supports: true}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if i%2 == 0 {
					c.SetProviders([]QuoteProvider{p1, p2})
				} else {
					c.SetProviders([]QuoteProvider{p2})
				}
			}
		}()
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				provs := c.Providers()
				if len(provs) == 0 {
					t.Errorf("unexpected empty providers slice")
					return
				}
			}
		}()
	}
	wg.Wait()
}
