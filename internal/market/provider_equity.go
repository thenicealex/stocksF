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
	"time"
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
	client := p.client
	if p.crumbs != nil && p.crumbs.Enabled() {
		if c := p.crumbs.Client(); c != nil {
			client = c
		}
	}
	crumb := p.crumbs.Cached()
	result, err := fetchWithRetry(ctx, client, yahooChartURLs(symbol, crumb), true,
		3, providerBackoffs, rejectHTMLResult)
	if err != nil && p.crumbs.Enabled() && crumbTriggered(err) {
		if crumb != "" {
			p.crumbs.Invalidate(crumb)
		}
		// Never block the chain: a failed bootstrap just leaves the crumb
		// empty and the next provider is tried immediately.
		if c, cerr := p.crumbs.Ensure(ctx); cerr == nil && c != "" && c != crumb {
			crumb = c
			if cc := p.crumbs.Client(); cc != nil {
				client = cc
			}
			result, err = fetchWithRetry(ctx, client, yahooChartURLs(symbol, c), true,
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
		if dailyRes, dErr := fetchWithRetry(subCtx, client,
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
