package market

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"stocksf/internal/config"
)

func TestSmartPowerGatesSleepSuspend(t *testing.T) {
	e := New(time.Minute, &http.Client{})
	if !e.SmartPower() {
		t.Fatal("smart power defaults to on")
	}
	e.Suspend()
	if !e.IsSuspended() {
		t.Fatal("sleep must suspend polling while smart power is on")
	}

	// Turning it off also lifts a standing suspension and ignores later sleeps.
	e.SetSmartPower(false)
	if e.SmartPower() || e.IsSuspended() {
		t.Fatal("disabling smart power must clear suspension")
	}
	e.Suspend()
	if e.IsSuspended() {
		t.Fatal("sleep must not pause polling when smart power is off")
	}
}

func TestWSEnabledToggleSignalsStreams(t *testing.T) {
	e := New(time.Minute, &http.Client{})
	if !e.WSEnabled() {
		t.Fatal("WebSocket streaming defaults to on")
	}
	select {
	case <-e.wsReload:
	default:
	}
	e.SetWSEnabled(true) // unchanged: must not churn the sockets
	select {
	case <-e.wsReload:
		t.Fatal("an unchanged toggle must not signal a reload")
	default:
	}
	e.SetWSEnabled(false)
	if e.WSEnabled() {
		t.Fatal("WebSocket streaming should be off")
	}
	select {
	case <-e.wsReload:
	default:
		t.Fatal("turning streaming off must wake the stream goroutine")
	}
}

func TestProbeNetworkReportsLatencyAndFailures(t *testing.T) {
	yahoo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer yahoo.Close()
	binance := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer binance.Close()

	prevY, prevB := probeYahooURL, probeBinanceURL
	probeYahooURL, probeBinanceURL = yahoo.URL, binance.URL
	defer func() { probeYahooURL, probeBinanceURL = prevY, prevB }()

	e, err := NewWithProxy(time.Minute, config.ProxyDirect, "")
	if err != nil {
		t.Fatal(err)
	}
	res := e.ProbeNetwork(context.Background())
	if res.YahooErr != nil || res.YahooLatency <= 0 {
		t.Fatalf("yahoo probe = %v in %v", res.YahooErr, res.YahooLatency)
	}
	if res.BinanceErr == nil {
		t.Fatal("a 429 must be reported as an error")
	}

	// An unreachable endpoint reports the exact transport error.
	binance.Close()
	res = e.ProbeNetwork(context.Background())
	if res.BinanceErr == nil {
		t.Fatal("a closed server must be reported as an error")
	}
}

func TestCacheStatsAndClear(t *testing.T) {
	// Always point at a temp path: the default is the user's real cache.
	e := New(time.Minute, &http.Client{})
	path := filepath.Join(t.TempDir(), "quotes.json")
	e.SetCachePath(path)
	if size, _, ok := e.CacheStats(); ok || size != 0 {
		t.Fatal("missing file must report no stats")
	}
	if err := e.ClearCache(); err != nil {
		t.Fatalf("clearing a missing cache must be a no-op: %v", err)
	}
	if err := os.WriteFile(path, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	size, mod, ok := e.CacheStats()
	if !ok || size != 2048 || mod.IsZero() {
		t.Fatalf("stats = %d %v %v", size, mod, ok)
	}
	if err := e.ClearCache(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cache file should be gone: %v", err)
	}
	if err := e.ClearCache(); err != nil {
		t.Fatalf("clearing twice must stay a no-op: %v", err)
	}

	// Concurrent SaveSnapshot writes must never collide on a shared .tmp file.
	snap := Snapshot{Quotes: []Quote{{Symbol: "AAPL", Price: 200}}, BySymbol: map[string]Quote{"AAPL": {Symbol: "AAPL", Price: 200}}}
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		go func() {
			errs <- SaveSnapshot(path, snap)
		}()
	}
	for i := 0; i < 10; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent SaveSnapshot failed: %v", err)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("cache file permissions = %o, want 0600", mode)
	}
}

func TestProbeURLBrowserHeaders(t *testing.T) {
	var gotUA, gotReferer string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotUA = r.Header.Get("User-Agent")
		gotReferer = r.Header.Get("Referer")
		return fixtureResponse(http.StatusOK, "application/json", "{}"), nil
	})}

	if _, err := probeURL(context.Background(), client, "https://query1.finance.yahoo.com/v8/finance/chart/AAPL"); err != nil {
		t.Fatalf("yahoo probeURL failed: %v", err)
	}
	if gotUA != browserUserAgent {
		t.Fatalf("yahoo User-Agent = %q, want %q", gotUA, browserUserAgent)
	}
	if gotReferer != "https://finance.yahoo.com/" {
		t.Fatalf("yahoo Referer = %q, want %q", gotReferer, "https://finance.yahoo.com/")
	}

	gotUA, gotReferer = "", ""
	if _, err := probeURL(context.Background(), client, "https://data-api.binance.vision/api/v3/ping"); err != nil {
		t.Fatalf("binance probeURL failed: %v", err)
	}
	if gotUA != browserUserAgent {
		t.Fatalf("binance User-Agent = %q, want %q", gotUA, browserUserAgent)
	}
	if gotReferer != "" {
		t.Fatalf("binance Referer = %q, want empty", gotReferer)
	}
}
