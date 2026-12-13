package ui

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func testStore(t *testing.T) *config.Store {
	t.Helper()
	s, err := config.OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// testSnapshot is a hand-built, fully offline snapshot: six watchlist
// symbols covering all five asset classes, plus the rate quotes the
// converter needs. Nothing here touches the network.
func testSnapshot() market.Snapshot {
	now := time.Now()
	watchlist := []string{"AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"}
	rates := []string{"EURUSD=X", "GBPUSD=X", "USDHKD=X", "USDJPY=X", "ETHUSDT"}
	by := make(map[string]market.Quote, len(watchlist)+len(rates))
	quotes := make([]market.Quote, 0, len(watchlist))
	for _, sym := range append(append([]string(nil), watchlist...), rates...) {
		q := market.DemoQuote(sym, now)
		q.Stale, q.Err = false, ""
		by[sym] = q
		for _, w := range watchlist {
			if w == sym {
				quotes = append(quotes, q)
				break
			}
		}
	}
	return market.Snapshot{Quotes: quotes, BySymbol: by, Updated: now}
}

func TestNewIsPureAndToleratesNilEngine(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	if a == nil {
		t.Fatal("New returned nil")
	}
	if a.tray != nil || a.panel != nil || a.isReady() {
		t.Fatal("New must not create any native object")
	}
	if a.selected != "AAPL" || a.fromCurrency != "USD" || a.toCurrency != "CNY" {
		t.Fatalf("defaults not seeded: %+v", a)
	}
	if a.refreshIdx != refreshIndex(60) || refreshSeconds(a.refreshIdx) != 60 {
		t.Fatalf("refresh index = %d", a.refreshIdx)
	}
	if len(a.snap.Quotes) != 0 || len(a.snap.BySymbol) != 0 {
		t.Fatal("New must not fetch or invent quotes")
	}
	// Without a run loop Cleanup must be harmless.
	a.Cleanup()

	a.refreshNow() // nil engine: no network, no panic

	engine := market.New(time.Minute, nil)
	withEngine := New(store, engine)
	if withEngine.engine != engine || engine.Interval() != time.Minute {
		t.Fatal("New must leave the engine untouched")
	}
	withEngine.Cleanup()
}

func TestNewInitialConverterState(t *testing.T) {
	// OnQuotes needs a live run loop, so headless tests seed a.snap
	// directly instead (see view_test.go).
	a := New(testStore(t), nil)
	if a.lastEdited != "from" || a.fromText != "100" || a.toText != "" {
		t.Fatalf("converter state not initialized: %+v", a)
	}
}

func TestConverterBidirectionalAndRateErrors(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()

	want, err := market.Convert(a.snap, 100, "USD", "CNY")
	if err != nil {
		t.Fatalf("seeded rates unusable: %v", err)
	}
	got, ok := parseAmount(a.toText)
	if !ok || math.Abs(got-want) > 0.02 {
		t.Fatalf("converter result %q = %v, want %v", a.toText, got, want)
	}
	if a.toText != formatConverted(want, "USD/CNY") {
		t.Fatalf("converter result not 2dp fiat: %q", a.toText)
	}
	if rate, err := market.Rate(a.snap, "USD", "CNY"); err != nil || rate <= 0 {
		t.Fatalf("rate line unusable: %v %v", rate, err)
	}

	// Editing the right-hand side derives the left, without a feedback
	// loop: lastEdited flips to "to".
	a.toText = formatConverted(want, "USD/CNY")
	a.resultEdited()
	if a.lastEdited != "to" {
		t.Fatal("result edit did not flip lastEdited")
	}
	back, ok := parseAmount(a.fromText)
	if !ok || math.Abs(back-100) > 0.05 {
		t.Fatalf("reverse conversion = %q (%v), want 100", a.fromText, back)
	}
	if a.toText != formatConverted(want, "USD/CNY") {
		t.Fatal("derived value overwrote the edited side")
	}

	// A missing live rate never produces NaN in either field.
	a.lastEdited = "from"
	a.snap = market.Snapshot{}
	a.recompute()
	if a.toText != "" || strings.Contains(a.toText, "NaN") {
		t.Fatalf("missing rate must clear the derived field, got %q", a.toText)
	}
	a.fromText = "100"
	a.swapCurrencies()
	if a.fromCurrency != "CNY" || a.toCurrency != "USD" {
		t.Fatalf("swap = %s/%s", a.fromCurrency, a.toCurrency)
	}
	cfg := store.Config()
	if cfg.FromCurrency != "CNY" || cfg.ToCurrency != "USD" {
		t.Fatalf("swap not persisted: %+v", cfg)
	}
}

func TestPinToggleAndIntervalActions(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)

	a.pin("NVDA")
	if got := store.Config().Pinned; got != "NVDA" {
		t.Fatalf("pinned = %q", got)
	}

	a.symbolInput = " tsla "
	a.toggleSymbol()
	if a.symbolInput != "" || !strings.Contains(a.symbolHint, "Added TSLA") {
		t.Fatalf("submit did not reset/hint: %q %q", a.symbolInput, a.symbolHint)
	}
	if !containsSymbol(store.Config().Watchlist, "TSLA") {
		t.Fatal("TSLA was not added")
	}
	if a.selected != "TSLA" {
		t.Fatalf("new symbol should be selected, got %q", a.selected)
	}

	a.symbolInput = "TSLA"
	a.toggleSymbol()
	if containsSymbol(store.Config().Watchlist, "TSLA") ||
		!strings.Contains(a.symbolHint, "Removed TSLA") {
		t.Fatalf("toggle did not remove TSLA: %q", a.symbolHint)
	}
	if a.selected == "TSLA" {
		t.Fatal("selection must fall back after removing the selected symbol")
	}

	// Last symbol cannot be removed and an empty submit is harmless.
	a.symbolInput = ""
	a.toggleSymbol()
	if !strings.Contains(a.symbolHint, "Enter a symbol") {
		t.Fatalf("empty submit hint = %q", a.symbolHint)
	}

	a.refreshIdx = refreshIndex(300)
	a.intervalChanged()
	if got := store.Config().RefreshSeconds; got != 300 {
		t.Fatalf("refresh seconds = %d", got)
	}
	engine := market.New(time.Minute, nil)
	a.engine = engine
	a.refreshIdx = refreshIndex(5)
	a.intervalChanged()
	if engine.Interval() != 5*time.Second {
		t.Fatalf("engine interval = %v", engine.Interval())
	}
}

