package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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
