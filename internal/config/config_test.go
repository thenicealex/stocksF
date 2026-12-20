package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestOpenSeedsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	s, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Config()
	want := Default()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("seeded config = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config file not written: %v", err)
	}
	b, _ := os.ReadFile(path)
	var round Config
	if err := json.Unmarshal(b, &round); err != nil {
		t.Fatalf("written file is not valid JSON: %v", err)
	}
	if !reflect.DeepEqual(round, want) {
		t.Fatalf("file = %+v, want %+v", round, want)
	}
}

func TestUpdatePersistsAndNormalizes(t *testing.T) {
	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {
		c.Add(" msft ")
		c.Add("MSFT")
		c.Pinned = "MSFT"
		c.RefreshSeconds = 999999
		c.FromCurrency = "xxx"
	}); err != nil {
		t.Fatal(err)
	}
	got := s.Config()
	if len(got.Watchlist) != 7 || got.Watchlist[len(got.Watchlist)-1] != "MSFT" {
		t.Fatalf("watchlist not deduped/normalized: %v", got.Watchlist)
	}
	if got.Pinned != "MSFT" || got.RefreshSeconds != 60 || got.FromCurrency != "USD" {
		t.Fatalf("normalize failed: %+v", got)
	}

	again, err := OpenAt(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Config(), got) {
		t.Fatalf("reload = %+v, want %+v", again.Config(), got)
	}
}

func TestToggleAndLastSymbol(t *testing.T) {
	c := Default()
	if !c.Toggle("TSLA") || !contains(c.Watchlist, "TSLA") {
		t.Fatal("expected TSLA to be added")
	}
	if c.Toggle("TSLA") || contains(c.Watchlist, "TSLA") {
		t.Fatal("expected TSLA to be removed")
	}
	for len(c.Watchlist) > 1 {
		if !c.Remove(c.Watchlist[0]) {
			t.Fatal("expected removal to succeed")
		}
	}
	if c.Remove(c.Watchlist[0]) || len(c.Watchlist) != 1 {
		t.Fatal("last symbol must stay")
	}
	c.Pinned = c.Watchlist[0]
	if c.Remove(c.Watchlist[0]) {
		t.Fatal("last symbol must stay even when pinned")
	}
}

func TestOpenRecoversCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Config(), Default()) {
		t.Fatal("corrupt config should fall back to defaults")
	}
	if _, err := os.Stat(path + ".broken"); err != nil {
		t.Fatalf("corrupt file should be preserved: %v", err)
	}
}

