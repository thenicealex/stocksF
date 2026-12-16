package ui

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

// H8: When registering a new global hotkey fails after unregistering the
// previous shortcut, applyGlobalHotkey must re-register the previous shortcut
// and restore a.registeredHotkey.
func TestApplyGlobalHotkeyRestoresPreviousOnFailure(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.ready.Store(true)

	active := map[string]bool{}
	var events []string
	a.hotkeyRegisterFn = func(accel string, _ mygo.GlobalShortcutOptions, _ func()) error {
		events = append(events, "reg:"+accel)
		if accel == "Cmd+Shift+K" {
			return errors.New("hotkey conflict")
		}
		active[accel] = true
		return nil
	}
	a.hotkeyUnregisterFn = func(accel string) {
		events = append(events, "unreg:"+accel)
		delete(active, accel)
	}

	if err := a.applyGlobalHotkey("Cmd+Shift+M"); err != nil {
		t.Fatalf("initial hotkey registration failed: %v", err)
	}
	if a.registeredHotkey != "Cmd+Shift+M" || !active["Cmd+Shift+M"] {
		t.Fatalf("initial registration state wrong: reg=%q active=%v", a.registeredHotkey, active)
	}

	err := a.applyGlobalHotkey("Cmd+Shift+K")
	if err == nil {
		t.Fatal("expected hotkey conflict error")
	}
	if a.registeredHotkey != "Cmd+Shift+M" {
		t.Fatalf("registeredHotkey = %q, want restored Cmd+Shift+M", a.registeredHotkey)
	}
	if !active["Cmd+Shift+M"] || active["Cmd+Shift+K"] {
		t.Fatalf("active hotkeys after failed switch = %v, want only Cmd+Shift+M", active)
	}
	wantEvents := []string{"reg:Cmd+Shift+M", "unreg:Cmd+Shift+M", "reg:Cmd+Shift+K", "reg:Cmd+Shift+M"}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}
}

// H9: saveAlert must reject non-finite targets ("NaN", "Inf", "+Inf", "Infinity")
// without arming an alert or closing the editor.
func TestSaveAlertRejectsNonFinite(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)

	for _, bad := range []string{"NaN", "Inf", "+Inf", "Infinity"} {
		a.openAlertEditor("AAPL")
		a.alertTarget = bad
		a.saveAlert()
		if a.alertSymbol != "AAPL" {
			t.Fatalf("saveAlert(%q) closed editor (alertSymbol=%q)", bad, a.alertSymbol)
		}
		if a.alertHint != "Enter a positive target price" {
			t.Fatalf("saveAlert(%q) hint = %q, want Enter a positive target price", bad, a.alertHint)
		}
		if al, ok := store.Config().Alert("AAPL"); ok {
			t.Fatalf("saveAlert(%q) armed unexpected alert: %+v", bad, al)
		}
	}
}

// M14: toggleSymbol must report accurate feedback for invalid symbols, full
// watchlists, and sole remaining symbols, and must call syncSnapshotOrder when
// removing a symbol.
func TestToggleSymbolEdgeCasesAndSyncSnapshotOrder(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()

	// Invalid symbol must not claim "Removed ...".
	a.symbolInput = "bad!sym"
	a.toggleSymbol()
	if strings.Contains(a.symbolHint, "Removed") || !strings.Contains(a.symbolHint, "Invalid") {
		t.Fatalf("invalid symbol hint = %q, want invalid feedback", a.symbolHint)
	}

	// Normal removal must prune a.snap immediately via syncSnapshotOrder.
	a.symbolInput = "NVDA"
	a.toggleSymbol()
	if a.symbolHint != "Removed NVDA" {
		t.Fatalf("remove hint = %q", a.symbolHint)
	}
	if _, ok := a.snap.Quote("NVDA"); ok {
		t.Fatal("toggleSymbol removal did not call syncSnapshotOrder to prune NVDA from a.snap")
	}

	// Removing the sole remaining symbol must be rejected accurately.
	for _, sym := range store.Config().Watchlist[1:] {
		a.removeSymbol(sym)
	}
	sole := store.Config().Watchlist[0]
	a.symbolInput = sole
	a.toggleSymbol()
	if strings.Contains(a.symbolHint, "Removed") || strings.Contains(a.symbolHint, "Added") {
		t.Fatalf("sole symbol toggle hint = %q, must not claim Added or Removed", a.symbolHint)
	}
	if !store.Config().Contains(sole) {
		t.Fatalf("sole symbol %q was unexpectedly removed", sole)
	}

	// Full watchlist must not claim "Removed <sym>".
	for i := len(store.Config().Watchlist); i < config.MaxWatchlistSymbols; i++ {
		sym := fmt.Sprintf("SYM%02d", i)
		if err := store.Update(func(c *config.Config) { _ = c.Add(sym) }); err != nil {
			t.Fatal(err)
		}
	}
	a.symbolInput = "EXTRA"
	a.toggleSymbol()
	if strings.Contains(a.symbolHint, "Removed") || !strings.Contains(a.symbolHint, "full") {
		t.Fatalf("full watchlist hint = %q, want full feedback", a.symbolHint)
	}
	if store.Config().Contains("EXTRA") {
		t.Fatal("EXTRA should not be added to a full watchlist")
	}
}

