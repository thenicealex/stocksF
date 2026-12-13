package market

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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
	okxFuturesCandleHosts = []string{
		"https://www.okx.com/api/v5/market/candles",
	}
)

// ---- Yahoo v8 chart -------------------------------------------------------

// YahooProvider fetches stocks, indices, commodities and FX from Yahoo's v8
// chart API. query1 → query2 host fallback, full browser headers, body-type
// validation (HTML geoblock / 451 JSON are provider failures, never data)
// and short exponential retries protect against a flaky proxied upstream.
type YahooProvider struct {
	client *http.Client
	crumbs *crumbManager
	daily  dailyHistoryCache
}

func (p *YahooProvider) Name() string { return providerYahoo }

func (p *YahooProvider) Supports(symbol string) bool {
	// Our crypto symbols are Binance-style (BTCUSDT), not Yahoo's BTC-USD.
	switch Classify(symbol) {
	case CategoryStocks, CategoryIndices, CategoryCommodities, CategoryForex:
		return true
	default:
		return false
	}
}

func yahooChartURLs(symbol, crumb string) []string {
	return yahooChartRangeURLs(symbol, "1mo", "1h", crumb)
}

func yahooChartRangeURLs(symbol, rng, interval, crumb string) []string {
	suffix := "?range=" + rng + "&interval=" + interval + "&includePrePost=false&events=div%2Csplits"
	urls := make([]string, 0, len(yahooChartHosts))
	for _, host := range yahooChartHosts {
		urls = append(urls, appendCrumb(host+url.PathEscape(symbol)+suffix, crumb))
	}
	return urls
}

func (p *YahooProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	crumb := p.crumbs.Cached()
	result, err := fetchWithRetry(ctx, p.client, yahooChartURLs(symbol, crumb), true,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil && p.crumbs.Enabled() && crumbTriggered(err) {
		if crumb != "" {
			p.crumbs.Invalidate(crumb)
		}
		// Never block the chain: a failed bootstrap just leaves the crumb
		// empty and the next provider is tried immediately.
		if c, cerr := p.crumbs.Ensure(ctx); cerr == nil && c != "" && c != crumb {
			crumb = c
			result, err = fetchWithRetry(ctx, p.client, yahooChartURLs(symbol, c), true,
				2, providerBackoffs, rejectHTMLResult)
		}
	}
	if err != nil {
		return Quote{}, fmt.Errorf("yahoo: %w", err)
	}
	var older Series
	if cached, ok := p.daily.get(symbol, now); ok {
		older = cached
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			yahooChartRangeURLs(symbol, "1y", "1d", crumb), true,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if parsed, pErr := parseYahooPoints(dailyRes.Body); pErr == nil && len(parsed.Points) > 1 {
				older = parsed
				p.daily.put(symbol, parsed, now)
			}
		}
		cancel()
	}
	return parseYahooChartWithHistory(result.Body, symbol, older, now)
}

type yahooResponse struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Symbol               string         `json:"symbol"`
				Currency             string         `json:"currency"`
				RegularMarketPrice   float64        `json:"regularMarketPrice"`
				ChartPreviousClose   float64        `json:"chartPreviousClose"`
				PreviousClose        float64        `json:"previousClose"`
				RegularMarketTime    int64          `json:"regularMarketTime"`
				ExchangeName         string         `json:"exchangeName"`
				FullExchangeName     string         `json:"fullExchangeName"`
				ExchangeTimezone     string         `json:"exchangeTimezoneName"`
				HasPrePostMarket     bool           `json:"hasPrePostMarketData"`
				CurrentTradingPeriod TradingPeriods `json:"currentTradingPeriod"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
					Close []*float64 `json:"close"`
				} `json:"quote"`
			} `json:"indicators"`
		} `json:"result"`
		Error *struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"chart"`
}

