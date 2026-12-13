package ui

import (
	"testing"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
)

func TestResolveDarkModeAndNativeThemeSource(t *testing.T) {
	cases := []struct {
		mode    string
		sysDark bool
		want    bool
	}{
		{config.ThemeAuto, false, false},
		{config.ThemeAuto, true, true},
		{config.ThemeLight, false, false},
		{config.ThemeLight, true, false},
		{config.ThemeDark, false, true},
		{config.ThemeDark, true, true},
		{"invalid", true, true},
		{"", false, false},
	}
	for _, tc := range cases {
		if got := resolveDarkMode(tc.mode, tc.sysDark); got != tc.want {
			t.Errorf("resolveDarkMode(%q, %v) = %v, want %v", tc.mode, tc.sysDark, got, tc.want)
		}
	}

	if themeSourceFor(config.ThemeAuto) != mygo.ThemeSystem {
		t.Fatal("auto must map to mygo.ThemeSystem")
	}
	if themeSourceFor(config.ThemeLight) != mygo.ThemeLight {
		t.Fatal("light must map to mygo.ThemeLight")
	}
	if themeSourceFor(config.ThemeDark) != mygo.ThemeDark {
		t.Fatal("dark must map to mygo.ThemeDark")
	}
}

func TestMiniSlidingCapsuleSwitchesPersistsAndSyncsSettingsWindow(t *testing.T) {
	a, store, tt := newHeadless(t)

	// Default mode is Auto; all three capsule slots and Refresh are reachable.
	if a.themeMode != config.ThemeAuto || store.Config().ThemeMode != config.ThemeAuto {
		t.Fatalf("initial themeMode = %q / %q, want auto", a.themeMode, store.Config().ThemeMode)
	}
	for _, label := range []string{"Theme Auto", "Theme Light", "Theme Dark", "Refresh", "Status"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("header missing %q; texts: %v", label, tt.Texts())
		}
	}

	// Click Dark slot -> persists immediately and overrides a light host tester.
	if err := tt.Click("Theme Dark"); err != nil {
		t.Fatalf("click Theme Dark: %v", err)
	}
	settle(tt)
	if a.themeMode != config.ThemeDark || store.Config().ThemeMode != config.ThemeDark {
		t.Fatalf("Theme Dark not persisted: app=%q cfg=%q", a.themeMode, store.Config().ThemeMode)
	}

	// Verify Settings window resolves Dark even on a Light host tester.
	var settingsIsDark bool
	settingsTT := mui.NewTesterWith(func(c *mui.Context) {
		a.settingsView(c)
		settingsIsDark = c.Theme().Dark
	}, settingsWinW, settingsWinH, mui.TesterOptions{Dark: false})
	settle(settingsTT)
	if !settingsIsDark {
		t.Fatal("Settings window did not adopt forced Dark theme")
	}

	// Click Light slot -> persists and overrides a dark host tester.
	if err := tt.Click("Theme Light"); err != nil {
		t.Fatalf("click Theme Light: %v", err)
	}
	settle(tt)
	if a.themeMode != config.ThemeLight || store.Config().ThemeMode != config.ThemeLight {
		t.Fatalf("Theme Light not persisted: app=%q cfg=%q", a.themeMode, store.Config().ThemeMode)
	}
	var darkHostResolvedDark bool
	darkHostTT := mui.NewTesterWith(func(c *mui.Context) {
		a.view(c)
		darkHostResolvedDark = c.Theme().Dark
	}, 420, 720, mui.TesterOptions{Dark: true})
	settle(darkHostTT)
	if darkHostResolvedDark {
		t.Fatal("forced Light theme did not override dark host")
	}

	// Click Auto slot -> follows host system appearance again.
	if err := tt.Click("Theme Auto"); err != nil {
		t.Fatalf("click Theme Auto: %v", err)
	}
	settle(tt)
	if a.themeMode != config.ThemeAuto || store.Config().ThemeMode != config.ThemeAuto {
		t.Fatalf("Theme Auto not persisted: app=%q cfg=%q", a.themeMode, store.Config().ThemeMode)
	}
	settle(darkHostTT)
	if !darkHostResolvedDark {
		t.Fatal("Auto theme did not resume following dark host")
	}
}
