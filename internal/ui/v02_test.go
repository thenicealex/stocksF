package ui

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// uiStubFetcher keeps engine-backed tests completely offline.
type uiStubFetcher struct{}

func (uiStubFetcher) Fetch(_ context.Context, sym string) (market.Quote, error) {
	q := market.DemoQuote(sym, time.Now())
	q.Stale, q.Err = false, ""
	return q, nil
}

func fakeResults() []market.SearchResult {
	return []market.SearchResult{
		{
			Symbol: "PLTR", DisplaySymbol: "PLTR", Name: "Palantir Technologies Inc.",
			Exchange: "NMS", ExchDisp: "Nasdaq", QuoteType: "EQUITY",
			Category: market.CategoryStocks,
		},
		{
			Symbol: "^VIX", DisplaySymbol: "^VIX", Name: "CBOE Volatility Index",
			Exchange: "CBO", ExchDisp: "Cboe", QuoteType: "INDEX",
			Category: market.CategoryIndices,
		},
		{
			Symbol: "SOLUSDT", DisplaySymbol: "SOL-USD", Name: "Solana / Tether",
			Exchange: "Binance", ExchDisp: "Binance", QuoteType: "CRYPTOCURRENCY",
			Category: market.CategoryCrypto,
		},
	}
}

func offlineSearch(results []market.SearchResult) func(context.Context, *http.Client, string) ([]market.SearchResult, bool, error) {
	return func(_ context.Context, _ *http.Client, _ string) ([]market.SearchResult, bool, error) {
		return results, false, nil
	}
}

// afterHoursQuote gives AAPL a real After-Hours badge, an exchange and a
// flat post-market tail so the dashed reference line has context.
func afterHoursQuote(now time.Time) market.Quote {
	q := market.DemoQuote("AAPL", now)
	points := make([]market.Point, 0, 24)
	for i := 0; i < 24; i++ {
		v := 230.0
		if i < 21 {
			v = 230 + float64(i)*0.1
		}
		points = append(points, market.Point{
			Time: now.Add(-time.Duration(23-i) * time.Hour), Value: v,
		})
	}
	s := market.NewSeries(points)
	q.Session = market.SessionAfter
	q.Exchange = "NASDAQ"
	q.ReferencePrice = 230
	q.OpenPrice = 230
	q.Price = 232.1
	q.Stale, q.Err = false, ""
	q.Sparkline = s.Downsample(16)
	q.History = map[string]market.Series{
		market.Range1D: s, market.Range1W: s, market.Range1M: s,
	}
	return q
}

func withQuote(s market.Snapshot, q market.Quote) market.Snapshot {
	s.BySymbol[q.Symbol] = q
	for i := range s.Quotes {
		if s.Quotes[i].Symbol == q.Symbol {
			s.Quotes[i] = q
		}
	}
	return s
}

func TestViewCrosshairTooltipAndSessionBadge(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	q := afterHoursQuote(time.Now())
	a.snap = withQuote(testSnapshot(), q)
	a.recompute()
	a.hoverIdx = 2

	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	s := q.History[market.Range1D]
	point := s.Points[2]
	stamp := point.Time.Local().Format("Jan 2 15:04")
	price := formatPrice(point.Value)
	delta := formatPct(periodDelta(q, point.Value))
	for _, want := range []string{
		stamp, price, delta + " vs open",
		"After-Hours", "H 232.00 · L 230.00", "Flat after-hours", "Price history",
	} {
		if !tt.HasText(want) {
			t.Errorf("crosshair/session view missing %q; texts: %v", want, tt.Texts())
		}
	}
	if a.hoverIdx != 2 {
		t.Fatalf("chart.Select cleared the injected crosshair: %d", a.hoverIdx)
	}
	if r, ok := tt.Find(stamp); !ok || r.W <= 0 || r.H <= 0 {
		t.Errorf("tooltip has no laid-out text box: %+v %v", r, ok)
	}
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if !tt.HasText(stamp) || !tt.HasText("After-Hours") {
		t.Errorf("tooltip/session badge disappeared across frames: %v", tt.Texts())
	}

	// Selecting another symbol or range resets the persistent choice.
	a.selectSymbol("NVDA")
	if a.hoverIdx != -1 {
		t.Fatalf("selectSymbol did not reset the crosshair: %d", a.hoverIdx)
	}
	a.hoverIdx = 4
	a.rangeChanged()
	if a.hoverIdx != -1 {
		t.Fatalf("rangeChanged did not reset the crosshair: %d", a.hoverIdx)
	}
}