func TestNormalizeRepairsPinnedAndCurrencies(t *testing.T) {
	c := Config{
		Watchlist:      []string{" aapl ", "aapl", "", "^gspc"},
		Pinned:         "NOPE",
		FromCurrency:   "eur",
		ToCurrency:     "???",
		RefreshSeconds: 1,
	}
	c.Normalize()
	if !reflect.DeepEqual(c.Watchlist, []string{"AAPL", "^GSPC"}) {
		t.Fatalf("watchlist = %v", c.Watchlist)
	}
	if c.Pinned != "AAPL" || c.FromCurrency != "EUR" || c.ToCurrency != "CNY" || c.RefreshSeconds != 60 {
		t.Fatalf("normalize = %+v", c)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestAlertRulesPersistAndDisarm(t *testing.T) {
	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {
		c.SetAlert(Alert{Symbol: " aapl ", Direction: "Above", Target: 400})
		c.SetAlert(Alert{Symbol: "AAPL", Direction: "below", Target: 999})
		c.SetAlert(Alert{Symbol: "NVDA", Direction: "sideways", Target: 10}) // invalid
		c.SetAlert(Alert{Symbol: "NVDA", Direction: "above", Target: -1})    // invalid
	}); err != nil {
		t.Fatal(err)
	}
	got := s.Config()
	if len(got.Alerts) != 1 || got.Alerts[0].Symbol != "AAPL" ||
		got.Alerts[0].Direction != AlertBelow || got.Alerts[0].Target != 999 || !got.Alerts[0].Armed {
		t.Fatalf("alerts = %+v", got.Alerts)
	}
	if a, ok := got.Alert("AAPL"); !ok || !a.Armed {
		t.Fatal("Alert lookup failed")
	}
	if err := s.Update(func(c *Config) {
		if !c.DisarmAlert("AAPL") {
			t.Fatal("DisarmAlert should report a change")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Config().Alert("AAPL"); a.Armed {
		t.Fatal("one-shot alert should be disarmed after triggering")
	}
	again, err := OpenAt(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := again.Config().Alert("AAPL"); !ok || a.Armed {
		t.Fatalf("disarmed state not persisted: %+v %v", a, ok)
	}
	if err := again.Update(func(c *Config) { c.RemoveAlert("AAPL") }); err != nil {
		t.Fatal(err)
	}
	if len(again.Config().Alerts) != 0 {
		t.Fatal("RemoveAlert failed")
	}
}

func TestAlertRemovedWithSymbol(t *testing.T) {
	c := Default()
	c.SetAlert(Alert{Symbol: "AAPL", Direction: AlertAbove, Target: 300})
	if len(c.Alerts) != 1 {
		t.Fatal("alert not set")
	}
	c.Remove("AAPL")
	if len(c.Alerts) != 0 {
		t.Fatalf("orphan alert left behind: %+v", c.Alerts)
	}
}

func TestMoveSymbolOrdering(t *testing.T) {
	c := Default()
	first := c.Watchlist[0]
	if c.MoveSymbol(first, -1) {
		t.Fatal("cannot move the first symbol up")
	}
	if !c.MoveSymbol(first, 1) {
		t.Fatal("move down failed")
	}
	if c.Watchlist[1] != first || c.Watchlist[0] != "NVDA" {
		t.Fatalf("order = %v", c.Watchlist)
	}
	if !c.MoveSymbol(first, -1) || c.Watchlist[0] != first {
		t.Fatalf("move up failed: %v", c.Watchlist)
	}
	last := c.Watchlist[len(c.Watchlist)-1]
	if c.MoveSymbol(last, 1) || c.MoveSymbol("NOPE", -1) {
		t.Fatal("out-of-range or unknown moves must be rejected")
	}
}

func TestV02DefaultsNormalize(t *testing.T) {
	c := Default()
	if c.RotateTray || c.LaunchAtLogin || c.RotationSeconds != 5 {
		t.Fatalf("unexpected v0.2 defaults: %+v", c)
	}
	c.RotationSeconds = 9999
	c.Alerts = []Alert{{Symbol: " aapl ", Direction: "ABOVE", Target: 200}, {Symbol: "", Direction: "above", Target: 10}}
	c.Normalize()
	if c.RotationSeconds != 5 || len(c.Alerts) != 1 || c.Alerts[0].Symbol != "AAPL" {
		t.Fatalf("normalize = %+v", c)
	}
}

func TestV04TrayFormatHotkeyAndImportExport(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"⌘⇧M", "Cmd+Shift+M", true},
		{"CmdOrCtrl+Shift+m", "CmdOrCtrl+Shift+M", true},
		{"⌃⌥Space", "Ctrl+Alt+Space", true},
		{"", "", true},
		{"off", "", true},
		{"M", "", false},
		{"BadMod+M", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeHotkey(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizeHotkey(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	dir := t.TempDir()
	src, err := OpenAt(filepath.Join(dir, "src.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := src.Update(func(c *Config) {
		c.Watchlist = []string{"BTCUSDT", "ETHUSDT", "AAPL"}
		c.Pinned = "BTCUSDT"
		c.SetAlert(Alert{Symbol: "BTCUSDT", Direction: AlertAbove, Target: 105000})
		c.ProxyMode = ProxyCustom
		c.ProxyURL = "http://127.0.0.1:7890"
		c.TrayFormat = TrayCompact
		c.GlobalHotkey = "⌘⇧K"
	}); err != nil {
		t.Fatal(err)
	}

	backupPath := filepath.Join(dir, "backup.json")
	if err := src.ExportFile(backupPath); err != nil {
		t.Fatalf("ExportFile: %v", err)
	}

	dst, err := OpenAt(filepath.Join(dir, "dst.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dst.ImportFile(backupPath); err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	if !reflect.DeepEqual(dst.Config(), src.Config()) {
		t.Fatalf("imported config = %+v, want %+v", dst.Config(), src.Config())
	}
	if dst.Config().GlobalHotkey != "Cmd+Shift+K" || dst.Config().TrayFormat != TrayCompact {
		t.Fatalf("v0.4 fields not preserved: %+v", dst.Config())
	}

	// Partial JSON backups overlay cleanly onto existing settings.
	if err := dst.ImportJSON([]byte(`{"watchlist":["nvda","solusdt"],"trayFormat":"price","globalHotkey":""}`)); err != nil {
		t.Fatalf("partial ImportJSON: %v", err)
	}
	after := dst.Config()
	if !reflect.DeepEqual(after.Watchlist, []string{"NVDA", "SOLUSDT"}) ||
		after.Pinned != "NVDA" || after.TrayFormat != TrayPriceOnly || after.GlobalHotkey != "" {
		t.Fatalf("partial overlay failed: %+v", after)
	}
	// Proxy settings from before the partial import remain intact.
	if after.ProxyMode != ProxyCustom || after.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("partial import wiped unrelated proxy settings: %+v", after)
	}

	// Invalid or unrelated payloads must fail without mutating the store.
	beforeFail := dst.Config()
	for _, bad := range []string{
		`{not json`,
		`{"unrelated": 123}`,
		`{"proxyMode": "custom", "proxyUrl": "ftp://bad"}`,
	} {
		if err := dst.ImportJSON([]byte(bad)); err == nil {
			t.Fatalf("expected ImportJSON(%s) to fail", bad)
		}
	}
	if !reflect.DeepEqual(dst.Config(), beforeFail) {
		t.Fatalf("failed import mutated store: %+v", dst.Config())
	}
}

func TestCloneDeepCopiesBoolPointersAndFailedImportDoesNotMutateStore(t *testing.T) {
	orig := Default()
	orig.SetSmartPower(true)
	orig.SetWSEnabled(true)

	cp := clone(orig)
	if cp.SmartPower == orig.SmartPower || cp.WSEnabled == orig.WSEnabled {
		t.Fatal("clone must deep-copy SmartPower and WSEnabled pointers")
	}
	*cp.SmartPower = false
	*cp.WSEnabled = false
	if !orig.SmartPowerEnabled() || !orig.WSEnabledOrDefault() {
		t.Fatal("mutating cloned *bool fields mutated original Config")
	}

	s, err := OpenAt(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Config().SmartPowerEnabled() || !s.Config().WSEnabledOrDefault() {
		t.Fatal("expected defaults SmartPower=true, WSEnabled=true")
	}

	// Regression for H6: payload flips smartPower/wsEnabled to false before
	// failing validation on invalid custom proxyUrl. Store must remain untouched.
	badPayload := []byte(`{"smartPower":false,"wsEnabled":false,"proxyMode":"custom","proxyUrl":"ftp://bad"}`)
	if err := s.ImportJSON(badPayload); err == nil {
		t.Fatal("expected ImportJSON with invalid custom proxyUrl to fail")
	}
	got := s.Config()
	if !got.SmartPowerEnabled() || !got.WSEnabledOrDefault() {
		t.Fatalf("failed ImportJSON mutated *bool fields in store: smartPower=%v wsEnabled=%v",
			got.SmartPowerEnabled(), got.WSEnabledOrDefault())
	}

	// Concurrent readers + writers exercising cloned *bool pointers under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_ = s.Update(func(c *Config) {
				c.SetSmartPower(i%2 == 0)
				c.SetWSEnabled(i%2 == 1)
			})
		}(i)
		go func() {
			defer wg.Done()
			cfg := s.Config()
			_ = cfg.SmartPowerEnabled()
			_ = cfg.WSEnabledOrDefault()
			if cfg.SmartPower != nil {
				*cfg.SmartPower = !*cfg.SmartPower
			}
			if cfg.WSEnabled != nil {
				*cfg.WSEnabled = !*cfg.WSEnabled
			}
		}()
	}
	wg.Wait()
}

func TestNormalizeResetsInvalidCustomProxyAndExportRoundTrips(t *testing.T) {
	for _, rawURL := range []string{
		"",
		"   ",
		"ftp://bad:1234",
		"not-a-url",
		"http://",
		"127.0.0.1:0",
		"127.0.0.1:99999",
		"127.0.0.1:abc",
		"127.0.0.1:7890 extra",
		"http://127.0.0.1:99999",
	} {
		c := Default()
		c.ProxyMode = ProxyCustom
		c.ProxyURL = rawURL
		c.Normalize()
		if c.ProxyMode != ProxySystem || c.ProxyURL != "" {
			t.Errorf("Normalize(ProxyCustom, %q) = (mode=%q, url=%q), want (%q, %q)",
				rawURL, c.ProxyMode, c.ProxyURL, ProxySystem, "")
		}

		// ExportJSON -> ParseImportJSON must round-trip cleanly even if source had
		// an invalid/empty custom proxy before export.
		dirty := Default()
		dirty.ProxyMode = ProxyCustom
		dirty.ProxyURL = rawURL
		exported, err := dirty.ExportJSON()
		if err != nil {
			t.Fatalf("ExportJSON(%q): %v", rawURL, err)
		}
		imported, err := ParseImportJSON(Default(), exported)
		if err != nil {
			t.Fatalf("ParseImportJSON(ExportJSON(%q)) failed: %v", rawURL, err)
		}
		if imported.ProxyMode != ProxySystem || imported.ProxyURL != "" {
			t.Fatalf("round-trip(%q) = (mode=%q, url=%q), want (%q, %q)",
				rawURL, imported.ProxyMode, imported.ProxyURL, ProxySystem, "")
		}
	}

	// Valid custom proxy must be preserved.
	valid := Default()
	valid.ProxyMode = ProxyCustom
	valid.ProxyURL = "http://127.0.0.1:7890"
	valid.Normalize()
	if valid.ProxyMode != ProxyCustom || valid.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("valid custom proxy was altered: mode=%q url=%q", valid.ProxyMode, valid.ProxyURL)
	}
}

func TestNormalizeAndImportCanonicalizeSchemelessProxyURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"127.0.0.1:7890", "http://127.0.0.1:7890"},
		{"  proxy.local:8080  ", "http://proxy.local:8080"},
		{"[::1]:7890", "http://[::1]:7890"},
		{"socks5://127.0.0.1:1080", "socks5://127.0.0.1:1080"},
		{"socks5h://127.0.0.1:1080", "socks5h://127.0.0.1:1080"},
	}
	for _, tc := range cases {
		c := Default()
		c.ProxyMode = ProxyCustom
		c.ProxyURL = tc.in
		c.Normalize()
		if c.ProxyMode != ProxyCustom || c.ProxyURL != tc.want {
			t.Errorf("Normalize(ProxyCustom, %q) = (mode=%q, url=%q), want (%q, %q)",
				tc.in, c.ProxyMode, c.ProxyURL, ProxyCustom, tc.want)
		}

		payload := []byte(`{"proxyMode":"custom","proxyUrl":"` + tc.in + `"}`)
		imported, err := ParseImportJSON(Default(), payload)
		if err != nil {
			t.Errorf("ParseImportJSON(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if imported.ProxyMode != ProxyCustom || imported.ProxyURL != tc.want {
			t.Errorf("ParseImportJSON(%q) = (mode=%q, url=%q), want (%q, %q)",
				tc.in, imported.ProxyMode, imported.ProxyURL, ProxyCustom, tc.want)
		}
	}
}

func TestWriteFileAtomicSyncsAndCleansTempOnFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.json")
	payload := []byte(`{"ok":true}` + "\n")
	if err := writeFileAtomic(target, payload); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("content = %q, want %q", got, payload)
	}

	// Force os.Rename failure by targeting a non-empty directory; temp file must be cleaned up.
	dirTarget := filepath.Join(dir, "blocked-dir")
	if err := os.MkdirAll(filepath.Join(dirTarget, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(dirTarget, payload); err == nil {
		t.Fatal("expected writeFileAtomic onto non-empty directory to fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".tmp") {
			t.Fatalf("leftover temp file after failure: %s", ent.Name())
		}
	}
}

func TestToggleAndToggleResultEdgeCases(t *testing.T) {
	// Normal add and remove via ToggleResult.
	c := Default()
	if added, removed := c.ToggleResult(" tsla "); !added || removed || !c.Contains("TSLA") {
		t.Fatalf("ToggleResult add = (%v, %v), contains=%v", added, removed, c.Contains("TSLA"))
	}
	if added, removed := c.ToggleResult("TSLA"); added || !removed || c.Contains("TSLA") {
		t.Fatalf("ToggleResult remove = (%v, %v), contains=%v", added, removed, c.Contains("TSLA"))
	}

	// Sole remaining symbol: Remove refuses, Toggle must return true (still in watchlist),
	// ToggleResult must return (false, false).
	solo := Default()
	solo.Watchlist = []string{"AAPL"}
	solo.Pinned = "AAPL"
	if !solo.Toggle("aapl") {
		t.Fatal("Toggle on sole remaining symbol must return true because it stays in watchlist")
	}
	if !reflect.DeepEqual(solo.Watchlist, []string{"AAPL"}) {
		t.Fatalf("sole symbol watchlist mutated: %v", solo.Watchlist)
	}
	if added, removed := solo.ToggleResult("AAPL"); added || removed {
		t.Fatalf("ToggleResult on sole symbol = (%v, %v), want (false, false)", added, removed)
	}

	// Invalid symbols: Toggle must return false, ToggleResult (false, false).
	for _, bad := range []string{"", "   ", "BAD&QUERY=1", "TOO_LONG_SYMBOL_EXCEEDING_24_CHARS"} {
		if solo.Toggle(bad) {
			t.Errorf("Toggle(%q) = true, want false", bad)
		}
		if added, removed := solo.ToggleResult(bad); added || removed {
			t.Errorf("ToggleResult(%q) = (%v, %v), want (false, false)", bad, added, removed)
		}
	}

	// Full watchlist: adding a new valid symbol is rejected; Toggle returns false,
	// ToggleResult returns (false, false).
	full := Default()
	full.Watchlist = make([]string, 0, MaxWatchlistSymbols)
	for i := 0; i < MaxWatchlistSymbols; i++ {
		full.Watchlist = append(full.Watchlist, fmt.Sprintf("S%03d", i))
	}
	if full.Toggle("NEWONE") {
		t.Fatal("Toggle on full watchlist for absent symbol must return false")
	}
	if added, removed := full.ToggleResult("NEWONE"); added || removed {
		t.Fatalf("ToggleResult on full watchlist = (%v, %v), want (false, false)", added, removed)
	}
}