// M15: exportConfigAction and importConfigAction async callbacks must call
// invalidateSettings() after updating settingsStatus on both success and failure.
func TestExportAndImportAsyncCallbacksInvalidateSettingsAfterStatus(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.ready.Store(true)
	a.themeSourceFn = func(mygo.ThemeSource) {}
	a.hotkeyRegisterFn = func(string, mygo.GlobalShortcutOptions, func()) error { return nil }
	a.hotkeyUnregisterFn = func(string) {}
	defer a.Cleanup()

	var mu sync.Mutex
	var statusesAtInvalidate []string
	doneCh := make(chan struct{}, 8)
	a.onInvalidateSettingsFn = func() {
		mu.Lock()
		statusesAtInvalidate = append(statusesAtInvalidate, a.settingsStatus)
		mu.Unlock()
	}
	a.runOnMainFn = func(fn func()) {
		fn()
		doneCh <- struct{}{}
	}
	a.errorDialogFn = func(string, string) {}

	// 1. Export success
	exportPath := filepath.Join(t.TempDir(), "backup.json")
	a.saveDialogFn = func() (string, error) { return exportPath, nil }
	a.exportConfigAction()
	<-doneCh
	mu.Lock()
	if len(statusesAtInvalidate) == 0 || !strings.HasPrefix(statusesAtInvalidate[len(statusesAtInvalidate)-1], "Exported ") {
		mu.Unlock()
		t.Fatalf("export success did not invalidate after status update: %v", statusesAtInvalidate)
	}
	statusesAtInvalidate = nil
	mu.Unlock()

	// 2. Export failure (target is a directory)
	badExportPath := t.TempDir()
	a.saveDialogFn = func() (string, error) { return badExportPath, nil }
	a.exportConfigAction()
	<-doneCh
	mu.Lock()
	if len(statusesAtInvalidate) == 0 || !strings.HasPrefix(statusesAtInvalidate[len(statusesAtInvalidate)-1], "Export failed:") {
		mu.Unlock()
		t.Fatalf("export failure did not invalidate after status update: %v", statusesAtInvalidate)
	}
	statusesAtInvalidate = nil
	mu.Unlock()

	// 3. Import success (must invalidate AFTER settingsStatus is set, even though reloadFromStore invalidates earlier)
	a.settingsStatus = ""
	a.openDialogFn = func() ([]string, error) { return []string{exportPath}, nil }
	a.importConfigAction()
	<-doneCh
	mu.Lock()
	if len(statusesAtInvalidate) < 2 || !strings.HasPrefix(statusesAtInvalidate[len(statusesAtInvalidate)-1], "Imported ") {
		mu.Unlock()
		t.Fatalf("import success did not invalidate after updating settingsStatus: %v", statusesAtInvalidate)
	}
	statusesAtInvalidate = nil
	mu.Unlock()

	// 4. Import failure (invalid JSON)
	badImport := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badImport, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.openDialogFn = func() ([]string, error) { return []string{badImport}, nil }
	a.importConfigAction()
	<-doneCh
	mu.Lock()
	if len(statusesAtInvalidate) == 0 || !strings.HasPrefix(statusesAtInvalidate[len(statusesAtInvalidate)-1], "Import failed:") {
		mu.Unlock()
		t.Fatalf("import failure did not invalidate after status update: %v", statusesAtInvalidate)
	}
	mu.Unlock()
}

