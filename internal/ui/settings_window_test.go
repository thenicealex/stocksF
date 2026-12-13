package ui

import (
	"strings"
	"testing"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// newSettingsTester drives the standalone Settings window view headlessly.
func newSettingsTester(t *testing.T) (*App, *config.Store, *mui.Tester) {
	t.Helper()
	t.Cleanup(func() { setRedUp(false) })
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()
	tt := mui.NewTester(a.settingsView, settingsWinW, settingsWinH)
	settle(tt)
	return a, store, tt
}

func mustClick(t *testing.T, tt *mui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v; texts: %v", label, err, tt.Texts())
	}
	settle(tt)
}

func TestSettingsWindowLayoutAndGeneralContent(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	if settingsWinW != 660 || settingsWinH != 470 {
		t.Fatalf("settings window must be 660x470, got %dx%d", settingsWinW, settingsWinH)
	}
	for _, want := range []string{
		"General", "Menu Bar", "Network", "Data",
		"Startup, global shortcut & polling cadence",
		"Launch at Login", "Global Hotkey", "Refresh Interval", "Smart Power",
		"30s", "60s", "5m", "Proxy: System", "0 alerts armed",
	} {
		if !tt.HasText(want) {
			t.Errorf("general view missing %q; texts: %v", want, tt.Texts())
		}
	}
	if g := hotkeyGlyphs(config.DefaultGlobalHotkey); !tt.HasText(g) {
		t.Errorf("default hotkey glyphs %q not shown: %v", g, tt.Texts())
	}
	if a.sw.section != secGeneral {
		t.Fatalf("settings should open on General, got %d", a.sw.section)
	}
}

func TestSettingsNavigationSectionsRender(t *testing.T) {
	_, _, tt := newSettingsTester(t)
	cases := []struct {
		nav  string
		want []string
	}{
		{"Menu Bar section", []string{"Live Menu Bar Preview", "Tray Format", "Rotate Pinned Tickers", "Color Convention", "Green Up", "Red Up"}},
		{"Network section", []string{"Proxy Mode", "System", "Custom", "Direct", "Custom Proxy URL", "Crypto WebSocket Streaming"}},
		{"Data section", []string{"Price Alerts", "No price alerts yet", "Disk Cache", "Configuration Backup"}},
		{"General section", []string{"Launch at Login", "Smart Power"}},
	}
	for _, tc := range cases {
		mustClick(t, tt, tc.nav)
		for _, want := range tc.want {
			if !tt.HasText(want) {
				t.Errorf("%s missing %q; texts: %v", tc.nav, want, tt.Texts())
			}
		}
	}
}

func TestSettingsInstantPersistence(t *testing.T) {
	_, store, tt := newSettingsTester(t)

	mustClick(t, tt, "Launch at Login switch")
	if !store.Config().LaunchAtLogin {
		t.Fatal("Launch at Login was not saved instantly")
	}
	mustClick(t, tt, "Smart Power switch")
	if store.Config().SmartPowerEnabled() {
		t.Fatal("Smart Power off was not saved instantly")
	}
	mustClick(t, tt, "5m")
	if store.Config().RefreshSeconds != 300 {
		t.Fatalf("refresh interval = %d, want 300", store.Config().RefreshSeconds)
	}
	mustClick(t, tt, "30s")
	if store.Config().RefreshSeconds != 30 {
		t.Fatalf("refresh interval = %d, want 30", store.Config().RefreshSeconds)
	}

	mustClick(t, tt, "Menu Bar section")
	mustClick(t, tt, "Compact")
	if store.Config().TrayFormat != config.TrayCompact {
		t.Fatalf("tray format = %q", store.Config().TrayFormat)
	}
	mustClick(t, tt, "Rotate Pinned Tickers switch")
	if !store.Config().RotateTray {
		t.Fatal("Rotate Pinned Tickers was not saved")
	}
	if !tt.HasText("Rotation Interval") {
		t.Fatalf("rotation interval selector must appear when rotation is on: %v", tt.Texts())
	}
	mustClick(t, tt, "30s")
	if store.Config().RotationSeconds != 30 {
		t.Fatalf("rotation seconds = %d, want 30", store.Config().RotationSeconds)
	}

	mustClick(t, tt, "Network section")
	mustClick(t, tt, "Crypto WebSocket Streaming switch")
	if store.Config().WSEnabledOrDefault() {
		t.Fatal("WebSocket streaming off was not saved")
	}
}