func TestViewAutocompleteDropdownAndPick(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()
	results := fakeResults()
	fake := offlineSearch(results)
	a.searchFn = fake
	a.searchQuery = "p"
	a.searchSel = 0
	a.searchGen++
	// Headless publication goes through the mutex-protected mailbox and is
	// drained by the very first frame.
	a.searchOnce(context.Background(), fake, nil, "p", a.searchGen, false)

	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	for _, want := range []string{
		"STOCKS", "NASDAQ",
		"INDICES", "^VIX", "CBOE Volatility Index", "CBOE",
		"CRYPTO", "SOLUSDT", "Solana / Tether", "BINANCE",
	} {
		if !tt.HasText(want) {
			t.Errorf("dropdown missing %q; texts: %v", want, tt.Texts())
		}
	}
	if a.searchOffline {
		t.Fatal("live search should not be marked offline")
	}

	if err := tt.Click("Pick PLTR"); err != nil {
		t.Fatalf("click autocomplete row: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if !containsSymbol(store.Config().Watchlist, "PLTR") {
		t.Fatalf("picked symbol not added: %v", store.Config().Watchlist)
	}
	if got := market.DisplayName("PLTR"); got != "Palantir Technologies Inc." {
		t.Fatalf("RegisterInstrument name = %q", got)
	}
	if a.selected != "PLTR" {
		t.Fatalf("selection = %q", a.selected)
	}
	if len(a.searchResults) != 0 || a.searchQuery != "" {
		t.Fatalf("search state not cleared: %q %v", a.searchQuery, a.searchResults)
	}
	if !tt.HasText("Added PLTR") {
		t.Errorf("missing add feedback: %v", tt.Texts())
	}
}

func TestViewAutocompleteOfflineStatusAndKeyboard(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	results := fakeResults()
	a.searchFn = offlineSearch(results)
	a.searchQuery = "p"
	a.searchResults = results
	a.searchOffline = true
	a.searchSel = -1
	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	if !tt.HasText("STOCKS") {
		t.Fatalf("dropdown group header missing: %v", tt.Texts())
	}
	if err := tt.Click("Symbol"); err != nil {
		t.Fatalf("focus search box: %v", err)
	}
	tt.Key(0, mui.KeyDown)
	settle(tt)
	if a.searchSel != 0 {
		t.Fatalf("Down did not highlight the first hit: %d", a.searchSel)
	}
	tt.Key(0, mui.KeyDown)
	settle(tt)
	if a.searchSel != 1 {
		t.Fatalf("Down did not advance: %d", a.searchSel)
	}
	tt.Key(0, mui.KeyUp)
	settle(tt)
	if a.searchSel != 0 {
		t.Fatalf("Up did not go back: %d", a.searchSel)
	}
	tt.Key(0, mui.KeyEscape)
	settle(tt)
	if !a.searchDismissed || a.searchSel != -1 {
		t.Fatalf("Escape did not dismiss the dropdown: %+v", a)
	}
	if tt.HasText("STOCKS") {
		t.Errorf("dropdown still visible after Escape: %v", tt.Texts())
	}
}

func TestViewEnterPicksHighlightedResult(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	results := fakeResults()
	a.searchFn = offlineSearch(results)
	a.searchQuery = "p"
	a.searchResults = results
	a.searchSel = 0
	a.symbolInput = "pal"
	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	if err := tt.Click("Symbol"); err != nil {
		t.Fatalf("focus search box: %v", err)
	}
	tt.Key(0, mui.KeyEnter)
	settle(tt)
	if !containsSymbol(store.Config().Watchlist, "PLTR") {
		t.Fatalf("Enter did not pick the highlighted result: %v", store.Config().Watchlist)
	}
	// Typed symbols still toggle when nothing is highlighted.
	a.searchResults = nil
	a.searchSel = -1
	a.symbolInput = "TSLA"
	a.submitSymbol()
	if !containsSymbol(store.Config().Watchlist, "TSLA") {
		t.Fatal("manual toggle regressed")
	}
}

func TestChooseSearchResultUpdatesEngine(t *testing.T) {
	store := testStore(t)
	engine := market.New(time.Minute, nil)
	engine.SetFetcher(uiStubFetcher{})
	a := New(store, engine)
	a.snap = testSnapshot()
	a.searchFn = offlineSearch(fakeResults())
	a.searchQuery = "p"
	a.searchResults = fakeResults()
	a.chooseSearchResult(0)

	if got := store.Config().Watchlist; !containsSymbol(got, "PLTR") {
		t.Fatalf("watchlist missing picked symbol: %v", got)
	}
	// SetSymbols + the async Refresh must make the new symbol visible.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := engine.Snapshot().Quote("PLTR"); ok {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("engine was not told about the new symbol")
}

func TestViewReorderAndRemove(t *testing.T) {
	_, store, tt := newHeadless(t)
	before := store.Config().Watchlist
	if len(before) < 2 || before[0] != "AAPL" || before[1] != "NVDA" {
		t.Fatalf("unexpected initial watchlist: %v", before)
	}
	hoverRow(t, tt, "AAPL")
	settle(tt)
	if err := tt.Click("Move AAPL down"); err != nil {
		t.Fatalf("click Move AAPL down: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	after := store.Config().Watchlist
	if after[0] != "NVDA" || after[1] != "AAPL" {
		t.Fatalf("reorder down failed: %v", after)
	}
	nvdaRect, okN := tt.Find("NVDA")
	aaplRect, okA := tt.Find("AAPL")
	if !okN || !okA || nvdaRect.Y >= aaplRect.Y {
		t.Fatalf("visible row order did not update on Move Down: NVDA.Y=%v AAPL.Y=%v", nvdaRect.Y, aaplRect.Y)
	}
	hoverRow(t, tt, "AAPL")
	settle(tt)
	if err := tt.Click("Move AAPL up"); err != nil {
		t.Fatalf("click Move AAPL up: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if got := store.Config().Watchlist; got[0] != "AAPL" || got[1] != "NVDA" {
		t.Fatalf("reorder up failed: %v", got)
	}
	nvdaRect, _ = tt.Find("NVDA")
	aaplRect, _ = tt.Find("AAPL")
	if aaplRect.Y >= nvdaRect.Y {
		t.Fatalf("visible row order did not update on Move Up: AAPL.Y=%v NVDA.Y=%v", aaplRect.Y, nvdaRect.Y)
	}

	// Hover NVDA and click Remove NVDA in the frosted hover overlay pill bar.
	hoverRow(t, tt, "NVDA")
	settle(tt)
	if err := tt.Click("Remove NVDA"); err != nil {
		t.Fatalf("click Remove NVDA: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if containsSymbol(store.Config().Watchlist, "NVDA") {
		t.Fatalf("NVDA was not removed: %v", store.Config().Watchlist)
	}
}

func TestRemoveButtonOnlyOnHoveredRow(t *testing.T) {
	_, _, tt := newHeadless(t)
	if tt.HasText("Remove NVDA") {
		t.Fatalf("row action dock must be hover-only: %v", tt.Texts())
	}
	r, ok := tt.Find("NVDA")
	if !ok {
		t.Fatalf("NVDA row missing: %v", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	for _, want := range []string{"Pin NVDA", "Move NVDA up", "Move NVDA down", "Alert NVDA", "Remove NVDA"} {
		if !tt.HasText(want) {
			t.Fatalf("hover did not reveal %q: %v", want, tt.Texts())
		}
	}
}

func TestViewFixedScrollKeepsChartAndConverter(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	now := time.Now()
	snap := market.Snapshot{Quotes: nil, BySymbol: map[string]market.Quote{}, Updated: now}
	for i := 0; i < 18; i++ {
		sym := []string{
			"AAPL", "NVDA", "MSFT", "TSLA", "AMZN", "GOOGL", "META", "AMD", "INTC",
			"^GSPC", "^DJI", "GC=F", "SI=F", "USDCNY=X", "EURUSD=X", "BTCUSDT",
			"ETHUSDT", "SOLUSDT",
		}[i]
		q := market.DemoQuote(sym, now)
		q.Stale, q.Err = false, ""
		snap.Quotes = append(snap.Quotes, q)
		snap.BySymbol[sym] = q
	}
	a.snap = snap
	a.recompute()
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)
	if !tt.HasText("18 shown") {
		t.Fatalf("rows missing: %v", tt.Texts())
	}
	for _, want := range []string{"Converter", "Price history", "To amount"} {
		r, ok := tt.Find(want)
		if !ok {
			t.Fatalf("%q missing: %v", want, tt.Texts())
		}
		if r.Y > 720 {
			t.Errorf("%q pushed off-screen at y=%v (scroll must stay fixed)", want, r.Y)
		}
	}
}

func TestAlertEditorSavesAndCrossingDisarms(t *testing.T) {
	a, store, tt := newHeadless(t)
	hoverRow(t, tt, "AAPL")
	settle(tt)
	if err := tt.Click("Alert AAPL"); err != nil {
		t.Fatalf("open alert editor: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	for _, want := range []string{"Alert: AAPL", "Above", "Below", "Save", "Cancel"} {
		if !tt.HasText(want) {
			t.Errorf("editor missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("Alert target price"); err != nil {
		t.Fatalf("focus target: %v; texts: %v", err, tt.Texts())
	}
	tt.Type("100")
	settle(tt)
	if err := tt.Click("Save alert"); err != nil {
		t.Fatalf("save alert: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	al, ok := store.Config().Alert("AAPL")
	if !ok || !al.Armed || al.Target != 100 || al.Direction != config.AlertAbove {
		t.Fatalf("alert not armed: %+v %v", al, ok)
	}
	if !tt.HasText("Active alert AAPL") {
		t.Errorf("active alert bell missing: %v", tt.Texts())
	}

	// A fresh, non-stale quote above the target fires once and disarms.
	snap := testSnapshot()
	q := snap.BySymbol["AAPL"]
	q.Price = 150
	q.Stale, q.Err = false, ""
	snap = withQuote(snap, q)
	// Feed through the main-thread half of OnQuotes (no run loop needed).
	a.applyQuotes(snap)
	if al, ok := store.Config().Alert("AAPL"); !ok || al.Armed {
		t.Fatalf("crossed alert must be disarmed: %+v %v", al, ok)
	}
	settle(tt)
	if tt.HasText("Active alert AAPL") {
		t.Errorf("disarmed alert should hide active bell indicator: %v", tt.Texts())
	}
}

func TestStaleAndOfflineQuotesNeverFireAlerts(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: 100})
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	if a.isReady() {
		t.Fatal("headless app must not be ready (no notification calls)")
	}

	stale := testSnapshot()
	q := stale.BySymbol["AAPL"]
	q.Price, q.Stale, q.Err = 150, true, "cached"
	stale = withQuote(stale, q)
	a.applyQuotes(stale)
	if al, ok := store.Config().Alert("AAPL"); !ok || !al.Armed {
		t.Fatalf("stale quote disarmed the rule: %+v %v", al, ok)
	}

	offline := testSnapshot()
	q = offline.BySymbol["AAPL"]
	q.Price, q.Stale, q.Err = 150, false, ""
	offline = withQuote(offline, q)
	offline.Offline = true
	a.applyQuotes(offline)
	if al, ok := store.Config().Alert("AAPL"); !ok || !al.Armed {
		t.Fatalf("offline snapshot disarmed the rule: %+v %v", al, ok)
	}

	fresh := testSnapshot()
	q = fresh.BySymbol["AAPL"]
	q.Price, q.Stale, q.Err = 150, false, ""
	fresh = withQuote(fresh, q)
	a.applyQuotes(fresh)
	a.applyQuotes(fresh) // a repeat must not re-fire
	if al, ok := store.Config().Alert("AAPL"); !ok || al.Armed {
		t.Fatalf("fresh crossing did not disarm once: %+v %v", al, ok)
	}
}

func TestAlertBadgeRemovesRule(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertBelow, Target: 123.5})
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	a.snap = testSnapshot()
	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	if !tt.HasText("Active alert AAPL") {
		t.Fatalf("below alert indicator missing: %v", tt.Texts())
	}
	hoverRow(t, tt, "AAPL")
	settle(tt)
	if err := tt.Click("Alert AAPL"); err != nil {
		t.Fatalf("open alert editor: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if err := tt.Click("Remove alert in editor"); err != nil {
		t.Fatalf("remove alert in editor: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if _, ok := store.Config().Alert("AAPL"); ok {
		t.Fatal("alert editor did not remove the alert rule")
	}
}

func TestRowFitsAlertBadgeAndHoverRemove(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: 300})
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	a.snap = testSnapshot()
	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	if !tt.HasText("Active alert AAPL") {
		t.Fatalf("resting alert indicator missing: %v", tt.Texts())
	}
	hoverRow(t, tt, "AAPL")
	settle(tt)
	if err := tt.Click("Remove AAPL"); err != nil {
		t.Fatalf("click Remove AAPL: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if containsSymbol(store.Config().Watchlist, "AAPL") {
		t.Fatal("remove action did not work with an alert present")
	}
}

func TestRotationAndLaunchAtLoginPlumbing(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		c.RotateTray = true
		c.RotationSeconds = 9
		c.LaunchAtLogin = true
	}); err != nil {
		t.Fatal(err)
	}
	a := New(store, nil)
	if a.isReady() || a.tray != nil || a.panel != nil {
		t.Fatal("New must remain headless")
	}
	if !a.rotateTray || !a.launchAtLogin || a.rotationSeconds() != 9 {
		t.Fatalf("v0.2 defaults not seeded: %+v", a)
	}
	list := store.Config().Watchlist
	if got := a.traySymbol(); got != list[0] {
		t.Fatalf("initial rotation symbol = %q, want %q", got, list[0])
	}
	a.rotationIdx = 1
	if got := a.traySymbol(); got != list[1] {
		t.Fatalf("rotated symbol = %q, want %q", got, list[1])
	}

	a.rotateTray = false
	a.rotationChanged()
	if store.Config().RotateTray || a.traySymbol() != store.Config().Pinned {
		t.Fatal("rotation switch did not persist / fall back to the pinned symbol")
	}
	a.launchAtLogin = false
	a.launchAtLoginChanged() // a.isReady() is false: no mygo.App call
	if store.Config().LaunchAtLogin {
		t.Fatal("launch-at-login switch did not persist")
	}
	if a.isReady() {
		t.Fatal("headless plumbing must never touch the run loop")
	}
	if err := store.Update(func(c *config.Config) { c.RotationSeconds = 1 }); err != nil {
		t.Fatal(err)
	}
	if got := a.rotationSeconds(); got != 5 {
		t.Fatalf("rotation seconds not clamped: %d", got)
	}
}

func TestTrayFlashTitleKeepsFixedWidth(t *testing.T) {
	q := market.Quote{Symbol: "AAPL", Price: 232.5, ChangePct: 1.23}
	for _, dir := range []int{-1, 0, 1} {
		title := formatTrayTitleFlash(q, dir)
		if n := utf8.RuneCountInString(title); n != trayTitleWidth() {
			t.Errorf("flash title %q has %d runes, want %d", title, n, trayTitleWidth())
		}
	}
	if got := formatTrayTitleFlash(q, 1); !strings.Contains(got, "▲") {
		t.Errorf("up flash missing marker: %q", got)
	}
	if got := formatTrayTitleFlash(q, -1); !strings.Contains(got, "▼") {
		t.Errorf("down flash missing marker: %q", got)
	}
	if got := formatTrayTitle(q); got != formatTrayTitleFlash(q, 0) {
		t.Errorf("plain title changed: %q", got)
	}
}

func TestDarkAwareColorsAndTrayIcon(t *testing.T) {
	light, dark := mui.LightTheme(), mui.DarkTheme()
	if trendColor(light, 1) == trendColor(dark, 1) ||
		trendColor(light, -1) == trendColor(dark, -1) {
		t.Fatal("trend colors do not follow Theme.Dark")
	}
	lf, lb := sessionColors(light, market.SessionRegular)
	df, db := sessionColors(dark, market.SessionRegular)
	if lf == df || lb == db {
		t.Fatal("session pill colors do not follow the theme")
	}
	if _, muted := sessionColors(light, market.SessionClosed); muted == light.Success {
		t.Fatal("closed session must not use the positive tint")
	}
	lfill, link := inverseColors(light)
	dfill, dink := inverseColors(dark)
	if lfill == dfill || link == dink {
		t.Fatal("tooltip inverse colors do not follow the theme")
	}
	if lfill != light.Text || link != light.Background {
		t.Fatalf("inverse fallback wrong: %v %v", lfill, link)
	}
	if bytes.Equal(trayDotPNG(1, true), trayDotPNG(1, false)) {
		t.Fatal("tray dot ignores the menu bar appearance")
	}
	if bytes.Equal(trayDotPNG(1, true), trayDotPNG(-1, true)) {
		t.Fatal("up/down tray dots are identical")
	}
	if _, err := png.Decode(bytes.NewReader(trayDotPNG(0, false))); err != nil {
		t.Fatalf("tray icon is not a PNG: %v", err)
	}
}

func TestDarkViewDoesNotCrash(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = withQuote(testSnapshot(), afterHoursQuote(time.Now()))
	a.recompute()
	a.hoverIdx = 2
	a.searchFn = offlineSearch(fakeResults())
	a.searchQuery = "p"
	a.searchResults = fakeResults()
	_ = store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: 300})
	})
	tt := mui.NewTesterWith(a.view, 420, 720, mui.TesterOptions{Dark: true})
	settle(tt)
	for _, want := range []string{
		"stocksF", "Watchlist", "Converter", "Price history",
		"After-Hours", "STOCKS",
	} {
		if !tt.HasText(want) {
			t.Errorf("dark view missing %q: %v", want, tt.Texts())
		}
	}
	// Dismiss the floating search overlay so hover reaches the AAPL watchlist row.
	a.dismissSearch()
	settle(tt)
	hoverRow(t, tt, "AAPL")
	settle(tt)
	if !tt.HasText("Alert AAPL") {
		t.Errorf("dark view missing %q after dismissing search: %v", "Alert AAPL", tt.Texts())
	}
}

func TestAppleScriptEscaping(t *testing.T) {
	got := appleScriptString(`a\b"c`)
	want := `"a\\b\"c"`
	if got != want {
		t.Fatalf("appleScriptString = %q, want %q", got, want)
	}
	if got := shortError(strings.Repeat("x", 200)); utf8.RuneCountInString(got) > 91 {
		t.Fatalf("status text not bounded: %d", utf8.RuneCountInString(got))
	}
}

func TestFooterSwitchesAreBoundAndHeadless(t *testing.T) {
	a, store, tt := newHeadless(t)
	// Rotate and Launch at Login now live in the tray right-click menu to keep
	// the flyout footer decluttered.
	if err := tt.Click("Rotate tray"); err == nil {
		t.Fatalf("unexpected Rotate tray switch still in footer")
	}
	if err := tt.Click("Launch at Login"); err == nil {
		t.Fatalf("unexpected Launch at Login switch still in footer")
	}
	a.rotateTray = true
	a.rotationChanged()
	if !a.rotateTray || !store.Config().RotateTray {
		t.Fatalf("rotate toggle not bound: %+v %+v", a.rotateTray, store.Config())
	}
	a.launchAtLogin = true
	a.launchAtLoginChanged()
	if !a.launchAtLogin || !store.Config().LaunchAtLogin {
		t.Fatalf("login toggle not bound: %+v %+v", a.launchAtLogin, store.Config())
	}
	if a.isReady() {
		t.Fatal("headless switches must not touch mygo.App")
	}
}

func TestRevealAndCleanupAreHarmlessHeadless(t *testing.T) {
	a := New(testStore(t), nil)
	a.Reveal() // must not call RunOnMain without a run loop
	if a.isReady() || a.panel != nil || a.tray != nil {
		t.Fatal("Reveal created native state headlessly")
	}
	tt := mui.NewTester(a.view, 420, 720)
	tt.Frame()
	a.quit()
	a.Cleanup()
	if a.isReady() {
		t.Fatal("Cleanup left ready set")
	}
}

func TestViewDoesNotTouchRunLoopOrEngine(t *testing.T) {
	store := testStore(t)
	engine := market.New(time.Minute, nil)
	engine.SetFetcher(uiStubFetcher{})
	a := New(store, engine)
	a.snap = testSnapshot()
	a.recompute()
	a.hoverIdx = 2
	tt := mui.NewTester(a.view, 420, 720)
	for i := 0; i < 6; i++ {
		tt.Frame()
	}
	if a.isReady() || a.tray != nil || a.panel != nil {
		t.Fatal("rendering created native objects")
	}
	if got := engine.Snapshot(); len(got.Quotes) != 0 {
		t.Fatalf("rendering triggered a refresh: %d quotes", len(got.Quotes))
	}
	a.Cleanup()
}

func TestStaleTrayTitleIsMarkedWithoutChangingWidth(t *testing.T) {
	live := market.Quote{Symbol: "AAPL", Price: 232.5, ChangePct: 1.23}
	stale := live
	stale.Stale = true
	stale.Err = "offline sample data"

	title := formatTrayTitleFlash(stale, 0)
	if !strings.Contains(title, "~") {
		t.Fatalf("stale quote not marked in the tray: %q", title)
	}
	if n := utf8.RuneCountInString(title); n != trayTitleWidth() {
		t.Fatalf("stale title has %d runes, want %d", n, trayTitleWidth())
	}
	if strings.Contains(formatTrayTitleFlash(live, 0), "~") {
		t.Fatal("live quote must not carry the stale marker")
	}
	// A real price flash still wins over the stale marker.
	if got := formatTrayTitleFlash(stale, 1); !strings.Contains(got, "▲") || strings.Contains(got, "~") {
		t.Fatalf("flash should take precedence: %q", got)
	}
}