func TestStatusTextOfflineAndEmpty(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	if got := a.statusText(); got != "no quotes yet" {
		t.Fatalf("empty status = %q", got)
	}
	a.snap = testSnapshot()
	a.snap.Offline = true
	a.snap.Cached = true
	if got := a.statusText(); strings.Contains(got, "OFFLINE · SAMPLE") {
		t.Fatalf("offline status must not claim sample prices: %q", got)
	}
	if got := staleBadgeText(a.snap); !strings.Contains(got, "Stale") ||
		!strings.Contains(got, "disk cache") {
		t.Fatalf("offline/cached stale badge = %q", got)
	}
	a.snap.Offline = false
	a.snap.Cached = false
	a.snap.Errors = 2
	if got := a.errorsText(); got != "2 errors" {
		t.Fatalf("error affordance = %q", got)
	}
	if got := a.visibleQuotes(); len(got) != 6 {
		t.Fatalf("all visible = %d", len(got))
	}
	a.filter = market.CategoryCrypto
	if got := a.visibleQuotes(); len(got) != 1 || got[0].Symbol != "BTCUSDT" {
		t.Fatalf("crypto filter = %+v", got)
	}
}

func TestRangeKeyAndRefreshIndex(t *testing.T) {
	if rangeKey(0) != market.Range1D || rangeKey(1) != market.Range1W ||
		rangeKey(2) != market.Range1M || rangeKey(99) != market.Range1D {
		t.Fatal("rangeKey mapping broken")
	}
	if refreshIndex(5) != 0 || refreshIndex(15) != 1 || refreshIndex(30) != 2 ||
		refreshIndex(60) != 3 || refreshIndex(300) != 4 ||
		refreshIndex(999) != 3 || refreshSeconds(-1) != 60 {
		t.Fatal("refresh mapping broken")
	}
}

func containsSymbol(list []string, sym string) bool {
	for _, s := range list {
		if s == sym {
			return true
		}
	}
	return false
}