func parseYahooPoints(body []byte) (Series, error) {
	var data yahooResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return Series{}, fmt.Errorf("decode chart: %w", err)
	}
	if data.Chart.Error != nil {
		return Series{}, fmt.Errorf("%s: %s", data.Chart.Error.Code, data.Chart.Error.Description)
	}
	if len(data.Chart.Result) == 0 || len(data.Chart.Result[0].Indicators.Quote) == 0 {
		return Series{}, errors.New("empty chart result")
	}
	r := data.Chart.Result[0]
	closes := r.Indicators.Quote[0].Close
	points := make([]Point, 0, len(closes))
	for i, c := range closes {
		if c == nil || !validPrice(*c) || i >= len(r.Timestamp) {
			continue
		}
		points = append(points, Point{Time: time.Unix(r.Timestamp[i], 0).UTC(), Value: *c})
	}
	return NewSeries(points), nil
}

func parseYahooChart(body []byte, symbol string, now time.Time) (Quote, error) {
	return parseYahooChartWithHistory(body, symbol, Series{}, now)
}

func parseYahooChartWithHistory(body []byte, symbol string, older Series, now time.Time) (Quote, error) {
	var data yahooResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return Quote{}, fmt.Errorf("decode chart: %w", err)
	}
	if data.Chart.Error != nil {
		return Quote{}, fmt.Errorf("%s: %s", data.Chart.Error.Code, data.Chart.Error.Description)
	}
	if len(data.Chart.Result) == 0 {
		return Quote{}, errors.New("empty chart result")
	}
	r := data.Chart.Result[0]
	if len(r.Indicators.Quote) == 0 {
		return Quote{}, errors.New("no quote series")
	}

	closes := r.Indicators.Quote[0].Close
	points := make([]Point, 0, len(closes))
	for i, c := range closes {
		if c == nil || !validPrice(*c) || i >= len(r.Timestamp) {
			continue
		}
		points = append(points, Point{Time: time.Unix(r.Timestamp[i], 0).UTC(), Value: *c})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Quote{}, errors.New("no usable closes")
	}
	price := r.Meta.RegularMarketPrice
	if !validPrice(price) {
		price = series.Points[len(series.Points)-1].Value
	}
	series = mergeHistoricalSeries(older, withLiveTick(series, price, now))

	// chartPreviousClose is the close *before the whole 1-month window*,
	// which produces the wrong sign for a daily change. The previous
	// session's close is the right reference; a 24h look-back is the last
	// resort (and matches the crypto feed's semantics).
	reference := r.Meta.PreviousClose
	if !validPrice(reference) {
		reference = r.Meta.ChartPreviousClose
	}
	if !validPrice(reference) || reference > series.Max*2 || reference < series.Min/3 {
		day := series.Since(now.Add(-24 * time.Hour))
		if len(day.Points) > 0 {
			reference = day.Points[0].Value
		} else {
			reference = series.Points[0].Value
		}
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Session = SessionFromPeriods(now, r.Meta.CurrentTradingPeriod)
	q.Exchange = r.Meta.FullExchangeName
	if q.Exchange == "" {
		q.Exchange = r.Meta.ExchangeName
	}
	return q, nil
}

// ---- Stooq CSV (best-effort backup) --------------------------------------

var errStooqPoW = errors.New("Stooq returned a JavaScript SHA-256 proof-of-work challenge (HTML), not CSV")

// StooqProvider is an honest best-effort backup for stocks/indices. On
// 2026-12-11 both Stooq CSV endpoints answered 200 with a 796-byte HTML
// SHA-256 challenge (direct AND proxied). That must be detected as a
// provider failure and never parsed as CSV.
type StooqProvider struct{ client *http.Client }

func (p *StooqProvider) Name() string { return providerStooq }

func (p *StooqProvider) Supports(symbol string) bool {
	switch Classify(symbol) {
	case CategoryStocks, CategoryIndices, CategoryCommodities:
		return true
	default:
		return false
	}
}

func stooqCode(symbol string) string {
	s := strings.ToLower(strings.TrimSpace(symbol))
	switch {
	case strings.HasSuffix(s, "=f"):
		return strings.TrimSuffix(s, "=f") + ".f"
	case strings.HasPrefix(s, "^"):
		return s
	case strings.Contains(s, "."):
		return s
	default:
		return s + ".us"
	}
}

