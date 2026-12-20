package ui

import (
	"strings"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// v0.3 adds diagnostics and proxy settings to the flyout. These tests are
// deliberately headless: the app never becomes ready, so no native App,
// Tray, Flyout, notification or RunOnMain call is ever made.

func TestDiagnosticsPanelShowsProvidersAndProxyState(t *testing.T) {
	a, _, tt := newHeadless(t)
	a.snap.Diagnostics = []market.Diagnostic{
		{Symbol: "AAPL", Provider: "yahoo", Status: 403, Reason: "geo blocked", At: time.Now().Add(-2 * time.Minute)},
		{Symbol: "BTCUSDT", Provider: "binance", Reason: "timeout", At: time.Now().Add(-time.Minute)},
	}
	a.snap.ProxyState = "custom: 127.0.0.1:7890"
	a.snap.Cached = true
	a.snap.Errors = 2
	tt.Frame()

	if err := tt.Click("2 errors"); err != nil {
		t.Fatalf("click errors affordance: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if !a.diagnosticsOpen {
		t.Fatal("errors affordance did not open diagnostics")
	}
	for _, want := range []string{
		"Diagnostics", "AAPL", "yahoo", "HTTP 403",
		"BTCUSDT", "binance", "timeout",
		"custom: 127.0.0.1:7890", "Stale", "disk cache",
	} {
		if !tt.HasText(want) {
			t.Errorf("diagnostics panel missing %q; texts: %v", want, tt.Texts())
		}
	}

	if err := tt.Click("Close diagnostics"); err != nil {
		t.Fatalf("close diagnostics: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if a.diagnosticsOpen || tt.HasText("Diagnostics") {
		t.Fatalf("close button did not dismiss diagnostics: %v", tt.Texts())
	}

	if err := tt.Click("2 errors"); err != nil {
		t.Fatalf("reopen diagnostics: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	tt.Key(0, mui.KeyEscape)
	settle(tt)
	if a.diagnosticsOpen || tt.HasText("Diagnostics") {
		t.Fatalf("Escape did not dismiss diagnostics: %v", tt.Texts())
	}
}

func TestDiagnosticsHealthyStateAndRowCap(t *testing.T) {
	a, _, tt := newHeadless(t)
	a.snap.ProxyState = "direct"
	a.snap.Diagnostics = nil
	a.snap.Errors = 0
	tt.Frame()
	if tt.HasText("0 errors") {
		t.Fatalf("healthy header should hide 0 errors pill: %v", tt.Texts())
	}
	if err := tt.Click("Status"); err != nil {
		t.Fatalf("click healthy status pill: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if !tt.HasText("All providers healthy") || !tt.HasText("direct") {
		t.Fatalf("healthy diagnostics state missing: %v", tt.Texts())
	}

	if err := tt.Click("Close diagnostics"); err != nil {
		t.Fatalf("close diagnostics: %v", err)
	}
	settle(tt)
	symbols := []string{"S0", "S1", "S2", "S3", "S4", "S5", "S6", "S7", "S8", "S9"}
	a.snap.Diagnostics = make([]market.Diagnostic, 0, len(symbols))
	for _, sym := range symbols {
		a.snap.Diagnostics = append(a.snap.Diagnostics, market.Diagnostic{
			Symbol: sym, Provider: "feed", Status: 500, Reason: "upstream", At: time.Now(),
		})
	}
	a.snap.Errors = 10
	tt.Frame()
	if err := tt.Click("10 errors"); err != nil {
		t.Fatalf("click capped errors affordance: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if !tt.HasText("+2 more") {
		t.Errorf("diagnostics list was not capped: %v", tt.Texts())
	}
	if tt.HasText("S8") || tt.HasText("S9") {
		t.Errorf("diagnostics cap leaked extra rows: %v", tt.Texts())
	}
}

func TestSettingsApplyProxyHeadlessly(t *testing.T) {
	a, store, tt := newHeadless(t)
	a.snap.ProxyState = "system"
	a.snap.Cached = true
	tt.Frame()

	// Settings live in the tray right-click menu, not an in-flyout overlay.
	if tt.HasText("⚙") {
		t.Fatalf("flyout should not render legacy ⚙ trigger: %v", tt.Texts())
	}

	if got := a.proxyActiveLabel(); !strings.Contains(got, "system") {
		t.Fatalf("proxy label missing system state: %q", got)
	}
	a.proxyIdx = 1
	a.proxyURLText = "http://127.0.0.1:7890"
	a.commitProxyURL()

	cfg := store.Config()
	if cfg.ProxyMode != config.ProxyCustom || cfg.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("proxy settings not persisted: %+v", cfg)
	}
	if !strings.Contains(a.settingsStatus, "Proxy") {
		t.Errorf("apply status missing: %q", a.settingsStatus)
	}
	if a.isReady() || a.panel != nil || a.tray != nil || a.engine != nil {
		t.Fatal("headless settings must not create native or engine state")
	}
}

func TestSettingsDirectModeAndInvalidURL(t *testing.T) {
	a, store, _ := newHeadless(t)
	a.proxyIdx = 2
	a.proxyModeChanged()
	if cfg := store.Config(); cfg.ProxyMode != config.ProxyDirect || cfg.ProxyURL != "" {
		t.Fatalf("Direct not persisted cleanly: %+v", cfg)
	}

	a.proxyIdx = 1
	a.proxyURLText = "ftp://not-a-proxy"
	a.commitProxyURL()
	if !strings.Contains(a.sw.proxyErr, "Invalid") {
		t.Fatalf("invalid URL error missing: %q", a.sw.proxyErr)
	}
	if cfg := store.Config(); cfg.ProxyMode != config.ProxyDirect {
		t.Fatalf("invalid URL must not persist a broken custom mode: %+v", cfg)
	}
	if a.isReady() {
		t.Fatal("headless settings must not touch the run loop")
	}
}

func TestSettingsApplyForwardsToEngineHeadlessly(t *testing.T) {
	store := testStore(t)
	engine, err := market.NewWithProxy(time.Minute, config.ProxyDirect, "")
	if err != nil {
		t.Fatal(err)
	}
	a := New(store, engine)
	a.snap = testSnapshot()
	a.recompute()
	a.proxyIdx = 1
	a.proxyURLText = "http://127.0.0.1:7890"
	a.commitProxyURL()

	if got := engine.ProxyState(); !strings.Contains(got, "custom:") {
		t.Fatalf("engine proxy state = %q", got)
	}
	if got := engine.Snapshot(); len(got.Quotes) != 0 {
		t.Fatalf("rendering/apply triggered a refresh: %d quotes", len(got.Quotes))
	}
	if a.isReady() || a.panel != nil || a.tray != nil {
		t.Fatal("headless proxy settings touched native state")
	}
}

func TestProxyModeMapping(t *testing.T) {
	cases := []struct {
		idx     int
		mode    string
		wantIdx int
	}{
		{0, config.ProxySystem, 0},
		{1, config.ProxyCustom, 1},
		{2, config.ProxyDirect, 2},
		{7, config.ProxySystem, 0},
	}
	for _, tc := range cases {
		if got := proxyMode(tc.idx); got != tc.mode {
			t.Errorf("proxyMode(%d) = %q, want %q", tc.idx, got, tc.mode)
		}
		if got := proxyIndex(tc.mode); got != tc.wantIdx {
			t.Errorf("proxyIndex(%q) = %d, want %d", tc.mode, got, tc.wantIdx)
		}
	}
	if got := proxyIndex("nonsense"); got != 0 {
		t.Errorf("unknown mode fell back to %d", got)
	}
}

func TestFooterIsSingleLine(t *testing.T) {
	_, _, tt := newHeadless(t)
	settle(tt)
	// Redundant footer controls and Settings overlay have been moved into the
	// tray right-click Settings ▸ submenu; the flyout ends cleanly under Converter.
	for _, removed := range []string{"Every", "Rotate", "Login", "⚙", "Quit", "stocksF · menu bar market tracker"} {
		if tt.HasText(removed) {
			t.Errorf("flyout still contains %q (moved to tray Settings menu)", removed)
		}
	}
	toAmt, ok := tt.Find("To amount")
	if !ok {
		t.Fatalf("converter bottom input missing: %v", tt.Texts())
	}
	if toAmt.Y+toAmt.H > 720 {
		t.Errorf("converter pushed off-screen: %+v", toAmt)
	}
}

func TestStaleBadgeAndEmptyState(t *testing.T) {
	a, _, tt := newHeadless(t)
	a.snap.Cached = true
	a.snap.Updated = time.Now().Add(-12 * time.Minute)
	tt.Frame()
	settle(tt)
	for _, want := range []string{"Cached · 12m"} {
		if !tt.HasText(want) {
			t.Errorf("cached snapshot missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("Stale · 12m ago (disk cache)") {
		t.Errorf("full-width stale banner should be folded into compact pill: %v", tt.Texts())
	}
	if tt.HasText("OFFLINE · SAMPLE") {
		t.Errorf("fabricated sample wording leaked into the view: %v", tt.Texts())
	}

	empty := New(testStore(t), nil)
	empty.snap = market.Snapshot{}
	emptyTT := mui.NewTester(empty.view, 420, 720)
	settle(emptyTT)
	for _, want := range []string{
		"Waiting…", "No quotes yet — check Proxy in Network Settings", "rate unavailable",
	} {
		if !emptyTT.HasText(want) {
			t.Errorf("empty state missing %q: %v", want, emptyTT.Texts())
		}
	}
	if emptyTT.HasText("Price history") {
		t.Errorf("empty state drew a fake chart: %v", emptyTT.Texts())
	}
}

func TestStaleBadgeTextAndDataProvenance(t *testing.T) {
	at := time.Now().Add(-12 * time.Minute)
	s := market.Snapshot{Updated: at, Cached: true}
	if got := staleBadgeText(s); !strings.Contains(got, "Stale") ||
		!strings.Contains(got, "disk cache") || !strings.Contains(got, "12m ago") {
		t.Errorf("cached stale badge = %q", got)
	}
	if got := dataProvenance(s); !strings.Contains(got, "Disk cache") {
		t.Errorf("cached provenance = %q", got)
	}
	s.Cached, s.Offline = false, true
	if got := staleBadgeText(s); !strings.Contains(got, "offline") {
		t.Errorf("offline stale badge = %q", got)
	}
	s.Offline = false
	if got := staleBadgeText(s); got != "" {
		t.Errorf("fresh snapshot should have no stale badge: %q", got)
	}
	if got := proxyStateLabel(""); got == "" || got == " " {
		t.Errorf("empty proxy state has no friendly label: %q", got)
	}
}

func TestWatchlistRestingRowsHideActions(t *testing.T) {
	_, store, tt := newHeadless(t)
	settle(tt)
	// The Tester supports tt.Move, so hover reveals every action. No
	// always-visible ⋯ trigger is needed (and resting rows stay clean).
	for _, gone := range []string{"Pin AAPL", "Move AAPL up", "Move AAPL down", "Alert AAPL", "Remove AAPL"} {
		if tt.HasText(gone) {
			t.Errorf("resting row leaked %q: %v", gone, tt.Texts())
		}
	}
	if !tt.HasText("Pinned AAPL") {
		t.Errorf("subtle pinned indicator missing: %v", tt.Texts())
	}
	hoverRow(t, tt, "AAPL")
	settle(tt)
	for _, want := range []string{"Pin AAPL", "Move AAPL up", "Move AAPL down", "Alert AAPL", "Remove AAPL"} {
		if !tt.HasText(want) {
			t.Errorf("hover did not reveal %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("Move AAPL down"); err != nil {
		t.Fatalf("reorder action not reachable on hover: %v; texts: %v", err, tt.Texts())
	}
	settle(tt)
	if got := store.Config().Watchlist; got[0] != "NVDA" || got[1] != "AAPL" {
		t.Fatalf("hover reorder did not work: %v", got)
	}
}

func TestDetailSummaryAvoidsDegenerateTimeRange(t *testing.T) {
	now := time.Date(2026, 12, 9, 17, 58, 0, 0, time.Local)
	q := market.Quote{Symbol: "AAPL", Currency: "USD", Price: 232.5}
	equalTimes := market.NewSeries([]market.Point{
		{Time: now, Value: 232.5}, {Time: now, Value: 232.6},
	})
	if chartableHistory(equalTimes) {
		t.Fatal("equal first/last timestamps must not draw a chart")
	}
	got := detailSummary(q, equalTimes)
	if strings.Contains(got, "→") || !strings.Contains(got, "17:58") {
		t.Fatalf("degenerate summary = %q", got)
	}
	single := market.NewSeries([]market.Point{{Time: now, Value: 232.5}})
	if chartableHistory(single) || strings.Contains(detailSummary(q, single), "→") {
		t.Fatal("single-sample summary must not show an arrow")
	}
	sameMinute := market.NewSeries([]market.Point{
		{Time: now, Value: 232.5}, {Time: now.Add(30 * time.Second), Value: 232.6},
	})
	if got = detailSummary(q, sameMinute); strings.Contains(got, "→") ||
		!strings.Contains(got, "17:58") {
		t.Fatalf("same-minute summary = %q", got)
	}

	a := New(testStore(t), nil)
	q.History = map[string]market.Series{market.Range1D: equalTimes}
	a.snap = withQuote(testSnapshot(), q)
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)
	if !tt.HasText("No history") || tt.HasText("Price history") {
		t.Errorf("degenerate history should show a note, not a curve: %v", tt.Texts())
	}
}

func TestExchangeLabelHidesSampleWording(t *testing.T) {
	if got := exchangeLabel(market.Quote{Exchange: "Offline sample"}); got != "Sample data" {
		t.Errorf("sample exchange = %q", got)
	}
	if got := exchangeLabel(market.Quote{Exchange: "Demo feed"}); got != "Sample data" {
		t.Errorf("demo exchange = %q", got)
	}
	if got := exchangeLabel(market.Quote{Exchange: "NASDAQ"}); got != "NASDAQ" {
		t.Errorf("real exchange = %q", got)
	}
	if got := exchangeLabel(market.Quote{}); got != "" {
		t.Errorf("empty exchange = %q", got)
	}
}

func TestDarkThemeHelpersAndView(t *testing.T) {
	light, dark := mui.LightTheme(), mui.DarkTheme()
	dsDark, dsLight := tokens(dark), tokens(light)
	if lum(dsDark.TextSecondary) <= lum(dsDark.TextMuted) {
		t.Fatal("dark secondary ink is not brighter than TextMuted")
	}
	if lum(dsLight.TextSecondary) >= lum(dsLight.TextMuted) {
		t.Fatal("light secondary ink is not darker than TextMuted")
	}
	scrim := flyoutSurface(dark)
	if scrim.A == 0 || scrim.A == 255 {
		t.Fatalf("dark Obsidian Glass canvas should be translucent: %+v", scrim)
	}
	if gridInk(dark) == dark.Border {
		t.Fatal("dark gridlines did not gain contrast")
	}
	if gridInk(light) == mui.Transparent {
		t.Fatal("light gridlines missing")
	}
	if flyoutSurface(light) == mui.Transparent {
		t.Fatal("light flyout surface missing")
	}

	store := testStore(t)
	a := New(store, nil)
	a.snap = withQuote(testSnapshot(), afterHoursQuote(time.Now()))
	a.snap.ProxyState = "custom: 127.0.0.1:7890"
	a.snap.Diagnostics = []market.Diagnostic{
		{Symbol: "AAPL", Provider: "yahoo", Status: 403, At: time.Now()},
	}
	a.snap.Errors = 1
	a.diagnosticsOpen = true
	tt := mui.NewTesterWith(a.view, 420, 720, mui.TesterOptions{Dark: true})
	settle(tt)
	for _, want := range []string{
		"Diagnostics", "HTTP 403", "Price history", "Converter",
	} {
		if !tt.HasText(want) {
			t.Errorf("dark view missing %q: %v", want, tt.Texts())
		}
	}
}

func lum(c mui.Color) float64 {
	return 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
}