// M16: launchAtLoginChanged must call SetOpenAtLogin before persisting, revert
// and avoid persisting on error, report to settingsStatus (not footerStatus),
// and call invalidateSettings.
func TestLaunchAtLoginFailureRevertsAndReportsToSettingsStatus(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.ready.Store(true)

	a.setOpenAtLoginFn = func(bool) error {
		return errors.New("app bundle required")
	}

	a.launchAtLogin = true
	a.launchAtLoginChanged()

	if a.launchAtLogin {
		t.Fatal("launchAtLogin was not reverted on SetOpenAtLogin error")
	}
	if store.Config().LaunchAtLogin {
		t.Fatal("LaunchAtLogin was persisted despite SetOpenAtLogin error")
	}
	if !strings.Contains(a.settingsStatus, "Login item unavailable") {
		t.Fatalf("settingsStatus = %q, want Login item unavailable", a.settingsStatus)
	}
	if a.footerStatus != "" {
		t.Fatalf("footerStatus must stay empty (status belongs in settingsStatus), got %q", a.footerStatus)
	}
	if a.sw.invalidates != 1 {
		t.Fatalf("invalidates = %d, want 1", a.sw.invalidates)
	}

	// Successful change persists and updates settingsStatus.
	a.setOpenAtLoginFn = func(bool) error { return nil }
	a.launchAtLogin = true
	a.launchAtLoginChanged()
	if !a.launchAtLogin || !store.Config().LaunchAtLogin {
		t.Fatal("successful LaunchAtLogin change was not persisted")
	}
	if a.settingsStatus != "Starts at login" {
		t.Fatalf("settingsStatus = %q, want Starts at login", a.settingsStatus)
	}
	if a.sw.invalidates != 2 {
		t.Fatalf("invalidates = %d, want 2", a.sw.invalidates)
	}
}

// M17: Removing the symbol currently open in the alert editor (via removeSymbol
// or toggleSymbol) must cancel the alert editor so orphan alerts cannot be saved.
func TestRemoveAndToggleSymbolCancelMatchingAlertEditor(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)

	// Removing a different symbol leaves the alert editor open.
	a.openAlertEditor("NVDA")
	a.alertTarget = "250"
	a.removeSymbol("^GSPC")
	if a.alertSymbol != "NVDA" {
		t.Fatalf("removing unrelated symbol closed alert editor: %q", a.alertSymbol)
	}

	// Removing NVDA via removeSymbol closes the editor and blocks orphan saveAlert.
	a.removeSymbol("NVDA")
	if a.alertSymbol != "" {
		t.Fatalf("removeSymbol(NVDA) left alertSymbol=%q open", a.alertSymbol)
	}
	a.saveAlert()
	if al, ok := store.Config().Alert("NVDA"); ok {
		t.Fatalf("orphan alert saved for removed NVDA: %+v", al)
	}

	// Removing BTCUSDT via toggleSymbol also closes the editor.
	a.openAlertEditor("BTCUSDT")
	a.alertTarget = "99000"
	a.symbolInput = "BTCUSDT"
	a.toggleSymbol()
	if a.alertSymbol != "" {
		t.Fatalf("toggleSymbol removal left alertSymbol=%q open", a.alertSymbol)
	}
	a.saveAlert()
	if al, ok := store.Config().Alert("BTCUSDT"); ok {
		t.Fatalf("orphan alert saved for toggled-off BTCUSDT: %+v", al)
	}
}

