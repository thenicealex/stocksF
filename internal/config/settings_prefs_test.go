package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSettingsWindowPreferenceDefaults(t *testing.T) {
	c := Default()
	if c.ColorConvention != ColorGreenUp || c.RedUp() {
		t.Fatalf("default color convention = %q", c.ColorConvention)
	}
	if c.ThemeMode != ThemeAuto {
		t.Fatalf("default theme mode = %q, want %q", c.ThemeMode, ThemeAuto)
	}
	if !c.SmartPowerEnabled() || !c.WSEnabledOrDefault() {
		t.Fatal("smart power and WebSocket streaming default to on")
	}

	// An older config file without the new keys behaves like the defaults.
	var legacy Config
	if err := json.Unmarshal([]byte(`{"watchlist":["AAPL"],"refreshSeconds":60}`), &legacy); err != nil {
		t.Fatal(err)
	}
	legacy.Normalize()
	if legacy.ColorConvention != ColorGreenUp || legacy.ThemeMode != ThemeAuto || !legacy.SmartPowerEnabled() || !legacy.WSEnabledOrDefault() {
		t.Fatalf("legacy config lost defaults: %+v", legacy)
	}
}

func TestThemeModeNormalizesAndPersists(t *testing.T) {
	for in, want := range map[string]string{
		"":        ThemeAuto,
		"auto":    ThemeAuto,
		"LIGHT":   ThemeLight,
		" dark ":  ThemeDark,
		"sepia":   ThemeAuto,
		"unknown": ThemeAuto,
	} {
		c := Default()
		c.ThemeMode = in
		c.Normalize()
		if c.ThemeMode != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, c.ThemeMode, want)
		}
	}

	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{ThemeDark, ThemeLight, ThemeAuto} {
		if err := s.Update(func(c *Config) { c.ThemeMode = mode }); err != nil {
			t.Fatal(err)
		}
		again, err := OpenAt(s.Path())
		if err != nil {
			t.Fatal(err)
		}
		if got := again.Config().ThemeMode; got != mode {
			t.Fatalf("persisted ThemeMode = %q, want %q", got, mode)
		}
	}
}

func TestColorConventionNormalizesAndPersists(t *testing.T) {
	for in, want := range map[string]string{
		"red_up": ColorRedUp, "RED-UP": ColorRedUp, " redup ": ColorRedUp,
		"green_up": ColorGreenUp, "": ColorGreenUp, "purple": ColorGreenUp,
	} {
		c := Default()
		c.ColorConvention = in
		c.Normalize()
		if c.ColorConvention != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, c.ColorConvention, want)
		}
	}

	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) { c.ColorConvention = ColorRedUp }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.Path())
	if !strings.Contains(string(b), `"colorConvention": "red_up"`) && !strings.Contains(string(b), `"colorConvention":"red_up"`) {
		t.Fatalf("color convention not written to config.json: %s", b)
	}
	again, err := OpenAt(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !again.Config().RedUp() {
		t.Fatal("Red Up did not survive a reload")
	}
}

func TestSmartPowerAndWebSocketPreferencesPersistFalse(t *testing.T) {
	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {
		c.SetSmartPower(false)
		c.SetWSEnabled(false)
	}); err != nil {
		t.Fatal(err)
	}
	again, err := OpenAt(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	// A pointer field keeps an explicit false instead of falling back to true.
	if again.Config().SmartPowerEnabled() || again.Config().WSEnabledOrDefault() {
		t.Fatalf("explicit false lost on reload: %+v", again.Config())
	}
}

func TestSetAlertArmedTogglesOnlyExistingAlerts(t *testing.T) {
	c := Default()
	c.SetAlert(Alert{Symbol: "AAPL", Direction: AlertAbove, Target: 250})
	if !c.SetAlertArmed("aapl", false) {
		t.Fatal("disarming an armed alert must report a change")
	}
	if al, _ := c.Alert("AAPL"); al.Armed {
		t.Fatal("alert still armed")
	}
	if c.SetAlertArmed("AAPL", false) {
		t.Fatal("no-op toggle must report false")
	}
	if !c.SetAlertArmed("AAPL", true) {
		t.Fatal("re-arming must report a change")
	}
	if c.SetAlertArmed("NOPE", true) {
		t.Fatal("unknown symbol must not report a change")
	}
}

