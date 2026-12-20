package market

import (
	"context"
	"sync"
	"time"
)

const (
	dailyHistoryTTL        = 30 * time.Minute
	maxDailyHistoryEntries = 64
)

type cachedDailySeries struct {
	series Series
	at     time.Time
}

type dailyHistoryCache struct {
	mu      sync.Mutex
	entries map[string]cachedDailySeries
}

func (c *dailyHistoryCache) get(symbol string, now time.Time) (Series, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		return Series{}, false
	}
	e, ok := c.entries[symbol]
	if !ok || len(e.series.Points) == 0 || now.Sub(e.at) > dailyHistoryTTL {
		return Series{}, false
	}
	return NewSeries(append([]Point(nil), e.series.Points...)), true
}

func (c *dailyHistoryCache) put(symbol string, s Series, now time.Time) {
	if len(s.Points) == 0 {
		return
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]cachedDailySeries)
	}
	if _, exists := c.entries[symbol]; !exists && len(c.entries) >= maxDailyHistoryEntries {
		for k, v := range c.entries {
			if now.Sub(v.at) > dailyHistoryTTL {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxDailyHistoryEntries {
			var oldestKey string
			var oldestAt time.Time
			for k, v := range c.entries {
				if oldestKey == "" || v.at.Before(oldestAt) {
					oldestKey, oldestAt = k, v.at
				}
			}
			if oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[symbol] = cachedDailySeries{
		series: NewSeries(append([]Point(nil), s.Points...)),
		at:     now,
	}
	c.mu.Unlock()
}

// mergeHistoricalSeries prepends daily samples older than the earliest
// intraday sample so 1D/1W/1M keep hourly precision while 3M/1Y/YTD span a
// full year.
func mergeHistoricalSeries(older, recent Series) Series {
	if len(older.Points) == 0 {
		return recent
	}
	if len(recent.Points) == 0 {
		return older
	}
	cutoff := recent.Points[0].Time
	merged := make([]Point, 0, len(older.Points)+len(recent.Points))
	for _, p := range older.Points {
		if p.Time.Before(cutoff) {
			merged = append(merged, p)
		}
	}
	if len(merged) == 0 {
		return recent
	}
	merged = append(merged, recent.Points...)
	return NewSeries(merged)
}

// QuoteProvider is one independent data source. Name() is shown in the
// diagnostics panel; Supports() lets the chain order providers by asset
// class; Fetch() receives the engine's clock so tests stay deterministic.
type QuoteProvider interface {
	Name() string
	Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error)
	Supports(symbol string) bool
}

// Provider names are also the chain's ordering keys.
const (
	providerYahoo          = "Yahoo"
	providerStooq          = "Stooq"
	providerFrankfurter    = "Frankfurter"
	providerExchange       = "ExchangeRate-API"
	providerBinance        = "Binance"
	providerBinanceFutures = "Binance Futures"
	providerOKXFutures     = "OKX Futures"
	providerCoinGecko      = "CoinGecko"
)

var (
	yahooChartHosts = []string{
		"https://query1.finance.yahoo.com/v8/finance/chart/",
		"https://query2.finance.yahoo.com/v8/finance/chart/",
	}
	// api.binance.com is deliberately dropped: measured direct connection
	// reset and 451 restricted-location through the proxy. The public data
	// mirror answers 200 both ways.
	binanceKlineHosts = []string{
		"https://data-api.binance.vision/api/v3/klines",
	}
	binanceFuturesKlineHosts = []string{
		"https://fapi.binance.com/fapi/v1/klines",
	}
	binanceFuturesFundingHosts = []string{
		"https://fapi.binance.com/fapi/v1/premiumIndex",
	}
	okxFuturesCandleHosts = []string{
		"https://www.okx.com/api/v5/market/candles",
	}
	okxFuturesFundingHosts = []string{
		"https://www.okx.com/api/v5/public/funding-rate",
	}
)