// M18: When a category filter is active, moveSymbol swaps adjacent matching
// symbols in Watchlist and Move Up/Down button enabled states reflect the
// filtered list boundaries.
func TestFilteredWatchlistMoveSymbolAndButtonBoundaries(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.Watchlist = []string{"AAPL", "^GSPC", "NVDA", "BTCUSDT", "MSFT"}
		c.Pinned = "AAPL"
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	snap := testSnapshot()
	msft := market.DemoQuote("MSFT", time.Now())
	msft.Stale, msft.Err = false, ""
	snap = withQuote(snap, msft)
	a.snap = snap
	a.syncSnapshotOrder()

	a.setFilter(market.CategoryStocks)

	if idx, total := a.watchlistPosition("AAPL"); idx != 0 || total != 3 {
		t.Fatalf("filtered pos(AAPL) = (%d,%d), want (0,3)", idx, total)
	}
	if idx, total := a.watchlistPosition("NVDA"); idx != 1 || total != 3 {
		t.Fatalf("filtered pos(NVDA) = (%d,%d), want (1,3)", idx, total)
	}
	if idx, total := a.watchlistPosition("MSFT"); idx != 2 || total != 3 {
		t.Fatalf("filtered pos(MSFT) = (%d,%d), want (2,3)", idx, total)
	}

	// Moving NVDA up while filtered to Stocks swaps with AAPL, skipping ^GSPC.
	a.moveSymbol("NVDA", -1)
	want := []string{"NVDA", "^GSPC", "AAPL", "BTCUSDT", "MSFT"}
	if got := store.Config().Watchlist; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("filtered move up = %v, want %v", got, want)
	}

	// Moving AAPL down while filtered to Stocks swaps with MSFT, skipping BTCUSDT.
	a.moveSymbol("AAPL", 1)
	want = []string{"NVDA", "^GSPC", "MSFT", "BTCUSDT", "AAPL"}
	if got := store.Config().Watchlist; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("filtered move down = %v, want %v", got, want)
	}

	// Boundary moves in filtered view are no-ops.
	a.moveSymbol("NVDA", -1)
	a.moveSymbol("AAPL", 1)
	if got := store.Config().Watchlist; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("boundary filtered moves mutated order: %v", got)
	}

	// Verify Move Up / Move Down hover buttons reflect filtered boundaries in UI.
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)
	hoverRow(t, tt, "NVDA")
	settle(tt)
	// First in filtered Stocks: Move NVDA up is disabled so clicking does not move NVDA.
	_ = tt.Click("Move NVDA up")
	settle(tt)
	if got := store.Config().Watchlist; got[0] != "NVDA" {
		t.Fatalf("disabled Move NVDA up should not move first filtered item: %v", got)
	}
	// Last in filtered Stocks: Move AAPL down is disabled, Move AAPL up swaps with MSFT.
	hoverRow(t, tt, "AAPL")
	settle(tt)
	_ = tt.Click("Move AAPL down")
	settle(tt)
	if got := store.Config().Watchlist; got[len(got)-1] != "AAPL" {
		t.Fatalf("disabled Move AAPL down should not move last filtered item: %v", got)
	}
	if err := tt.Click("Move AAPL up"); err != nil {
		t.Fatalf("click Move AAPL up: %v", err)
	}
	settle(tt)
	wantAfterUI := []string{"NVDA", "^GSPC", "AAPL", "BTCUSDT", "MSFT"}
	if got := store.Config().Watchlist; strings.Join(got, ",") != strings.Join(wantAfterUI, ",") {
		t.Fatalf("UI filtered Move AAPL up = %v, want %v", got, wantAfterUI)
	}
}

// M19: flashOnQuotes timer callbacks from older generations or before Cleanup
// must be ignored so they never clear a newer flash.
func TestFlashOnQuotesIgnoresStaleGenerationAndCleanup(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.ready.Store(true)
	a.flashDelay = 5 * time.Millisecond
	a.updateTrayFn = func() {}

	mainQueue := make(chan func(), 8)
	a.runOnMainFn = func(fn func()) {
		mainQueue <- fn
	}

	prev := testSnapshot()
	qPrev := prev.BySymbol["AAPL"]
	qPrev.Price = 200
	prev = withQuote(prev, qPrev)

	// Flash #1: price up -> flashDir = 1
	snap1 := testSnapshot()
	q1 := snap1.BySymbol["AAPL"]
	q1.Price = 210
	snap1 = withQuote(snap1, q1)
	a.snap = snap1
	a.flashOnQuotes(prev)
	if a.flashDir != 1 {
		t.Fatalf("flash #1 dir = %d, want 1", a.flashDir)
	}
	cb1 := <-mainQueue

	// Flash #2 before cb1 executes on main thread: price down -> flashDir = -1
	snap2 := testSnapshot()
	q2 := snap2.BySymbol["AAPL"]
	q2.Price = 205
	snap2 = withQuote(snap2, q2)
	a.snap = snap2
	a.flashOnQuotes(snap1)
	if a.flashDir != -1 {
		t.Fatalf("flash #2 dir = %d, want -1", a.flashDir)
	}
	cb2 := <-mainQueue

	// Stale cb1 must NOT clear flash #2.
	cb1()
	if a.flashDir != -1 {
		t.Fatalf("stale timer callback cleared newer flashDir: got %d, want -1", a.flashDir)
	}

	// Current cb2 DOES clear flash #2.
	cb2()
	if a.flashDir != 0 {
		t.Fatalf("current timer callback did not clear flashDir: got %d, want 0", a.flashDir)
	}

	// Flash #3 followed by Cleanup() + re-Ready() must ignore pre-Cleanup callback.
	snap3 := testSnapshot()
	q3 := snap3.BySymbol["AAPL"]
	q3.Price = 215
	snap3 = withQuote(snap3, q3)
	a.snap = snap3
	a.flashOnQuotes(snap2)
	cb3 := <-mainQueue

	a.Cleanup()
	a.ready.Store(true)
	a.flashDir = -1
	cb3()
	if a.flashDir != -1 {
		t.Fatalf("pre-Cleanup callback cleared new session flashDir: got %d, want -1", a.flashDir)
	}
}