func (p *StooqProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	code := url.QueryEscape(stooqCode(symbol))
	urls := []string{
		"https://stooq.com/q/l/s/?s=" + code + "&f=sd2t2ohlcv&h&e=csv",
		"https://stooq.com/q/d/l/?s=" + code + "&i=d",
	}
	result, err := fetchWithRetry(ctx, p.client, urls, false, 1, providerBackoffs, func(r httpResult) error {
		if looksLikeHTML(r) {
			return errStooqPoW
		}
		return nil
	})
	if err != nil {
		return Quote{}, fmt.Errorf("stooq: %w", err)
	}
	series, err := parseStooqCSV(result.Body)
	if err != nil {
		return Quote{}, fmt.Errorf("stooq: %w", err)
	}
	price := series.Points[len(series.Points)-1].Value
	reference := price
	if len(series.Points) > 1 {
		reference = series.Points[len(series.Points)-2].Value
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Exchange = "Stooq"
	return q, nil
}

// parseStooqCSV accepts both the intraday
// "Date,Time,Open,High,Low,Close,Volume" and the daily
// "Date,Open,High,Low,Close,Volume" shapes.
func parseStooqCSV(body []byte) (Series, error) {
	rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		return Series{}, fmt.Errorf("decode CSV: %w", err)
	}
	if len(rows) < 2 {
		return Series{}, errors.New("CSV has no data rows")
	}
	header := make(map[string]int, len(rows[0]))
	for i, h := range rows[0] {
		header[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	dateIdx, hasDate := header["date"]
	closeIdx, hasClose := header["close"]
	if !hasDate || !hasClose {
		return Series{}, errors.New("CSV has no Date/Close columns")
	}
	timeIdx, hasTime := header["time"]
	points := make([]Point, 0, len(rows)-1)
	for _, row := range rows[1:] {
		if dateIdx >= len(row) || closeIdx >= len(row) {
			continue
		}
		date := strings.TrimSpace(row[dateIdx])
		stamp := date
		if hasTime && timeIdx < len(row) && strings.TrimSpace(row[timeIdx]) != "" {
			stamp += " " + strings.TrimSpace(row[timeIdx])
		}
		var t time.Time
		var parseErr error
		if hasTime && strings.Contains(stamp, " ") {
			t, parseErr = time.Parse("2006-01-02 15:04:05", stamp)
		} else {
			t, parseErr = time.Parse("2006-01-02", date)
		}
		if parseErr != nil {
			continue
		}
		v, convErr := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(row[closeIdx], ",", "")), 64)
		if convErr != nil {
			continue
		}
		points = append(points, Point{Time: t.UTC(), Value: v})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("CSV has no usable closes")
	}
	return series, nil
}

// ---- Fiat FX --------------------------------------------------------------

// parseFXPair maps USDCNY=X → (USD, CNY) and EURUSD=X → (EUR, USD).
func parseFXPair(symbol string) (string, string, bool) {
	if !strings.HasSuffix(symbol, "=X") {
		return "", "", false
	}
	pair := strings.TrimSuffix(symbol, "=X")
	if len(pair) != 6 {
		return "", "", false
	}
	base, quote := pair[:3], pair[3:]
	if !isAlpha3(base) || !isAlpha3(quote) || base == quote {
		return "", "", false
	}
	return base, quote, true
}

