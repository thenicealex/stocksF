package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func TestFormatTrayTooltipEmpty(t *testing.T) {
	if got := formatTrayTooltip(market.Snapshot{}, []string{"AAPL"}, "AAPL"); got != "stocksF — market tracker" {
		t.Fatalf("empty snapshot tooltip = %q, want %q", got, "stocksF — market tracker")
	}

	// Quotes with non-positive prices are skipped, yielding the empty fallback.
	snap := market.Snapshot{
		Quotes: []market.Quote{{Symbol: "AAPL", Price: 0, ChangePct: 1.0}},
		BySymbol: map[string]market.Quote{
			"AAPL": {Symbol: "AAPL", Price: 0, ChangePct: 1.0},
		},
	}
	if got := formatTrayTooltip(snap, nil, ""); got != "stocksF — market tracker" {
		t.Fatalf("zero-price snapshot tooltip = %q, want %q", got, "stocksF — market tracker")
	}
}

func TestFormatTrayTooltipWatchlistAndPinned(t *testing.T) {
	snap := market.Snapshot{
		BySymbol: map[string]market.Quote{
			"AAPL":    {Symbol: "AAPL", Price: 185.20, ChangePct: 1.25},
			"NVDA":    {Symbol: "NVDA", Price: 120.50, ChangePct: -0.80},
			"BTCUSDT": {Symbol: "BTCUSDT", Price: 65432, ChangePct: 0},
			"ZERO":    {Symbol: "ZERO", Price: 0, ChangePct: 2.0},
		},
	}
	watchlist := []string{"NVDA", "MISSING", "ZERO", "AAPL", "BTCUSDT"}
	got := formatTrayTooltip(snap, watchlist, "AAPL")
	want := strings.Join([]string{
		"stocksF",
		"  NVDA 120.50 -0.80%",
		"★ AAPL 185.20 +1.25%",
		"  BTCUSDT 65432 +0.00%",
	}, "\n")
	if got != want {
		t.Fatalf("formatTrayTooltip mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatTrayTooltipFallsBackToSnapshotQuotes(t *testing.T) {
	snap := market.Snapshot{
		Quotes: []market.Quote{
			{Symbol: "AAPL", Price: 185.20, ChangePct: 1.25},
			{Symbol: "MSFT", Price: 420.10, ChangePct: -0.50},
		},
	}
	got := formatTrayTooltip(snap, nil, "MSFT")
	want := strings.Join([]string{
		"stocksF",
		"  AAPL 185.20 +1.25%",
		"★ MSFT 420.10 -0.50%",
	}, "\n")
	if got != want {
		t.Fatalf("fallback tooltip mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatTrayTooltipMoreThanSixQuotes(t *testing.T) {
	syms := []string{"S1", "S2", "S3", "S4", "S5", "S6", "S7", "S8"}
	by := make(map[string]market.Quote, len(syms))
	for i, s := range syms {
		by[s] = market.Quote{Symbol: s, Price: float64(100 + i), ChangePct: 0.5}
	}
	snap := market.Snapshot{BySymbol: by}

	got := formatTrayTooltip(snap, syms, "S1")
	lines := strings.Split(got, "\n")
	if len(lines) != 8 {
		t.Fatalf("expected 8 lines (header + 6 rows + '+2 more'), got %d:\n%s", len(lines), got)
	}
	if lines[0] != "stocksF" {
		t.Fatalf("header = %q, want %q", lines[0], "stocksF")
	}
	if lines[1] != "★ S1 100.00 +0.50%" {
		t.Fatalf("row 1 = %q", lines[1])
	}
	if lines[6] != "  S6 105.00 +0.50%" {
		t.Fatalf("row 6 = %q", lines[6])
	}
	if lines[7] != "+2 more" {
		t.Fatalf("footer = %q, want %q", lines[7], "+2 more")
	}
}

func TestFormatTrayTooltipHeaderBadges(t *testing.T) {
	base := market.Snapshot{
		BySymbol: map[string]market.Quote{
			"AAPL": {Symbol: "AAPL", Price: 185.20, ChangePct: 1.25},
		},
	}

	cached := base
	cached.Cached = true
	if first := strings.Split(formatTrayTooltip(cached, []string{"AAPL"}, ""), "\n")[0]; first != "stocksF · Cached" {
		t.Fatalf("cached header = %q, want %q", first, "stocksF · Cached")
	}

	offline := base
	offline.Offline = true
	offline.Cached = true
	if first := strings.Split(formatTrayTooltip(offline, []string{"AAPL"}, ""), "\n")[0]; first != "stocksF · Offline" {
		t.Fatalf("offline header = %q, want %q", first, "stocksF · Offline")
	}
}

func TestFormatTrayTooltipPerpAndStale(t *testing.T) {
	snap := market.Snapshot{
		BySymbol: map[string]market.Quote{
			"BTCUSDT.P":  {Symbol: "BTCUSDT.P", Price: 96840, ChangePct: 1.50, HasFunding: true, FundingRate: 0.0001},
			"TSLAUSDT.P": {Symbol: "TSLAUSDT.P", Price: 251.25, ChangePct: -0.40, Stale: true, HasFunding: true, FundingRate: -0.0002},
			"AAPL":       {Symbol: "AAPL", Price: 185.20, ChangePct: 0.10, Stale: true},
		},
	}
	got := formatTrayTooltip(snap, []string{"BTCUSDT.P", "TSLAUSDT.P", "AAPL"}, "TSLAUSDT.P")
	want := strings.Join([]string{
		"stocksF",
		"  BTCUSDT.P 96840 +1.50% · F +0.0100%",
		"★~TSLAUSDT.P 251.25 -0.40% · F -0.0200%",
		"~ AAPL 185.20 +0.10%",
	}, "\n")
	if got != want {
		t.Fatalf("perp/stale tooltip mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestCyclePinnedSymbolWrapAndPersist(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store, err := config.OpenAt(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(c *config.Config) {
		c.Watchlist = []string{"AAPL", "NVDA", "MSFT"}
		c.Pinned = "AAPL"
	}); err != nil {
		t.Fatal(err)
	}

	a := New(store, nil)

	a.cyclePinnedSymbol(1)
	if got := store.Config().Pinned; got != "NVDA" {
		t.Fatalf("after +1 from AAPL: pinned = %q, want NVDA", got)
	}

	a.cyclePinnedSymbol(1)
	if got := store.Config().Pinned; got != "MSFT" {
		t.Fatalf("after +1 from NVDA: pinned = %q, want MSFT", got)
	}

	// Wrap forward past end -> AAPL
	a.cyclePinnedSymbol(1)
	if got := store.Config().Pinned; got != "AAPL" {
		t.Fatalf("wrap forward from MSFT: pinned = %q, want AAPL", got)
	}

	// Wrap backward from index 0 -> MSFT
	a.cyclePinnedSymbol(-1)
	if got := store.Config().Pinned; got != "MSFT" {
		t.Fatalf("wrap backward from AAPL: pinned = %q, want MSFT", got)
	}

	a.cyclePinnedSymbol(-1)
	if got := store.Config().Pinned; got != "NVDA" {
		t.Fatalf("after -1 from MSFT: pinned = %q, want NVDA", got)
	}

	// Missing/non-watchlist pinned symbol is normalized or defaults to index 0.
	// Also test with Pinned set to a symbol not in list via custom check:
	// store.Update normalizes unknown Pinned to list[0] ("AAPL"), then +1 -> "NVDA".
	if err := store.Update(func(c *config.Config) { c.Pinned = "UNKNOWN" }); err != nil {
		t.Fatal(err)
	}
	a.cyclePinnedSymbol(1)
	if got := store.Config().Pinned; got != "NVDA" {
		t.Fatalf("after +1 from normalized default: pinned = %q, want NVDA", got)
	}

	// Verify persistence on disk.
	reopened, err := config.OpenAt(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Config().Pinned; got != "NVDA" {
		t.Fatalf("persisted pinned = %q, want NVDA", got)
	}
}

func TestCyclePinnedSymbolNoopOnSmallOrNilWatchlist(t *testing.T) {
	// Nil store must not panic.
	(&App{}).cyclePinnedSymbol(1)

	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.Watchlist = []string{"AAPL"}
		c.Pinned = "AAPL"
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	updateCalls := 0
	a.updateTrayFn = func() { updateCalls++ }

	a.cyclePinnedSymbol(1)
	a.cyclePinnedSymbol(-1)
	if got := store.Config().Pinned; got != "AAPL" {
		t.Fatalf("1-symbol watchlist should be no-op: pinned = %q, want AAPL", got)
	}
	if updateCalls != 0 {
		t.Fatalf("1-symbol watchlist must not call pin/updateTray, got %d calls", updateCalls)
	}
}

func TestTrayMenuNextTickerItem(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.Watchlist = []string{"AAPL", "NVDA"}
		c.Pinned = "AAPL"
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	menu := a.buildTrayMenu()

	items := menu.Items()
	if len(items) < 2 || items[0].ID != "refresh" || items[1].ID != "nextTicker" {
		t.Fatalf("Next Ticker must appear right after Refresh Now, got items: %+v", items)
	}
	next := menu.ItemByID("nextTicker")
	if next == nil || next.Label != "Next Ticker" || next.Disabled || next.Click == nil {
		t.Fatalf("unexpected Next Ticker item: %+v", next)
	}
	next.Click(next, nil)
	if got := store.Config().Pinned; got != "NVDA" {
		t.Fatalf("clicking Next Ticker pinned = %q, want NVDA", got)
	}

	// Single-symbol watchlist disables Next Ticker.
	if err := store.Update(func(c *config.Config) {
		c.Watchlist = []string{"AAPL"}
	}); err != nil {
		t.Fatal(err)
	}
	disabledMenu := a.buildTrayMenu()
	if it := disabledMenu.ItemByID("nextTicker"); it == nil || !it.Disabled {
		t.Fatalf("Next Ticker must be disabled when watchlist < 2 symbols: %+v", it)
	}
}

func TestAppTrayTooltipUsesStoreWatchlistAndPinned(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.Watchlist = []string{"AAPL", "NVDA"}
		c.Pinned = "NVDA"
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	a.snap = market.Snapshot{
		BySymbol: map[string]market.Quote{
			"AAPL": {Symbol: "AAPL", Price: 185.20, ChangePct: 1.25},
			"NVDA": {Symbol: "NVDA", Price: 120.50, ChangePct: -0.80},
		},
	}
	got := a.trayTooltip()
	want := strings.Join([]string{
		"stocksF",
		"  AAPL 185.20 +1.25%",
		"★ NVDA 120.50 -0.80%",
	}, "\n")
	if got != want {
		t.Fatalf("App.trayTooltip() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}