func TestColorConventionSwapsEverySurface(t *testing.T) {
	a, store, tt := newSettingsTester(t)
	light := tokens(nil)
	if light.Up != light.Positive || light.Down != light.Negative {
		t.Fatal("Green Up must map up to the emerald positive color")
	}
	greenUp := trendColor(nil, 1)
	greenIcon := string(trayStatusIconPNG(trayStatusUp, true))

	mustClick(t, tt, "Menu Bar section")
	mustClick(t, tt, "Red Up")
	if store.Config().ColorConvention != config.ColorRedUp || !isRedUp() {
		t.Fatalf("Red Up not applied: cfg=%q redUp=%v", store.Config().ColorConvention, isRedUp())
	}
	light, dark := tokens(nil), tokens(&mui.Theme{Dark: true})
	if light.Up != light.Negative || light.Down != light.Positive ||
		dark.Up != dark.Negative || dark.Down != dark.Positive {
		t.Fatal("Red Up must swap up/down tokens in light and dark")
	}
	if trendColor(nil, 1) == greenUp || trendColor(nil, 1) != light.Negative {
		t.Fatal("watchlist/chart trend color did not swap")
	}
	if string(trayStatusIconPNG(trayStatusUp, true)) == greenIcon {
		t.Fatal("tray status icon did not swap")
	}
	if a.trayCacheKey != "" {
		t.Fatalf("tray cache must be invalidated on a convention change: %q", a.trayCacheKey)
	}
	spec := trayTickerSpecFor("AAPL", market.Quote{Symbol: "AAPL", Price: 1, ChangePct: 1}, true, market.Snapshot{}, 0, config.TrayStandard, true)
	if !spec.RedUp || !strings.HasSuffix(spec.cacheKey(), "|true") {
		t.Fatalf("ticker spec ignores the convention: %+v", spec)
	}

	// Persisted across a restart.
	b := New(store, nil)
	if !isRedUp() || b.colorIdx != 1 {
		t.Fatal("Red Up must survive a restart")
	}
	mustClick(t, tt, "Green Up")
	if store.Config().ColorConvention != config.ColorGreenUp || isRedUp() {
		t.Fatal("Green Up not restored")
	}
}

func TestMenuBarPreviewFollowsFormat(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	q, _ := a.snap.Quote("AAPL")
	price := formatPrice(q.Price)
	mustClick(t, tt, "Menu Bar section")
	for _, want := range []string{"AAPL", price, "-2.17%"} {
		if !tt.HasText(want) {
			t.Errorf("standard preview missing %q: %v", want, tt.Texts())
		}
	}
	mustClick(t, tt, "Price Only")
	if tt.HasText("-2.17%") || tt.HasText("AAPL") || !tt.HasText(price) {
		t.Fatalf("price-only preview wrong: %v", tt.Texts())
	}
	mustClick(t, tt, "Compact")
	if tt.HasText("-2.17%") || !tt.HasText("AAPL") {
		t.Fatalf("compact preview wrong: %v", tt.Texts())
	}
}