func TestAlertCRUDRoundTripsThroughStore(t *testing.T) {
	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Update(func(c *Config) {
		c.SetAlert(Alert{Symbol: "AAPL", Direction: AlertAbove, Target: 250})
		c.SetAlert(Alert{Symbol: "NVDA", Direction: AlertBelow, Target: 100})
	})
	_ = s.Update(func(c *Config) { c.SetAlertArmed("AAPL", false) })
	_ = s.Update(func(c *Config) { c.RemoveAlert("NVDA") })
	again, err := OpenAt(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	cfg := again.Config()
	if len(cfg.Alerts) != 1 || cfg.Alerts[0].Symbol != "AAPL" || cfg.Alerts[0].Armed {
		t.Fatalf("alert CRUD did not round-trip: %+v", cfg.Alerts)
	}
}

func TestRotationSecondsChoicesPersist(t *testing.T) {
	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secs := range []int{5, 10, 30} {
		if err := s.Update(func(c *Config) { c.RotationSeconds = secs }); err != nil {
			t.Fatal(err)
		}
		if got := s.Config().RotationSeconds; got != secs {
			t.Fatalf("rotation seconds = %d, want %d", got, secs)
		}
	}
}

func TestAtomicWritesSafeUnderConcurrentExport(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenAt(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	exportPath := filepath.Join(dir, "backup.json")
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		go func() {
			errs <- s.ExportFile(exportPath)
		}()
	}
	for i := 0; i < 12; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent ExportFile failed: %v", err)
		}
	}
	info, err := os.Stat(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("exported file permissions = %o, want 0600", mode)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".tmp") {
			t.Fatalf("leftover temp file found: %s", ent.Name())
		}
	}
}

func TestExportStripsProxyCredentialsAndValidatesImportBounds(t *testing.T) {
	c := Default()
	c.ProxyMode = ProxyCustom
	c.ProxyURL = "http://alice:supersecret@127.0.0.1:7890"
	b, err := c.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	exported := string(b)
	if strings.Contains(exported, "alice") || strings.Contains(exported, "supersecret") {
		t.Fatalf("ExportJSON leaked proxy credentials: %s", exported)
	}
	if !strings.Contains(exported, "http://127.0.0.1:7890") {
		t.Fatalf("ExportJSON should keep credential-free proxy host: %s", exported)
	}

	if got := RedactProxyURL("http://alice:supersecret@127.0.0.1:7890"); strings.Contains(got, "supersecret") {
		t.Fatalf("RedactProxyURL leaked password: %q", got)
	}

	// Partial import containing only v0.5 keys must succeed.
	next, err := ParseImportJSON(Default(), []byte(`{"themeMode":"dark","colorConvention":"red_up","smartPower":false,"wsEnabled":false}`))
	if err != nil {
		t.Fatalf("v0.5 partial import rejected: %v", err)
	}
	if next.ThemeMode != ThemeDark || !next.RedUp() || next.SmartPowerEnabled() || next.WSEnabledOrDefault() {
		t.Fatalf("v0.5 partial import fields wrong: %+v", next)
	}

	// Watchlist cap and symbol character/length validation.
	huge := Default()
	huge.Watchlist = make([]string, 0, MaxWatchlistSymbols+50)
	huge.Watchlist = append(huge.Watchlist, "BAD&QUERY=1", "TOO_LONG_SYMBOL_EXCEEDING_LIMIT_123456", "LINE\nBREAK")
	for i := 0; i < MaxWatchlistSymbols+25; i++ {
		huge.Watchlist = append(huge.Watchlist, "SYM"+string(rune('A'+(i/26)%26))+string(rune('A'+i%26))+string(rune('0'+i%10)))
	}
	huge.Normalize()
	if len(huge.Watchlist) > MaxWatchlistSymbols {
		t.Fatalf("watchlist exceeded cap: %d > %d", len(huge.Watchlist), MaxWatchlistSymbols)
	}
	for _, s := range huge.Watchlist {
		if !ValidSymbol(s) {
			t.Fatalf("invalid symbol survived Normalize: %q", s)
		}
	}
}

