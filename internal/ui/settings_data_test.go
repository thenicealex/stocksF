package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func TestProxyModeAndURLValidation(t *testing.T) {
	a, store, tt := newSettingsTester(t)
	mustClick(t, tt, "Network section")

	// Custom without a URL waits instead of persisting a broken route.
	mustClick(t, tt, "Custom")
	if store.Config().ProxyMode != config.ProxySystem {
		t.Fatalf("Custom must wait for a valid URL, cfg mode = %q", store.Config().ProxyMode)
	}
	if !tt.HasText("Enter a custom proxy URL") {
		t.Fatalf("custom status hint missing: %v", tt.Texts())
	}

	a.proxyURLText = "ftp://nope"
	a.commitProxyURL()
	if !strings.Contains(a.sw.proxyErr, "Invalid") || store.Config().ProxyMode != config.ProxySystem {
		t.Fatalf("malformed URL must show an error and not persist: %q mode=%q", a.sw.proxyErr, store.Config().ProxyMode)
	}
	a.proxyURLText = ""
	a.commitProxyURL()
	if a.sw.proxyErr == "" {
		t.Fatal("empty custom URL must report an error")
	}

	a.proxyURLText = "http://127.0.0.1:7890"
	a.commitProxyURL()
	cfg := store.Config()
	if a.sw.proxyErr != "" || cfg.ProxyMode != config.ProxyCustom || cfg.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("valid URL not applied: err=%q cfg=%+v", a.sw.proxyErr, cfg)
	}
	if got := a.proxyActiveLabel(); !strings.Contains(got, "127.0.0.1:7890") {
		t.Fatalf("active label = %q", got)
	}

	mustClick(t, tt, "Direct")
	if store.Config().ProxyMode != config.ProxyDirect || a.proxyActiveLabel() != "Direct connection" {
		t.Fatalf("Direct not applied: %+v label=%q", store.Config(), a.proxyActiveLabel())
	}

	// Proxy URL with credentials must never display the password in plaintext.
	a.proxyIdx = 1
	a.proxyURLText = "http://alice:topsecret@127.0.0.1:7890"
	a.commitProxyURL()
	if lbl := a.proxyActiveLabel(); strings.Contains(lbl, "topsecret") {
		t.Fatalf("proxyActiveLabel leaked password: %q", lbl)
	}
}

func TestNetworkProbeReportsLatencyAndErrors(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	mustClick(t, tt, "Network section")

	a.probeFn = func(context.Context) market.NetworkProbeResult {
		return market.NetworkProbeResult{
			YahooLatency: 142 * time.Millisecond, BinanceLatency: 88 * time.Millisecond,
		}
	}
	mustClick(t, tt, "Test connection")
	if !tt.HasText("Yahoo 142ms · Binance 88ms") || a.sw.probeFailed {
		t.Fatalf("latency line wrong: %q failed=%v", a.sw.probeText, a.sw.probeFailed)
	}

	a.probeFn = func(context.Context) market.NetworkProbeResult {
		return market.NetworkProbeResult{
			YahooErr: errors.New("proxyconnect tcp: connection refused"), BinanceLatency: 90 * time.Millisecond,
		}
	}
	mustClick(t, tt, "Test connection")
	if !a.sw.probeFailed || !strings.Contains(a.sw.probeText, "Yahoo: proxyconnect tcp: connection refused") ||
		!strings.Contains(a.sw.probeText, "Binance 90ms") {
		t.Fatalf("error line wrong: %q", a.sw.probeText)
	}
}