func isAlpha3(s string) bool {
	if len(s) != 3 {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// FrankfurterProvider serves fiat pairs from the ECB daily reference rates.
// /v1/latest gives the price and /v1/{start}.. gives a coarse business-day
// Series. Both work without a proxy and need no key.
type FrankfurterProvider struct{ client *http.Client }

func (p *FrankfurterProvider) Name() string { return providerFrankfurter }

func (p *FrankfurterProvider) Supports(symbol string) bool {
	_, _, ok := parseFXPair(symbol)
	return ok
}

func (p *FrankfurterProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	base, quote, ok := parseFXPair(symbol)
	if !ok {
		return Quote{}, errors.New("not a fiat pair")
	}
	latestURL := "https://api.frankfurter.dev/v1/latest?" + url.Values{
		"base": {base}, "symbols": {quote},
	}.Encode()
	result, err := fetchWithRetry(ctx, p.client, []string{latestURL}, false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("frankfurter latest: %w", err)
	}
	var latest struct {
		Date  string             `json:"date"`
		Rates map[string]float64 `json:"rates"`
	}
	if err := json.Unmarshal(result.Body, &latest); err != nil {
		return Quote{}, fmt.Errorf("frankfurter decode: %w", err)
	}
	price, ok := latest.Rates[quote]
	if !ok || !validPrice(price) {
		return Quote{}, fmt.Errorf("frankfurter: no %s rate", quote)
	}

	// Business days only, no intraday values. A failed history request
	// degrades to a single observation rather than a fabricated curve.
	series := singlePointSeries(latest.Date, price, now)
	reference := price
	if ctx.Err() == nil {
		start := now.UTC().AddDate(-1, 0, -5).Format("2006-01-02")
		historyURL := "https://api.frankfurter.dev/v1/" + start + "..?" + url.Values{
			"base": {base}, "symbols": {quote},
		}.Encode()
		if history, hErr := fetchWithRetry(ctx, p.client, []string{historyURL}, false,
			2, providerBackoffs, rejectHTMLResult); hErr == nil {
			var ts struct {
				Rates map[string]map[string]float64 `json:"rates"`
			}
			if json.Unmarshal(history.Body, &ts) == nil && len(ts.Rates) > 0 {
				points := make([]Point, 0, len(ts.Rates))
				for date, rates := range ts.Rates {
					if v, exists := rates[quote]; exists && validPrice(v) {
						if t, pErr := time.Parse("2006-01-02", date); pErr == nil {
							points = append(points, Point{Time: t.UTC(), Value: v})
						}
					}
				}
				full := NewSeries(points)
				if len(full.Points) > 1 {
					series = full
					reference = full.Points[len(full.Points)-2].Value
				}
			}
		}
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Exchange = "Frankfurter / ECB"
	q.Session = SessionRegular
	return q, nil
}

// singlePointSeries is used by price-only feeds. One real observation is
// honest; the UI renders "No history for this range" instead of drawing a
// fabricated curve or a degenerate "17:58 → 17:58" range.
func singlePointSeries(date string, price float64, now time.Time) Series {
	t := now.UTC()
	if date != "" {
		if parsed, err := time.Parse("2006-01-02", date); err == nil {
			t = parsed.UTC()
		}
	}
	return NewSeries([]Point{{Time: t, Value: price}})
}

// ExchangeRateProvider is the fiat backup. open.er-api.com publishes one
// daily snapshot per base; there is no real time series, so History holds
// exactly one observation (never a made-up curve).
type ExchangeRateProvider struct{ client *http.Client }

func (p *ExchangeRateProvider) Name() string { return providerExchange }

func (p *ExchangeRateProvider) Supports(symbol string) bool {
	_, _, ok := parseFXPair(symbol)
	return ok
}

func (p *ExchangeRateProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	base, quote, ok := parseFXPair(symbol)
	if !ok {
		return Quote{}, errors.New("not a fiat pair")
	}
	result, err := fetchWithRetry(ctx, p.client,
		[]string{"https://open.er-api.com/v6/latest/USD"}, false,
		2, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("exchange-rate: %w", err)
	}
	var data struct {
		Result             string             `json:"result"`
		Rates              map[string]float64 `json:"rates"`
		TimeLastUpdateUnix int64              `json:"time_last_update_unix"`
	}
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return Quote{}, fmt.Errorf("exchange-rate decode: %w", err)
	}
	if !strings.EqualFold(data.Result, "success") || len(data.Rates) == 0 {
		return Quote{}, errors.New("exchange-rate: unsuccessful response")
	}
	baseRate := data.Rates[base]
	quoteRate := data.Rates[quote]
	if base == "USD" {
		baseRate = 1
	}
	if quote == "USD" {
		quoteRate = 1
	}
	if !validPrice(baseRate) || !validPrice(quoteRate) {
		return Quote{}, fmt.Errorf("exchange-rate: missing %s/%s rates", base, quote)
	}
	price := quoteRate / baseRate
	if !validPrice(price) {
		return Quote{}, errors.New("exchange-rate: invalid derived price")
	}
	observed := now.UTC()
	if data.TimeLastUpdateUnix > 0 {
		observed = time.Unix(data.TimeLastUpdateUnix, 0).UTC()
	}
	series := NewSeries([]Point{{Time: observed, Value: price}})
	q := buildQuote(symbol, price, price, series, now)
	q.Exchange = "ExchangeRate-API"
	q.Session = SessionRegular
	return q, nil
}

// ---- Crypto ---------------------------------------------------------------

// BinanceProvider keeps the original klines logic on the public data
// mirror, which answers 200 direct and proxied.
type BinanceProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *BinanceProvider) Name() string { return providerBinance }

func (p *BinanceProvider) Supports(symbol string) bool {
	return strings.HasSuffix(symbol, "USDT") && len(symbol) > len("USDT")
}

func parseBinanceKlines(body []byte) (Series, error) {
	var rows [][]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return Series{}, fmt.Errorf("decode klines: %w", err)
	}
	points := make([]Point, 0, len(rows))
	for _, row := range rows {
		if len(row) < 5 {
			continue
		}
		var ms int64
		if err := json.Unmarshal(row[0], &ms); err != nil {
			continue
		}
		var closeStr string
		if err := json.Unmarshal(row[4], &closeStr); err != nil {
			continue
		}
		v, err := strconv.ParseFloat(closeStr, 64)
		if err != nil || !validPrice(v) {
			continue
		}
		points = append(points, Point{Time: time.UnixMilli(ms).UTC(), Value: v})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("no usable klines")
	}
	return series, nil
}

