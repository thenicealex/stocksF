package ui

import (
	"testing"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// newHeadless builds the view exactly as the flyout does, but without any
// native tray or window: the snapshot is seeded on this goroutine before
// the tester exists, and the engine is nil so no network is touched.
func newHeadless(t *testing.T) (*App, *config.Store, *mui.Tester) {
	t.Helper()
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()
	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	return a, store, tt
}

// settle runs extra frames where elements disappear and reappear, as
// notices (OnChange/OnSubmit) are delivered on the following build pass.
func settle(tt *mui.Tester) {
	tt.Frame()
	tt.Frame()
	tt.Frame()
}

func TestViewRendersAllFourSections(t *testing.T) {
	a, _, tt := newHeadless(t)
	settle(tt)
	for _, want := range []string{
		"stocksF", "Refresh", "All", "Crypto",
		"Watchlist", "6 shown", "Pin AAPL",
		"AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT",
		"Apple Inc.", "Bitcoin / Tether",
		"Detail: AAPL", "1D", "1W", "1M", "Price history",
		"Converter", "USD", "CNY", "Swap",
		"30s", "60s", "5m", "Quit",
	} {
		if !tt.HasText(want) {
			t.Errorf("view is missing %q; texts: %v", want, tt.Texts())
		}
	}
	if got := tt.Texts(); len(got) < 40 {
		t.Errorf("view looks too sparse: %d texts", len(got))
	}
	if a.filter != "" || a.selected != "AAPL" || a.rangeIdx != 0 {
		t.Fatalf("unexpected initial view state: %+v", a)
	}
}

func TestViewCategoryFilter(t *testing.T) {
	a, _, tt := newHeadless(t)
	if !tt.HasText("6 shown") || !tt.HasText("Pin AAPL") {
		t.Fatalf("watchlist did not render: %v", tt.Texts())
	}
	if err := tt.Click("Crypto"); err != nil {
		t.Fatalf("click Crypto: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.filter != market.CategoryCrypto {
		t.Fatalf("filter = %q", a.filter)
	}
	if !tt.HasText("1 shown") {
		t.Errorf("only crypto rows should remain: %v", tt.Texts())
	}
	for _, gone := range []string{"Pin AAPL", "Pin NVDA", "Pin ^GSPC", "GC=F"} {
		if tt.HasText(gone) {
			t.Errorf("%q should be filtered out: %v", gone, tt.Texts())
		}
	}
	if !tt.HasText("Pin BTCUSDT") || !tt.HasText("Bitcoin / Tether") {
		t.Errorf("crypto row should remain: %v", tt.Texts())
	}
	if err := tt.Click("All"); err != nil {
		t.Fatalf("click All: %v", err)
	}
	settle(tt)
	if a.filter != "" || !tt.HasText("6 shown") || !tt.HasText("Pin AAPL") {
		t.Fatalf("All did not restore the list: %q %v", a.filter, tt.Texts())
	}
}

func TestViewSelectRowAndRange(t *testing.T) {
	a, _, tt := newHeadless(t)
	if !tt.HasText("Detail: AAPL") {
		t.Fatalf("initial detail header missing: %v", tt.Texts())
	}
	if err := tt.Click("BTCUSDT"); err != nil {
		t.Fatalf("click watchlist row: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.selected != "BTCUSDT" {
		t.Fatalf("selected = %q", a.selected)
	}
	if !tt.HasText("Detail: BTCUSDT") || tt.HasText("Detail: AAPL") {
		t.Errorf("detail header did not change: %v", tt.Texts())
	}
	if err := tt.Click("1W"); err != nil {
		t.Fatalf("click 1W: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.rangeIdx != 1 || rangeKey(a.rangeIdx) != market.Range1W {
		t.Fatalf("range index = %d", a.rangeIdx)
	}
	if !tt.HasText("Price history") {
		t.Errorf("native chart disappeared after switching range: %v", tt.Texts())
	}
	if err := tt.Click("1M"); err != nil {
		t.Fatalf("click 1M: %v", err)
	}
	settle(tt)
	if a.rangeIdx != 2 || rangeKey(a.rangeIdx) != market.Range1M {
		t.Fatalf("range index = %d", a.rangeIdx)
	}
}

func TestViewPinAndSwap(t *testing.T) {
	a, store, tt := newHeadless(t)
	if got := store.Config().Pinned; got != "AAPL" {
		t.Fatalf("default pinned = %q", got)
	}
	if err := tt.Click("Pin NVDA"); err != nil {
		t.Fatalf("click pin button: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if got := store.Config().Pinned; got != "NVDA" {
		t.Fatalf("pinned = %q", got)
	}
	if a.pinned() != "NVDA" || !tt.HasText("Pinned") {
		t.Errorf("row did not show pinned state: %v", tt.Texts())
	}

	if err := tt.Click("Swap"); err != nil {
		t.Fatalf("click Swap: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.fromCurrency != "CNY" || a.toCurrency != "USD" {
		t.Fatalf("currencies = %s/%s", a.fromCurrency, a.toCurrency)
	}
	cfg := store.Config()
	if cfg.FromCurrency != "CNY" || cfg.ToCurrency != "USD" {
		t.Fatalf("swap not persisted: %+v", cfg)
	}
	if !tt.HasText("1 CNY =") {
		t.Errorf("rate line not updated: %v", tt.Texts())
	}
}

func TestViewFooterInterval(t *testing.T) {
	a, store, tt := newHeadless(t)
	if err := tt.Click("5m"); err != nil {
		t.Fatalf("click 5m: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.refreshIdx != 2 || refreshSeconds(a.refreshIdx) != 300 {
		t.Fatalf("refresh index = %d", a.refreshIdx)
	}
	if got := store.Config().RefreshSeconds; got != 300 {
		t.Fatalf("refresh seconds = %d", got)
	}
}

func TestViewEmptyFilterAndNoQuotes(t *testing.T) {
	store := testStore(t)

	empty := New(store, nil)
	emptyTT := mui.NewTester(empty.view, 420, 720)
	settle(emptyTT)
	for _, want := range []string{
		"no quotes yet", "No quotes yet", "rate unavailable",
		"Converter", "Watchlist", "Chart — select a watchlist row",
	} {
		if !emptyTT.HasText(want) {
			t.Errorf("empty view missing %q: %v", want, emptyTT.Texts())
		}
	}

	filtered := New(store, nil)
	filtered.snap = testSnapshot()
	filtered.filter = market.Category("Nonexistent")
	filteredTT := mui.NewTester(filtered.view, 420, 720)
	settle(filteredTT)
	if !filteredTT.HasText("Nothing in this category") {
		t.Errorf("friendly empty filter state missing: %v", filteredTT.Texts())
	}
	if !filteredTT.HasText("0 shown") {
		t.Errorf("count missing: %v", filteredTT.Texts())
	}

	offline := New(store, nil)
	offline.snap = testSnapshot()
	offline.snap.Offline = true
	offline.snap.Errors = 3
	offlineTT := mui.NewTester(offline.view, 420, 720)
	settle(offlineTT)
	if !offlineTT.HasText("OFFLINE · SAMPLE") {
		t.Errorf("offline indicator missing: %v", offlineTT.Texts())
	}
}

func TestViewSymbolSubmitAndConverterEditing(t *testing.T) {
	a, store, tt := newHeadless(t)

	// Enter in the inline input toggles a symbol through config.Store.
	// The engine is nil, so this stays completely offline.
	if err := tt.Click("Symbol"); err != nil {
		t.Fatalf("focus symbol input: %v; texts: %v", err, tt.Texts())
	}
	tt.Type("TSLA")
	settle(tt)
	if a.symbolInput != "TSLA" {
		t.Fatalf("typed text = %q", a.symbolInput)
	}
	tt.Key(0, mui.KeyEnter)
	settle(tt)
	if !containsSymbol(store.Config().Watchlist, "TSLA") {
		t.Fatalf("submit did not add TSLA: %v; texts: %v", store.Config().Watchlist, tt.Texts())
	}
	if !tt.HasText("Added TSLA") || a.symbolInput != "" {
		t.Errorf("submit hint/input not updated: %q %v", a.symbolInput, tt.Texts())
	}

	// Typing on the from side derives the to side via OnChange.
	if err := tt.Click("From amount"); err != nil {
		t.Fatalf("focus from amount: %v", err)
	}
	tt.Type("5")
	settle(tt)
	from, ok := parseAmount(a.fromText)
	if !ok {
		t.Fatalf("unparseable from amount %q", a.fromText)
	}
	wantTo, err := market.Convert(a.snap, from, a.fromCurrency, a.toCurrency)
	if err != nil {
		t.Fatal(err)
	}
	if a.toText != formatAmount(wantTo) || a.lastEdited != "from" {
		t.Fatalf("from edit did not derive to: %q want %q, lastEdited %q",
			a.toText, formatAmount(wantTo), a.lastEdited)
	}

	// Typing on the to side derives the from side, with no feedback loop.
	if err := tt.Click("To amount"); err != nil {
		t.Fatalf("focus to amount: %v", err)
	}
	tt.Type("7")
	settle(tt)
	to, ok := parseAmount(a.toText)
	if !ok {
		t.Fatalf("unparseable to amount %q", a.toText)
	}
	wantFrom, err := market.Convert(a.snap, to, a.toCurrency, a.fromCurrency)
	if err != nil {
		t.Fatal(err)
	}
	if a.fromText != formatAmount(wantFrom) || a.lastEdited != "to" {
		t.Fatalf("to edit did not derive from: %q want %q, lastEdited %q",
			a.fromText, formatAmount(wantFrom), a.lastEdited)
	}
}

// The view must be stable across many rebuilds: no stored build values,
// no side effects triggered by rendering itself.
func TestViewIsStableAcrossFrames(t *testing.T) {
	_, store, tt := newHeadless(t)
	before := store.Config()
	for i := 0; i < 12; i++ {
		tt.Frame()
	}
	if got := store.Config(); got.Pinned != before.Pinned ||
		got.RefreshSeconds != before.RefreshSeconds ||
		got.FromCurrency != before.FromCurrency {
		t.Fatalf("rendering mutated preferences: %+v", got)
	}
	if !tt.HasText("BTCUSDT") || !tt.HasText("Converter") {
		t.Fatalf("view broke after extra frames: %v", tt.Texts())
	}
}
