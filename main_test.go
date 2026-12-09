package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"stocksf/internal/config"
	"stocksf/internal/market"
	appui "stocksf/internal/ui"
)

// The wiring can be constructed without a native run loop, so the data
// layer and the UI controller can be exercised in ordinary unit tests.
func TestWiring(t *testing.T) {
	store, err := config.OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Config()
	engine := market.New(time.Duration(cfg.RefreshSeconds)*time.Second, nil)
	engine.SetSymbols(cfg.Watchlist)
	app := appui.New(store, engine)
	if app == nil {
		t.Fatal("New returned nil")
	}

	seen := map[market.Category]bool{}
	for _, sym := range cfg.Watchlist {
		seen[market.Classify(sym)] = true
	}
	if len(seen) != 5 {
		t.Fatalf("default watchlist must cover all five asset classes, got %v", seen)
	}
	if cfg.Pinned != "AAPL" || cfg.FromCurrency != "USD" || cfg.ToCurrency != "CNY" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

// stubFetcher keeps the wiring test completely offline.
type stubFetcher struct{}

func (stubFetcher) Fetch(_ context.Context, sym string) (market.Quote, error) {
	q := market.DemoQuote(sym, time.Now())
	q.Stale, q.Err = false, ""
	return q, nil
}

func TestConverterUsesEngineSnapshot(t *testing.T) {
	e := market.New(time.Minute, nil)
	e.SetFetcher(stubFetcher{})
	e.SetSymbols([]string{"USDCNY=X", "BTCUSDT"})
	e.Refresh(context.Background())
	s := e.Snapshot()
	got, err := market.Convert(s, 100, "USD", "CNY")
	if err != nil || got <= 0 {
		t.Fatalf("converter must work from in-memory quotes: %v, %v", got, err)
	}
	back, err := market.Convert(s, got, "CNY", "USD")
	if err != nil || back < 99.99 || back > 100.01 {
		t.Fatalf("bidirectional conversion broken: %v, %v", back, err)
	}
}