func binanceKlineURLs(symbol, interval, limit string) []string {
	q := url.Values{}
	q.Set("symbol", symbol)
	q.Set("interval", interval)
	q.Set("limit", limit)
	urls := make([]string, 0, len(binanceKlineHosts))
	for _, host := range binanceKlineHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	return urls
}

func (p *BinanceProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	result, err := fetchWithRetry(ctx, p.client, binanceKlineURLs(symbol, "1h", "720"), false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("binance: %w", err)
	}
	series, err := parseBinanceKlines(result.Body)
	if err != nil {
		return Quote{}, err
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)

	if cached, ok := p.daily.get(symbol, now); ok {
		series = mergeHistoricalSeries(cached, series)
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			binanceKlineURLs(symbol, "1d", "370"), false,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if older, pErr := parseBinanceKlines(dailyRes.Body); pErr == nil && len(older.Points) > 1 {
				p.daily.put(symbol, older, now)
				series = mergeHistoricalSeries(older, series)
			}
		}
		cancel()
	}

	day := series.Since(now.Add(-24 * time.Hour))
	reference := price
	if len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	quote := buildQuote(symbol, price, reference, series, now)
	quote.Session = SessionRegular // crypto trades 24/7
	quote.Exchange = "Binance"
	return quote, nil
}

// BinanceFuturesProvider fetches USDT-margined perpetual futures klines from
// Binance USD-M Futures (fapi.binance.com).
type BinanceFuturesProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *BinanceFuturesProvider) Name() string { return providerBinanceFutures }

func (p *BinanceFuturesProvider) Supports(symbol string) bool {
	return IsCryptoFutures(symbol) || isStreamableCrypto(symbol)
}

func binanceFuturesKlineURLs(symbol, interval, limit string) []string {
	q := url.Values{}
	q.Set("symbol", CryptoFuturesBaseSymbol(symbol))
	q.Set("interval", interval)
	q.Set("limit", limit)
	urls := make([]string, 0, len(binanceFuturesKlineHosts))
	for _, host := range binanceFuturesKlineHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	return urls
}

