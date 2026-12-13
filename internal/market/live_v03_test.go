package market

import (
	"context"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"stocksf/internal/config"
)

// TestLiveProxyTransport is opt-in evidence that a plain Go process (no
// GUI launch environment) picks up the macOS system proxy and can reach a
// host that is unreachable direct. CoinGecko is the canary: direct resets,
// proxied returns 200 on the measured network.
func TestLiveProxyTransport(t *testing.T) {
	if os.Getenv("STOCKSF_LIVE") == "" {
		t.Skip("set STOCKSF_LIVE=1 to probe the live proxy")
	}
	tr, state, err := BuildTransport(config.ProxySystem, "")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet,
		"https://api.coingecko.com/api/v3/simple/price?ids=bitcoin&vs_currencies=usd", nil)
	t.Logf("proxy state=%q route=%s", state, DescribeProxy(req, tr.Proxy))

	client := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req = req.WithContext(ctx)
	setBrowserHeaders(req, false)
	resp, err := client.Do(req)
	if err != nil {
		t.Logf("CoinGecko via transport: %v", err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	t.Logf("CoinGecko via transport: HTTP %d %s", resp.StatusCode, string(body))

	chart, _ := http.NewRequest(http.MethodGet,
		"https://query1.finance.yahoo.com/v8/finance/chart/AAPL?range=1mo&interval=1h", nil)
	chart = chart.WithContext(ctx)
	setBrowserHeaders(chart, true)
	chartResp, chartErr := client.Do(chart)
	if chartErr != nil {
		t.Logf("Yahoo chart via transport: %v", chartErr)
		return
	}
	defer chartResp.Body.Close()
	chartBody, _ := io.ReadAll(io.LimitReader(chartResp.Body, 256))
	t.Logf("Yahoo chart via transport: HTTP %d %s", chartResp.StatusCode, string(chartBody))
}

// TestLiveProviders fetches one representative instrument per provider and
// logs which sources answer from this process. It never fails the build:
// upstream rate limits (e.g. Yahoo ATS 429) are reported, not hidden.
func TestLiveProviders(t *testing.T) {
	if os.Getenv("STOCKSF_LIVE") == "" {
		t.Skip("set STOCKSF_LIVE=1 to probe the live providers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client := DefaultHTTPClient()
	now := time.Now()
	cases := []struct {
		symbol string
		p      QuoteProvider
	}{
		{"AAPL", &YahooProvider{client: client, crumbs: newCrumbManager(client)}},
		{"AAPL", &StooqProvider{client: client}},
		{"USDCNY=X", &FrankfurterProvider{client: client}},
		{"USDCNY=X", &ExchangeRateProvider{client: client}},
		{"BTCUSDT", &BinanceProvider{client: client}},
		{"BTCUSDT", &CoinGeckoProvider{client: client}},
	}
	for _, tc := range cases {
		q, err := tc.p.Fetch(ctx, tc.symbol, now)
		if err != nil {
			t.Logf("%-16s %-10s FAIL %v", tc.p.Name(), tc.symbol, err)
			continue
		}
		t.Logf("%-16s %-10s OK price=%.4f 1D=%d 1W=%d 1M=%d",
			tc.p.Name(), tc.symbol, q.Price, len(q.History[Range1D].Points),
			len(q.History[Range1W].Points), len(q.History[Range1M].Points))
	}
}