func TestStoreWriteSeqPreventsStaleDiskOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	older := Default()
	older.Pinned = "AAPL"
	newer := Default()
	newer.Pinned = "NVDA"

	if err := s.writeSnapshot(20, newer); err != nil {
		t.Fatalf("write newer seq: %v", err)
	}
	// Out-of-order stale write with lower seq must be ignored.
	if err := s.writeSnapshot(10, older); err != nil {
		t.Fatalf("write stale seq: %v", err)
	}
	reloaded, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Config().Pinned; got != "NVDA" {
		t.Fatalf("stale writeSnapshot overwrote newer disk state: Pinned=%q, want NVDA", got)
	}

	// Concurrent Update + UpdateAsync followed by Flush on a fresh store must
	// leave disk matching the final in-memory state.
	concPath := filepath.Join(t.TempDir(), "concurrent.json")
	cs, err := OpenAt(concPath)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_ = cs.Update(func(c *Config) {
				if i%2 == 0 {
					c.ThemeMode = ThemeDark
				} else {
					c.ThemeMode = ThemeLight
				}
			})
		}(i)
		go func(i int) {
			defer wg.Done()
			cs.UpdateAsync(func(c *Config) {
				if i%2 == 0 {
					c.TrayFormat = TrayCompact
				} else {
					c.TrayFormat = TrayStandard
				}
			})
		}(i)
	}
	wg.Wait()
	if err := cs.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	want := cs.Config()
	again, err := OpenAt(concPath)
	if err != nil {
		t.Fatal(err)
	}
	if again.Config().ThemeMode != want.ThemeMode || again.Config().TrayFormat != want.TrayFormat {
		t.Fatalf("disk diverged from in-memory config: disk=(%q,%q) mem=(%q,%q)",
			again.Config().ThemeMode, again.Config().TrayFormat, want.ThemeMode, want.TrayFormat)
	}
}

func TestNormalizeAlertsDeduplicatesPerSymbol(t *testing.T) {
	c := Default()
	c.Alerts = []Alert{
		{Symbol: "aapl", Direction: AlertAbove, Target: 300, Armed: true},
		{Symbol: "AAPL", Direction: AlertBelow, Target: 150, Armed: true},
		{Symbol: "NVDA", Direction: AlertAbove, Target: 200, Armed: true},
	}
	c.Normalize()
	if len(c.Alerts) != 2 {
		t.Fatalf("expected 1 alert per symbol (2 total), got %d: %+v", len(c.Alerts), c.Alerts)
	}
	if c.Alerts[0].Symbol != "AAPL" || c.Alerts[0].Direction != AlertAbove || c.Alerts[1].Symbol != "NVDA" {
		t.Fatalf("unexpected deduplicated alerts: %+v", c.Alerts)
	}
}

func TestSetAlertRejectsInvalidSymbol(t *testing.T) {
	c := Default()
	c.SetAlert(Alert{Symbol: "BAD&QUERY=1", Direction: AlertAbove, Target: 100})
	c.SetAlert(Alert{Symbol: "TOO_LONG_SYMBOL_EXCEEDING_LIMIT_123456", Direction: AlertAbove, Target: 100})
	c.SetAlert(Alert{Symbol: "LINE\nBREAK", Direction: AlertAbove, Target: 100})
	if len(c.Alerts) != 0 {
		t.Fatalf("SetAlert accepted invalid symbols: %+v", c.Alerts)
	}
	c.SetAlert(Alert{Symbol: "BTCUSDT.P", Direction: AlertAbove, Target: 100000})
	if len(c.Alerts) != 1 || c.Alerts[0].Symbol != "BTCUSDT.P" {
		t.Fatalf("SetAlert rejected valid symbol: %+v", c.Alerts)
	}
}