func TestSettingsFilterShowsResultsAndJumps(t *testing.T) {
	a, _, tt := newSettingsTester(t)
	mustClick(t, tt, "Filter settings")
	tt.Type("proxy")
	settle(tt)
	if a.sw.filter != "proxy" {
		t.Fatalf("filter text = %q", a.sw.filter)
	}
	for _, want := range []string{"Search Results", "Proxy Mode", "Custom Proxy URL"} {
		if !tt.HasText(want) {
			t.Errorf("filter results missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("Launch at Login") {
		t.Fatalf("filter must hide unrelated settings: %v", tt.Texts())
	}
	mustClick(t, tt, "Open Proxy Mode")
	if a.sw.section != secNetwork || a.sw.filter != "" || !tt.HasText("Proxy routing & real-time feeds") {
		t.Fatalf("result click should jump to Network: section=%d filter=%q", a.sw.section, a.sw.filter)
	}

	a.sw.filter = "zzzz"
	settle(tt)
	if !tt.HasText("No matching settings") {
		t.Fatalf("empty filter result state missing: %v", tt.Texts())
	}
}

func TestPriceAlertsCRUDInDataSection(t *testing.T) {
	a, store, tt := newSettingsTester(t)
	_ = store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{Symbol: "AAPL", Direction: config.AlertAbove, Target: 250})
		c.SetAlert(config.Alert{Symbol: "NVDA", Direction: config.AlertBelow, Target: 120.5})
	})
	mustClick(t, tt, "Data section")
	for _, want := range []string{"AAPL", "Above", "250", "NVDA", "Below", "120.5", "2 alerts armed"} {
		if !tt.HasText(want) {
			t.Errorf("alerts list missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("No price alerts yet") {
		t.Fatal("empty state must be hidden when alerts exist")
	}

	mustClick(t, tt, "Alert AAPL switch")
	if al, _ := store.Config().Alert("AAPL"); al.Armed {
		t.Fatal("alert toggle did not disarm AAPL")
	}
	if a.armedAlertCount() != 1 || !tt.HasText("1 alert armed") {
		t.Fatalf("armed count wrong: %d %v", a.armedAlertCount(), tt.Texts())
	}
	mustClick(t, tt, "Alert AAPL switch")
	if al, _ := store.Config().Alert("AAPL"); !al.Armed {
		t.Fatal("alert toggle did not re-arm AAPL")
	}

	mustClick(t, tt, "Delete alert AAPL")
	if _, ok := store.Config().Alert("AAPL"); ok || tt.HasText("Delete alert AAPL") {
		t.Fatal("AAPL alert not deleted")
	}
	mustClick(t, tt, "Delete alert NVDA")
	if !tt.HasText("No price alerts yet") {
		t.Fatalf("empty state missing after deleting every alert: %v", tt.Texts())
	}
}

func TestCacheSummaryClearAndBackupButtons(t *testing.T) {
	store := testStore(t)
	engine := market.New(time.Minute, nil)
	path := filepath.Join(t.TempDir(), "quotes.json")
	engine.SetCachePath(path)
	if err := os.WriteFile(path, make([]byte, 128*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	a := New(store, engine)
	a.snap = testSnapshot()
	backup := filepath.Join(t.TempDir(), "backup.json")
	a.exportPathFn = func() (string, error) { return backup, nil }
	a.importPathFn = func() (string, error) { return backup, nil }
	tt := mui.NewTester(a.settingsView, settingsWinW, settingsWinH)
	settle(tt)
	mustClick(t, tt, "Data section")

	if got := a.cacheSummary(); !strings.HasPrefix(got, "128 KB") || !strings.Contains(got, "refreshed") {
		t.Fatalf("cache summary = %q", got)
	}
	mustClick(t, tt, "Clear cache")
	if _, err := os.Stat(path); !os.IsNotExist(err) || a.sw.cacheNote != "Cache cleared" {
		t.Fatalf("cache not cleared: err=%v note=%q", err, a.sw.cacheNote)
	}
	if !strings.HasPrefix(a.cacheSummary(), "0 B") {
		t.Fatalf("cache summary after clear = %q", a.cacheSummary())
	}

	mustClick(t, tt, "Export config")
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("export did not write a backup: %v", err)
	}
	_ = store.Update(func(c *config.Config) { c.Watchlist = []string{"TSLA"} })
	mustClick(t, tt, "Import config")
	if !containsSymbol(store.Config().Watchlist, "AAPL") {
		t.Fatalf("import did not restore the watchlist: %v", store.Config().Watchlist)
	}
}

func TestFormatBytesAndProbeFormatting(t *testing.T) {
	for in, want := range map[int64]string{0: "0 B", 900: "900 B", 1024: "1 KB", 131072: "128 KB", 3 << 20: "3.0 MB"} {
		if got := formatBytes(in); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", in, got, want)
		}
	}
	text, failed := formatProbe(market.NetworkProbeResult{
		YahooLatency: 142 * time.Millisecond, BinanceErr: context.DeadlineExceeded,
	})
	if !failed || text != "Yahoo 142ms · Binance: timed out" {
		t.Fatalf("formatProbe = %q failed=%v", text, failed)
	}
}