func TestHotkeyAcceleratorAndGlyphs(t *testing.T) {
	cases := []struct {
		mods mui.Modifiers
		key  mui.Key
		want string
		ok   bool
	}{
		{mui.Super | mui.Shift, mui.KeyM, "Cmd+Shift+M", true},
		{mui.Super | mui.Alt, mui.KeySpace, "Cmd+Alt+Space", true},
		{mui.Ctrl | mui.Shift, mui.KeyF5, "Ctrl+Shift+F5", true},
		{mui.Super, mui.KeyComma, "Cmd+,", true},
		{mui.Shift, mui.KeyM, "", false},
		{0, mui.KeyM, "", false},
		{mui.Super, mui.KeyEscape, "", false},
	}
	for _, tc := range cases {
		got, ok := hotkeyAccelerator(tc.mods, tc.key)
		if got != tc.want || ok != tc.ok {
			t.Errorf("hotkeyAccelerator(%v, %v) = %q,%v want %q,%v", tc.mods, tc.key, got, ok, tc.want, tc.ok)
		}
	}
	if g := hotkeyGlyphs("Cmd+Shift+M"); g != "⌘⇧M" {
		t.Errorf("glyphs = %q", g)
	}
	if g := hotkeyGlyphs("CmdOrCtrl+Alt+Shift+K"); g != "⌘⌥⇧K" {
		t.Errorf("glyphs = %q", g)
	}
	if g := hotkeyGlyphs(""); g != "" {
		t.Errorf("empty glyphs = %q", g)
	}
}

func TestHotkeyRecorderRecordsCancelsAndClears(t *testing.T) {
	a, store, tt := newSettingsTester(t)

	mustClick(t, tt, "Record hotkey")
	if !a.sw.recording {
		t.Fatalf("recorder did not arm: texts=%v", tt.Texts())
	}
	tt.TypeKey(mui.Super|mui.Shift, mui.KeyK, "")
	settle(tt)
	if a.sw.recording {
		t.Fatal("recording should stop after a valid shortcut")
	}
	if got := store.Config().GlobalHotkey; got != "Cmd+Shift+K" {
		t.Fatalf("recorded hotkey = %q, want Cmd+Shift+K", got)
	}
	if !tt.HasText("⌘⇧K") {
		t.Fatalf("recorder should show ⌘⇧K: %v", tt.Texts())
	}

	// A bare key is rejected with inline feedback and keeps recording.
	mustClick(t, tt, "Record hotkey")
	a.handleRecordKey(mui.Shift, mui.KeyK)
	if !a.sw.recording || a.sw.hotkeyErr == "" {
		t.Fatalf("invalid shortcut must keep recording with an error: %+v", a.sw)
	}

	// Esc cancels the recording without hiding the window or touching config.
	hides := a.sw.hides
	tt.Key(0, mui.KeyEscape)
	settle(tt)
	if a.sw.recording || a.sw.hides != hides {
		t.Fatalf("Esc must cancel recording only: recording=%v hides=%d->%d", a.sw.recording, hides, a.sw.hides)
	}
	if store.Config().GlobalHotkey != "Cmd+Shift+K" {
		t.Fatal("cancelled recording must not change the saved hotkey")
	}

	mustClick(t, tt, "Clear hotkey")
	if store.Config().GlobalHotkey != "" || !tt.HasText("Not Set") {
		t.Fatalf("hotkey not cleared: %q %v", store.Config().GlobalHotkey, tt.Texts())
	}
}

func TestSettingsEscapeAndShortcutsHideWindow(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	tt.Key(0, mui.KeyEscape)
	settle(tt)
	if a.sw.hides != 1 {
		t.Fatalf("Esc should hide the settings window, hides=%d", a.sw.hides)
	}
	tt.Key(mui.Cmd, mui.KeyW)
	settle(tt)
	if a.sw.hides != 2 {
		t.Fatalf("⌘W should hide the settings window, hides=%d", a.sw.hides)
	}
	tt.Key(mui.Cmd, mui.KeyComma)
	settle(tt)
	if a.sw.opens != 1 {
		t.Fatalf("⌘, inside Settings should refocus it, opens=%d", a.sw.opens)
	}
}

func TestFlyoutCommandCommaOpensSettings(t *testing.T) {
	a, _, tt := newHeadless(t)
	tt.Key(mui.Cmd, mui.KeyComma)
	settle(tt)
	if a.sw.opens != 1 {
		t.Fatalf("⌘, in the flyout must open Settings, opens=%d", a.sw.opens)
	}
}