// M20: Leaving networkSection (filter != "", jumpToSetting, selectSection,
// hideSettings) must reset proxyFocused so returning never fires a spurious
// pendingProxyCommit.
func TestNetworkProxyFocusResetOnLeavePreventsSpuriousCommit(t *testing.T) {
	a, _, tt := newSettingsTester(t)

	mustClick(t, tt, "Network section")
	mustClick(t, tt, "Custom")
	a.proxyURLText = ""
	a.sw.proxyErr = ""
	a.sw.pendingProxyCommit = false

	// 1. Leaving via sidebar filter != ""
	a.sw.proxyFocused = true
	a.sw.filter = "login"
	settle(tt)
	if a.sw.proxyFocused {
		t.Fatal("proxyFocused must reset when filter != \"\"")
	}
	a.sw.filter = ""
	settle(tt)
	if a.sw.pendingProxyCommit || a.sw.proxyErr != "" {
		t.Fatalf("spurious proxy commit after clearing filter: pending=%v err=%q", a.sw.pendingProxyCommit, a.sw.proxyErr)
	}

	// 2. Leaving via jumpToSetting
	a.sw.proxyFocused = true
	a.sw.filter = "proxy"
	a.jumpToSetting(secNetwork)
	if a.sw.proxyFocused {
		t.Fatal("jumpToSetting must reset proxyFocused")
	}
	settle(tt)
	if a.sw.pendingProxyCommit || a.sw.proxyErr != "" {
		t.Fatalf("spurious proxy commit after jumpToSetting: pending=%v err=%q", a.sw.pendingProxyCommit, a.sw.proxyErr)
	}

	// 3. Leaving via selectSection
	a.sw.proxyFocused = true
	a.selectSection(secGeneral)
	if a.sw.proxyFocused {
		t.Fatal("selectSection must reset proxyFocused")
	}
	a.sw.proxyErr = ""
	a.sw.pendingProxyCommit = false
	a.selectSection(secNetwork)
	settle(tt)
	if a.sw.pendingProxyCommit || a.sw.proxyErr != "" {
		t.Fatalf("spurious proxy commit after selectSection round-trip: pending=%v err=%q", a.sw.pendingProxyCommit, a.sw.proxyErr)
	}

	// 4. Leaving via hideSettings
	a.sw.proxyFocused = true
	a.hideSettings()
	if a.sw.proxyFocused {
		t.Fatal("hideSettings must reset proxyFocused")
	}
	settle(tt)
	if a.sw.pendingProxyCommit || a.sw.proxyErr != "" {
		t.Fatalf("spurious proxy commit after hideSettings: pending=%v err=%q", a.sw.pendingProxyCommit, a.sw.proxyErr)
	}
}

type blockingRoundTripper struct {
	startedOnce sync.Once
	started     chan struct{}
	gate        chan struct{}
}

func (b *blockingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	b.startedOnce.Do(func() { close(b.started) })
	<-b.gate
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("{}")),
		Header:     make(http.Header),
	}, nil
}

// M21: Overlapping refreshNow calls must drop via CompareAndSwap so a second
// click never clears a.refreshing while the first fetch is still in flight.
func TestRefreshNowDropsOverlappingCallsWhileInFlight(t *testing.T) {
	rt := &blockingRoundTripper{
		started: make(chan struct{}),
		gate:    make(chan struct{}),
	}
	engine := market.New(0, &http.Client{Transport: rt})
	engine.SetSymbols([]string{"AAPL"})
	engine.SetWSEnabled(false)

	a := New(testStore(t), engine)
	defer a.Cleanup()

	a.refreshNow()
	<-rt.started
	if !a.refreshing.Load() {
		t.Fatal("expected refreshing=true while first refresh is in flight")
	}

	// Second and third clicks while first fetch is still blocked on rt.gate.
	a.refreshNow()
	a.refreshNow()
	time.Sleep(25 * time.Millisecond)
	if !a.refreshing.Load() {
		t.Fatal("overlapping refreshNow cleared refreshing while first fetch was still in flight")
	}

	close(rt.gate)
	deadline := time.Now().Add(2 * time.Second)
	for a.refreshing.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if a.refreshing.Load() {
		t.Fatal("refreshing remained true after in-flight fetch finished")
	}
}
