package ui

import (
	"bytes"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func TestV04FormatUnitRateFXAndCrypto(t *testing.T) {
	cases := []struct {
		v    float64
		pair string
		want string
	}{
		{6.6722, "USD/CNY", "6.6722"},
		{7.18, "USD/CNY", "7.1800"},
		{0.149876, "CNY/USD", "0.1499"},
		{0.00656168, "JPY/USD", "0.006562"},
		{152.4321, "USD/JPY", "152.4321"},
		{0.000010326, "USD/BTC", "0.00001033"},
	}
	for _, tc := range cases {
		if got := formatUnitRate(tc.v, tc.pair); got != tc.want {
			t.Errorf("formatUnitRate(%v, %q) = %q, want %q", tc.v, tc.pair, got, tc.want)
		}
	}

	// Render in Converter and verify 4dp FX unit rate reconciles with 2dp output.
	a, _, tt := newHeadless(t)
	fx := a.snap.BySymbol["USDCNY=X"]
	fx.Price = 6.6722
	a.snap = withQuote(a.snap, fx)
	a.fromText = "100"
	a.lastEdited = "from"
	a.recompute()
	settle(tt)

	if a.toText != "667.22" {
		t.Fatalf("100 USD -> CNY = %q, want 667.22", a.toText)
	}
	if !tt.HasText("1 USD = 6.6722 CNY") {
		t.Fatalf("converter unit rate missing 4dp FX precision: %v", tt.Texts())
	}
}

func TestV04LabelDeduplication(t *testing.T) {
	if got := symbolSubtitle("ANT", "ANT"); got != "" {
		t.Fatalf("duplicate name should be empty, got %q", got)
	}
	if got := symbolSubtitle("ANT", ""); got != "" {
		t.Fatalf("unknown symbol fallback should be empty, got %q", got)
	}
	if got := symbolSubtitle("AAPL", "Apple Inc."); got != "Apple Inc." {
		t.Fatalf("distinct name lost: %q", got)
	}
	if got := detailHeading(market.Quote{Symbol: "ANT", Name: "ANT"}); got != "Detail: ANT" {
		t.Fatalf("detailHeading(ANT) = %q, want Detail: ANT", got)
	}
	if got := detailHeading(market.Quote{Symbol: "AAPL", Name: "Apple Inc."}); got != "Detail: AAPL · Apple Inc." {
		t.Fatalf("detailHeading(AAPL) = %q", got)
	}

	store := testStore(t)
	_ = store.Update(func(c *config.Config) {
		c.Watchlist = []string{"ANT", "AAPL"}
		c.Pinned = "ANT"
	})
	a := New(store, nil)
	now := time.Now()
	ant := market.DemoQuote("ANT", now)
	ant.Name, ant.Stale, ant.Err = "ANT", false, ""
	aapl := market.DemoQuote("AAPL", now)
	aapl.Stale, aapl.Err = false, ""
	a.snap = market.Snapshot{
		Quotes:   []market.Quote{ant, aapl},
		BySymbol: map[string]market.Quote{"ANT": ant, "AAPL": aapl},
		Updated:  now,
	}
	a.selected = "ANT"
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)

	if !tt.HasText("Detail: ANT") {
		t.Fatalf("missing deduplicated detail header: %v", tt.Texts())
	}
	if tt.HasText("Detail: ANT · ANT") {
		t.Fatalf("redundant detail header leaked: %v", tt.Texts())
	}
	// Exact "ANT" appears once in watchlist row (no duplicate subtitle) and
	// once as the clean Detail card symbol heading.
	antCount := 0
	for _, txt := range tt.Texts() {
		if txt == "ANT" {
			antCount++
		}
	}
	if antCount != 2 {
		t.Fatalf("expected 2 'ANT' labels (1 watchlist + 1 detail heading), got %d: %v", antCount, tt.Texts())
	}
}

func TestV04ExpandedChartTimeframesFitInHeader(t *testing.T) {
	a, _, tt := newHeadless(t)
	settle(tt)

	for _, tab := range []string{"1D", "1W", "1M", "3M", "1Y", "YTD"} {
		r, ok := tt.Find(tab)
		if !ok {
			t.Fatalf("missing chart range tab %q; texts: %v", tab, tt.Texts())
		}
		if r.X+r.W > 420 {
			t.Errorf("tab %q clipped past right edge: %+v", tab, r)
		}
	}
	for idx, tab := range []string{"3M", "1Y", "YTD"} {
		if err := tt.Click(tab); err != nil {
			t.Fatalf("click %s: %v", tab, err)
		}
		settle(tt)
		wantIdx := idx + 3
		if a.rangeIdx != wantIdx {
			t.Fatalf("clicking %s set rangeIdx=%d, want %d", tab, a.rangeIdx, wantIdx)
		}
		if !tt.HasText("Price history") {
			t.Fatalf("chart disappeared on %s", tab)
		}
	}
}

