package ui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// #2: Alerts crossing before Ready() must queue rather than silently disappear,
// and Ready() must flush queued alerts and keep alert delivery operational even
// when menu bar tray creation fails.
func TestAlertsBeforeReadyAndWhenTrayFailsStillDeliver(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: 100})
		c.SetAlert(config.Alert{Symbol: "NVDA", Direction: config.AlertAbove, Target: 100})
	}); err != nil {
		t.Fatal(err)
	}

	a := New(store, nil)
	// Step 1: Before Ready() (and before notifyFn is attached), AAPL crosses.
	snap1 := testSnapshot()
	aapl := snap1.BySymbol["AAPL"]
	aapl.Price, aapl.Stale, aapl.Err = 155, false, ""
	snap1 = withQuote(snap1, aapl)
	nvda := snap1.BySymbol["NVDA"]
	nvda.Price, nvda.Stale, nvda.Err = 90, false, ""
	snap1 = withQuote(snap1, nvda)

	a.applyQuotes(snap1)
	if al, ok := store.Config().Alert("AAPL"); !ok || al.Armed {
		t.Fatalf("AAPL alert should disarm on crossing before Ready: %+v", al)
	}
	if len(a.pendingAlerts) != 1 || a.pendingAlerts[0].id != "alert/AAPL" {
		t.Fatalf("expected AAPL alert queued in pendingAlerts before Ready, got %+v", a.pendingAlerts)
	}

	// Step 2: Ready() runs, tray creation fails, queued AAPL alert must STILL flush.
	var delivered []string
	a.notifyFn = func(id, title, subtitle, body string) {
		delivered = append(delivered, id)
	}
	a.newTrayFn = func(mygo.TrayOptions) (*mygo.Tray, error) {
		return nil, errors.New("status item unavailable")
	}
	a.Ready()

	if !a.isReady() || a.tray != nil {
		t.Fatalf("expected app run-loop ready=true with nil tray after tray error: ready=%v tray=%v", a.isReady(), a.tray)
	}
	if len(delivered) != 1 || delivered[0] != "alert/AAPL" {
		t.Fatalf("queued pre-Ready alert lost when NewTray failed: delivered=%v", delivered)
	}
	if len(a.pendingAlerts) != 0 {
		t.Fatalf("pendingAlerts not cleared after flush: %+v", a.pendingAlerts)
	}

	// Step 3: Subsequent NVDA crossing after tray-failed Ready() must fire immediately.
	snap2 := snap1
	nvda.Price = 142
	snap2 = withQuote(snap2, nvda)
	a.applyQuotes(snap2)

	if len(delivered) != 2 || delivered[1] != "alert/NVDA" {
		t.Fatalf("post-Ready alert lost after NewTray failure: delivered=%v", delivered)
	}
}

// #4 (UI layer): applyQuotes and the OnQuotes mailbox must reject out-of-order
// lower-Seq snapshots so stale quotes never overwrite fresher prices.
func TestApplyQuotesRejectsOutOfOrderSeq(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)

	newer := testSnapshot()
	qNew := newer.BySymbol["AAPL"]
	qNew.Price, qNew.Stale, qNew.Err = 250, false, ""
	newer = withQuote(newer, qNew)
	newer.Seq = 12
	a.applyQuotes(newer)

	older := testSnapshot()
	qOld := older.BySymbol["AAPL"]
	qOld.Price, qOld.Stale, qOld.Err = 180, false, ""
	older = withQuote(older, qOld)
	older.Seq = 11
	a.applyQuotes(older)

	got, ok := a.snap.Quote("AAPL")
	if !ok || got.Price != 250 {
		t.Fatalf("stale Seq=11 overwrote Seq=12: got price %v, want 250", got.Price)
	}
}

// Reorder regression: an in-flight snapshot carrying the pre-move Quotes order
// must not snap the watchlist back to its old position, and converter rate
// symbols in BySymbol must survive syncSnapshotOrder.
func TestApplyQuotesPreservesWatchlistOrderAndRateSymbols(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	initial := testSnapshot()
	initial.Seq = 1
	a.applyQuotes(initial)

	// Move AAPL down past NVDA.
	a.moveSymbol("AAPL", 1)
	if len(a.snap.Quotes) < 2 || a.snap.Quotes[0].Symbol != "NVDA" || a.snap.Quotes[1].Symbol != "AAPL" {
		t.Fatalf("moveSymbol did not reorder live snapshot: got %v, %v", a.snap.Quotes[0].Symbol, a.snap.Quotes[1].Symbol)
	}

	// Simulate an in-flight engine snapshot produced before SetSymbols completed:
	// newer Seq, updated price, but old Quotes slice order (AAPL before NVDA).
	inFlight := testSnapshot()
	inFlight.Seq = 2
	qAAPL := inFlight.BySymbol["AAPL"]
	qAAPL.Price = 260
	inFlight = withQuote(inFlight, qAAPL)
	a.applyQuotes(inFlight)

	if a.snap.Quotes[0].Symbol != "NVDA" || a.snap.Quotes[1].Symbol != "AAPL" {
		t.Fatalf("in-flight snapshot reverted watchlist order: got [%s, %s], want [NVDA, AAPL]",
			a.snap.Quotes[0].Symbol, a.snap.Quotes[1].Symbol)
	}
	if q, ok := a.snap.Quote("AAPL"); !ok || q.Price != 260 {
		t.Fatalf("expected updated AAPL price 260, got ok=%v price=%v", ok, q.Price)
	}
	for _, rateSym := range market.RateSymbols() {
		if _, hasInFlight := inFlight.BySymbol[rateSym]; hasInFlight {
			if _, ok := a.snap.BySymbol[rateSym]; !ok {
				t.Fatalf("syncSnapshotOrder dropped converter rate symbol %s", rateSym)
			}
		}
	}
}