func (p *BinanceFuturesProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	result, err := fetchWithRetry(ctx, p.client, binanceFuturesKlineURLs(symbol, "1h", "720"), false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("binance futures: %w", err)
	}
	series, err := parseBinanceKlines(result.Body)
	if err != nil {
		return Quote{}, err
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)

	if cached, ok := p.daily.get(symbol, now); ok {
		series = mergeHistoricalSeries(cached, series)
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			binanceFuturesKlineURLs(symbol, "1d", "370"), false,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if older, pErr := parseBinanceKlines(dailyRes.Body); pErr == nil && len(older.Points) > 1 {
				p.daily.put(symbol, older, now)
				series = mergeHistoricalSeries(older, series)
			}
		}
		cancel()
	}

	day := series.Since(now.Add(-24 * time.Hour))
	reference := price
	if len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	quote := buildQuote(symbol, price, reference, series, now)
	quote.Session = SessionRegular
	quote.Exchange = "Binance Futures"
	return quote, nil
}

// OKXFuturesProvider is the backup feed for USDT-margined perpetual futures
// when Binance USD-M Futures is geo-blocked or unreachable.
type OKXFuturesProvider struct {
	client *http.Client
	daily  dailyHistoryCache
}

func (p *OKXFuturesProvider) Name() string { return providerOKXFutures }

func (p *OKXFuturesProvider) Supports(symbol string) bool {
	return IsCryptoFutures(symbol) || isStreamableCrypto(symbol)
}

func okxSwapInstID(symbol string) string {
	base := strings.TrimSuffix(CryptoFuturesBaseSymbol(symbol), "USDT")
	return base + "-USDT-SWAP"
}

func okxFuturesCandleURLs(symbol, bar, limit string) []string {
	q := url.Values{}
	q.Set("instId", okxSwapInstID(symbol))
	q.Set("bar", bar)
	q.Set("limit", limit)
	urls := make([]string, 0, len(okxFuturesCandleHosts))
	for _, host := range okxFuturesCandleHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	return urls
}