func TestV04WatchlistRestingIndicatorsAndNonShiftingHoverOverlay(t *testing.T) {
	a, store, tt := newHeadless(t)
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: 300})
	}); err != nil {
		t.Fatal(err)
	}
	settle(tt)

	if !tt.HasText("Pinned AAPL") || !tt.HasText("Active alert AAPL") {
		t.Fatalf("resting status indicators missing: %v", tt.Texts())
	}

	// Capture resting coordinates of AAPL symbol and price before hover.
	symBefore, okS := tt.Find("AAPL")
	priceText := formatPrice(a.snap.BySymbol["AAPL"].Price)
	priceBefore, okP := tt.Find(priceText)
	if !okS || !okP {
		t.Fatalf("could not locate AAPL row elements: sym=%v price=%v", okS, okP)
	}

	hoverRow(t, tt, "AAPL")
	settle(tt)

	symAfter, _ := tt.Find("AAPL")
	priceAfter, _ := tt.Find(priceText)
	if symBefore.X != symAfter.X || priceBefore.X != priceAfter.X {
		t.Errorf("hover shifted row columns: sym X %v->%v, price X %v->%v",
			symBefore.X, symAfter.X, priceBefore.X, priceAfter.X)
	}
	for _, want := range []string{"Pin AAPL", "Move AAPL up", "Move AAPL down", "Alert AAPL", "Remove AAPL"} {
		if !tt.HasText(want) {
			t.Errorf("hover overlay missing %q: %v", want, tt.Texts())
		}
	}
}

func TestV04TrayFormatsAndSemanticIcons(t *testing.T) {
	q := market.Quote{Symbol: "ANT", Price: 116.20, ChangePct: -1.92, Category: market.CategoryStocks}
	if got := formatTrayTitleMode(q, 0, config.TrayCompact); got != "ANT 116.20" {
		t.Errorf("Compact = %q, want %q", got, "ANT 116.20")
	}
	if got := formatTrayTitleMode(q, 0, config.TrayPriceOnly); got != "116.20" {
		t.Errorf("Price Only = %q, want %q", got, "116.20")
	}
	if got := formatTrayTitleMode(q, 0, config.TrayStandard); !strings.Contains(got, "ANT") ||
		!strings.Contains(got, "116.20") || !strings.Contains(got, "-1.92%") {
		t.Errorf("Standard = %q", got)
	}

	// Semantic tray status selection.
	if st := trayStatusFor(q, false, market.Snapshot{}, 0); st != trayStatusNone {
		t.Fatalf("missing quote status = %v", st)
	}
	if st := trayStatusFor(q, true, market.Snapshot{}, 0); st != trayStatusDown {
		t.Fatalf("negative change status = %v, want down", st)
	}
	upQ := q
	upQ.ChangePct = 2.1
	if st := trayStatusFor(upQ, true, market.Snapshot{}, 0); st != trayStatusUp {
		t.Fatalf("positive change status = %v, want up", st)
	}
	staleQ := upQ
	staleQ.Stale = true
	if st := trayStatusFor(staleQ, true, market.Snapshot{}, 0); st != trayStatusStale {
		t.Fatalf("stale quote status = %v, want stale/amber", st)
	}
	cryptoQ := market.Quote{Symbol: "BTCUSDT", Price: 97000, ChangePct: 1.5, Category: market.CategoryCrypto}
	if st := trayStatusFor(cryptoQ, true, market.Snapshot{WSReconnecting: true}, 0); st != trayStatusStale {
		t.Fatalf("reconnecting crypto status = %v, want stale/amber", st)
	}

	// Rendered semantic PNGs and monochrome template PNG must be valid and distinct.
	upPNG := trayStatusIconPNG(trayStatusUp, true)
	downPNG := trayStatusIconPNG(trayStatusDown, true)
	amberPNG := trayStatusIconPNG(trayStatusStale, true)
	tmplPNG := trayTemplatePNG()
	for name, b := range map[string][]byte{
		"up": upPNG, "down": downPNG, "amber": amberPNG, "template": tmplPNG,
	} {
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s icon invalid PNG: %v", name, err)
		}
		if img.Bounds().Dx() != 32 || img.Bounds().Dy() != 32 {
			t.Fatalf("%s icon size = %v, want 32x32", name, img.Bounds())
		}
	}
	if bytes.Equal(upPNG, downPNG) || bytes.Equal(upPNG, amberPNG) || bytes.Equal(downPNG, amberPNG) {
		t.Fatal("semantic tray icons must be visually distinct")
	}

	// Tray Settings ▸ submenu switches Tray Format and persists it.
	a, store, _ := newHeadless(t)
	a.trayFormatIdx = 1
	a.settingsTrayFormatChanged()
	if store.Config().TrayFormat != config.TrayCompact || a.trayFormatIdx != 1 {
		t.Fatalf("Compact format not persisted: %+v", store.Config())
	}
	a.trayFormatIdx = 2
	a.settingsTrayFormatChanged()
	if store.Config().TrayFormat != config.TrayPriceOnly || a.trayFormatIdx != 2 {
		t.Fatalf("Price Only format not persisted: %+v", store.Config())
	}
}