func TestSearchDropdownGroupedHighlightAndActions(t *testing.T) {
	store := testStore(t)
	_ = store.Update(func(c *config.Config) { _ = c.Add("ANT") })
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()
	a.symbolInput = "ANT"
	a.searchQuery = "ANT"
	a.searchResults = orderSearchResultsByGroup([]market.SearchResult{
		{Symbol: "ANTD", Name: "Direxion Daily Anthropic Bear 2X", ExchDisp: "NASDAQ", QuoteType: "ETF", Category: market.CategoryStocks},
		{Symbol: "ANT", Name: "Anthropic, PBC", ExchDisp: "NASDAQ", QuoteType: "EQUITY", Category: market.CategoryStocks},
		{Symbol: "UAMY", Name: "United States Antimony Corporation", ExchDisp: "NYSE", QuoteType: "EQUITY", Category: market.CategoryStocks},
		{Symbol: "ANUU", Name: "Leverage Shares 2X Long Anthropic", ExchDisp: "BATS", QuoteType: "ETF", Category: market.CategoryStocks},
	})
	a.searchSel = 3

	// Verify STOCKS precede ETFS after grouping.
	if a.searchResults[0].Symbol != "ANT" || a.searchResults[2].Symbol != "ANTD" {
		t.Fatalf("unexpected grouped order: %+v", a.searchResults)
	}

	// Verify case-insensitive highlight splitting.
	before, match, after, ok := splitHighlight("United States Antimony Corporation", "ANT")
	if !ok || before != "United States " || match != "Ant" || after != "imony Corporation" {
		t.Fatalf("splitHighlight = (%q, %q, %q, %v)", before, match, after, ok)
	}

	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)
	wlOpenRect, okWL := tt.Find("Watchlist")
	if !okWL {
		t.Fatal("Watchlist header missing")
	}
	for _, want := range []string{"STOCKS", "ETFS", "2", "NASDAQ", "NYSE", "BATS"} {
		if !tt.HasText(want) {
			t.Errorf("grouped dropdown missing %q; texts: %v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("Added ANT"); !ok {
		t.Fatal("existing watchlist symbol ANT should show Added checkmark button")
	}
	if _, ok := tt.Find("Add ANUU"); !ok {
		t.Fatal("unadded symbol ANUU should show Add plus button")
	}
	if err := tt.Click("Clear search"); err != nil {
		t.Fatalf("click Clear search: %v", err)
	}
	settle(tt)
	if a.symbolInput != "" || len(a.searchResults) != 0 {
		t.Fatalf("Clear search did not reset state: input=%q results=%d", a.symbolInput, len(a.searchResults))
	}
	wlClosedRect, okWL2 := tt.Find("Watchlist")
	if !okWL2 || wlClosedRect.Y != wlOpenRect.Y {
		t.Fatalf("floating dropdown shifted Watchlist Y: open=%v closed=%v", wlOpenRect.Y, wlClosedRect.Y)
	}
}

// Regression: refreshNow, Reveal, and Cleanup must be race-free under -race
// when invoked concurrently with background fetch goroutines.
func TestRefreshNowAndRevealConcurrentWithCleanupNoDataRace(t *testing.T) {
	store := testStore(t)
	e := market.New(0, nil)
	e.SetSymbols([]string{"AAPL"})
	a := New(store, e)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 40; i++ {
			a.Reveal()
			_ = a.isReady()
			_ = a.refreshing.Load()
		}
	}()
	for i := 0; i < 10; i++ {
		a.refreshNow()
		a.Cleanup()
	}
	<-done
}

// Regression: reloadFromStore (e.g. after importing a config backup) must
// immediately reorder and prune a.snap.Quotes to match the imported watchlist.
func TestReloadFromStoreSyncsSnapshotOrderImmediately(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	snap := testSnapshot()
	snap.Seq = 1
	a.applyQuotes(snap)

	if err := store.ImportJSON([]byte(`{"watchlist":["NVDA","AAPL"],"pinned":"NVDA"}`)); err != nil {
		t.Fatalf("ImportJSON: %v", err)
	}
	a.reloadFromStore()

	if len(a.snap.Quotes) != 2 || a.snap.Quotes[0].Symbol != "NVDA" || a.snap.Quotes[1].Symbol != "AAPL" {
		got := make([]string, len(a.snap.Quotes))
		for i, q := range a.snap.Quotes {
			got[i] = q.Symbol
		}
		t.Fatalf("reloadFromStore did not sync snapshot order/prune removed symbols: got %v, want [NVDA AAPL]", got)
	}
}

func TestExportStatusNotesStrippedProxyCredentialsAndCleanupResetsProbing(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.ProxyMode = config.ProxyCustom
		c.ProxyURL = "http://user:secret@127.0.0.1:7890"
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	out := filepath.Join(t.TempDir(), "backup.json")
	a.exportConfigTo(out)
	if !strings.Contains(a.settingsStatus, "credentials omitted") {
		t.Fatalf("expected export status to note omitted proxy credentials, got %q", a.settingsStatus)
	}

	a.sw.probing = true
	a.Cleanup()
	if a.sw.probing {
		t.Fatal("Cleanup did not reset a.sw.probing")
	}
}