func parseOKXCandles(body []byte) (Series, error) {
	var resp struct {
		Code string     `json:"code"`
		Msg  string     `json:"msg"`
		Data [][]string `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return Series{}, fmt.Errorf("decode okx candles: %w", err)
	}
	if resp.Code != "" && resp.Code != "0" {
		return Series{}, fmt.Errorf("okx error %s: %s", resp.Code, resp.Msg)
	}
	points := make([]Point, 0, len(resp.Data))
	for _, row := range resp.Data {
		if len(row) < 5 {
			continue
		}
		ms, err := strconv.ParseInt(strings.TrimSpace(row[0]), 10, 64)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(row[4]), 64)
		if err != nil || !validPrice(v) {
			continue
		}
		points = append(points, Point{Time: time.UnixMilli(ms).UTC(), Value: v})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("no usable okx candles")
	}
	return series, nil
}

func (p *OKXFuturesProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	result, err := fetchWithRetry(ctx, p.client, okxFuturesCandleURLs(symbol, "1H", "300"), false,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Quote{}, fmt.Errorf("okx futures: %w", err)
	}
	series, err := parseOKXCandles(result.Body)
	if err != nil {
		return Quote{}, err
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)

	if cached, ok := p.daily.get(symbol, now); ok {
		series = mergeHistoricalSeries(cached, series)
	} else if ctx.Err() == nil {
		subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if dailyRes, dErr := fetchWithRetry(subCtx, p.client,
			okxFuturesCandleURLs(symbol, "1D", "300"), false,
			1, providerBackoffs, rejectHTMLResult); dErr == nil {
			if older, pErr := parseOKXCandles(dailyRes.Body); pErr == nil && len(older.Points) > 1 {
				p.daily.put(symbol, older, now)
				series = mergeHistoricalSeries(older, series)
			}
		}
		cancel()
	}

	day := series.Since(now.Add(-24 * time.Hour))
	reference := price
	if len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	quote := buildQuote(symbol, price, reference, series, now)
	quote.Session = SessionRegular
	quote.Exchange = "OKX Futures"
	return quote, nil
}

var coinGeckoIDs = map[string]string{
	"BTC": "bitcoin", "ETH": "ethereum", "SOL": "solana", "BNB": "binancecoin",
	"XRP": "ripple", "DOGE": "dogecoin", "ADA": "cardano", "LTC": "litecoin",
	"AVAX": "avalanche-2", "DOT": "polkadot", "LINK": "chainlink",
	"TRX": "tron", "MATIC": "matic-network", "SHIB": "shiba-inu",
}

func coinGeckoID(symbol string) string {
	base := strings.ToUpper(strings.TrimSuffix(symbol, "USDT"))
	if id, ok := coinGeckoIDs[base]; ok {
		return id
	}
	return strings.ToLower(base)
}

// CoinGeckoProvider is the crypto backup: simple/price for the live quote
// and market_chart for a real 30-day history. CoinGecko is unreachable
// direct from this network but answers 200 through the system proxy.
type CoinGeckoProvider struct{ client *http.Client }

func (p *CoinGeckoProvider) Name() string { return providerCoinGecko }

func (p *CoinGeckoProvider) Supports(symbol string) bool {
	return strings.HasSuffix(symbol, "USDT") && len(symbol) > len("USDT")
}

func (p *CoinGeckoProvider) Fetch(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	id := coinGeckoID(symbol)
	price, changePct, priceErr := p.simplePrice(ctx, id)
	series, chartErr := p.marketChart(ctx, id)
	if priceErr != nil && chartErr != nil {
		return Quote{}, fmt.Errorf("coingecko: %w; %w", priceErr, chartErr)
	}
	if chartErr == nil && len(series.Points) > 0 {
		if priceErr != nil {
			price = series.Points[len(series.Points)-1].Value
		}
		series = withLiveTick(series, price, now)
	}
	if !validPrice(price) {
		return Quote{}, errors.New("coingecko: no usable price")
	}
	if len(series.Points) == 0 {
		series = NewSeries([]Point{{Time: now, Value: price}})
	}
	reference := price
	switch {
	case changePct != 0 && changePct > -99:
		reference = price / (1 + changePct/100)
	default:
		if day := series.Since(now.Add(-24 * time.Hour)); len(day.Points) > 0 {
			reference = day.Points[0].Value
		}
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Session = SessionRegular
	q.Exchange = "CoinGecko"
	return q, nil
}

func (p *CoinGeckoProvider) simplePrice(ctx context.Context, id string) (float64, float64, error) {
	raw := "https://api.coingecko.com/api/v3/simple/price?" + url.Values{
		"ids": {id}, "vs_currencies": {"usd"}, "include_24hr_change": {"true"},
	}.Encode()
	result, err := fetchWithRetry(ctx, p.client, []string{raw}, false,
		2, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return 0, 0, err
	}
	var data map[string]struct {
		USD          float64  `json:"usd"`
		USD24hChange *float64 `json:"usd_24h_change"`
	}
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return 0, 0, err
	}
	entry, ok := data[id]
	if !ok || !validPrice(entry.USD) {
		return 0, 0, fmt.Errorf("no %s price", id)
	}
	pct := 0.0
	if entry.USD24hChange != nil {
		pct = *entry.USD24hChange
	}
	return entry.USD, pct, nil
}

func (p *CoinGeckoProvider) marketChart(ctx context.Context, id string) (Series, error) {
	raw := "https://api.coingecko.com/api/v3/coins/" + id + "/market_chart?" + url.Values{
		"vs_currency": {"usd"}, "days": {"30"},
	}.Encode()
	result, err := fetchWithRetry(ctx, p.client, []string{raw}, false,
		2, providerBackoffs, rejectHTMLResult)
	if err != nil {
		return Series{}, err
	}
	var data struct {
		Prices [][]float64 `json:"prices"`
	}
	if err := json.Unmarshal(result.Body, &data); err != nil {
		return Series{}, err
	}
	points := make([]Point, 0, len(data.Prices))
	for _, row := range data.Prices {
		if len(row) < 2 || !validPrice(row[1]) {
			continue
		}
		points = append(points, Point{Time: time.UnixMilli(int64(row[0])).UTC(), Value: row[1]})
	}
	series := NewSeries(points)
	if len(series.Points) == 0 {
		return Series{}, errors.New("no usable market_chart prices")
	}
	return series, nil
}