func TestV04KeyboardNavigationShortcutsAndBrowserURL(t *testing.T) {
	a, _, tt := newHeadless(t)
	settle(tt)

	// Down arrow advances selection from AAPL -> NVDA and focuses the row.
	tt.Key(0, mui.KeyDown)
	settle(tt)
	if a.selected != "NVDA" {
		t.Fatalf("KeyDown selected = %q, want NVDA", a.selected)
	}

	// Cmd+C copies selected symbol's formatted price/change.
	tt.Key(mui.Cmd, mui.KeyC)
	settle(tt)
	if clip := tt.Clipboard(); !strings.HasPrefix(clip, "NVDA ") || !strings.Contains(clip, "%") {
		t.Fatalf("Cmd+C clipboard = %q", clip)
	}

	// Enter on focused NVDA row opens Yahoo Finance URL.
	tt.Key(0, mui.KeyEnter)
	settle(tt)
	if urls := tt.OpenedURLs(); len(urls) == 0 || urls[len(urls)-1] != "https://finance.yahoo.com/quote/NVDA" {
		t.Fatalf("Enter on NVDA opened URLs = %v", urls)
	}

	// Select BTCUSDT and press Enter -> opens TradingView URL.
	if err := tt.Click("BTCUSDT"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	tt.Key(0, mui.KeyEnter)
	settle(tt)
	if urls := tt.OpenedURLs(); len(urls) < 2 || urls[len(urls)-1] != "https://www.tradingview.com/symbols/BTCUSDT/" {
		t.Fatalf("Enter on BTCUSDT opened URLs = %v", urls)
	}

	// "/" focuses the symbol search input.
	tt.Key(0, mui.KeySlash)
	settle(tt)
	if !tt.Focused("Symbol") {
		t.Fatal("'/' did not focus the Symbol search input")
	}

	// Cmd+F also focuses Symbol search from anywhere.
	if err := tt.Click("AAPL"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	tt.Key(mui.Cmd, mui.KeyF)
	settle(tt)
	if !tt.Focused("Symbol") {
		t.Fatal("Cmd+F did not focus the Symbol search input")
	}

	// Cmd+R is safe headlessly, and Esc dismisses the flyout when no sub-panel is open.
	tt.Key(mui.Cmd, mui.KeyR)
	settle(tt)
	beforeDismiss := a.dismissCount
	tt.Key(0, mui.KeyEscape)
	settle(tt)
	if a.dismissCount != beforeDismiss+1 {
		t.Fatalf("Esc did not trigger flyout dismiss (count=%d)", a.dismissCount)
	}
}

func TestV04SettingsHotkeyAndJSONExportImport(t *testing.T) {
	a, store, _ := newHeadless(t)
	backupPath := filepath.Join(t.TempDir(), "stocksF-backup.json")
	a.exportPathFn = func() (string, error) { return backupPath, nil }
	a.importPathFn = func() (string, error) { return backupPath, nil }
	// Record a global hotkey through the Settings recorder path.
	a.applyRecordedHotkey("Cmd+Shift+K")
	if got := store.Config().GlobalHotkey; got != "Cmd+Shift+K" {
		t.Fatalf("GlobalHotkey = %q, want Cmd+Shift+K", got)
	}

	// Export current config to backupPath.
	a.exportConfigAction()
	if !strings.Contains(a.settingsStatus, "Exported") {
		t.Fatalf("export status = %q", a.settingsStatus)
	}

	// Disable hotkey and mutate watchlist, then re-import backup to restore both.
	a.clearHotkey()
	if store.Config().GlobalHotkey != "" {
		t.Fatalf("Disable hotkey did not clear GlobalHotkey: %q", store.Config().GlobalHotkey)
	}
	_ = store.Update(func(c *config.Config) { c.Watchlist = []string{"TSLA"} })

	a.importConfigAction()
	if got := store.Config().GlobalHotkey; got != "Cmd+Shift+K" {
		t.Fatalf("Import did not restore GlobalHotkey: %q", got)
	}
	if !containsSymbol(store.Config().Watchlist, "AAPL") {
		t.Fatalf("Import did not restore watchlist: %v", store.Config().Watchlist)
	}
}
