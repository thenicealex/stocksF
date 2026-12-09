package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Public, zero-auth endpoints. Yahoo sometimes geo-blocks a host for a few
// seconds and api.binance.com is unreachable from some regions, so each
// family has a verified fallback host and getWithRetry walks the chain.
var (
	yahooChartHosts = []string{
		"https://query1.finance.yahoo.com/v8/finance/chart/",
		"https://query2.finance.yahoo.com/v8/finance/chart/",
	}
	binanceKlineHosts = []string{
		"https://data-api.binance.vision/api/v3/klines",
		"https://api.binance.com/api/v3/klines",
	}
)

const maxResponseSize = 4 << 20 // 4 MiB; the largest observed chart is ~130 KiB

// Fetcher obtains one instrument's quote plus its history. Injecting it
// keeps the engine testable without network access.
type Fetcher interface {
	Fetch(ctx context.Context, symbol string) (Quote, error)
}

// HTTPFetcher uses Yahoo Finance v8 chart for stocks, indices, commodities
// and forex, and Binance klines for crypto. Both need no key or cookie.
type HTTPFetcher struct {
	Client *http.Client
	Now    func() time.Time
}

// NewHTTPFetcher builds a fetcher with a conservative default client.
func NewHTTPFetcher(client *http.Client) *HTTPFetcher {
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	return &HTTPFetcher{Client: client, Now: time.Now}
}

func (f *HTTPFetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// Fetch picks the right feed for the symbol's asset class.
func (f *HTTPFetcher) Fetch(ctx context.Context, symbol string) (Quote, error) {
	now := f.now()
	if strings.HasSuffix(symbol, "USDT") {
		return f.fetchBinance(ctx, symbol, now)
	}
	return f.fetchYahoo(ctx, symbol, now)
}

// statusError keeps the HTTP status, the (bounded) body and Retry-After so
// callers can both surface Yahoo's own error description and back off.
type statusError struct {
	Code       int
	Body       string
	RetryAfter string
}

func (e *statusError) Error() string {
	msg := fmt.Sprintf("HTTP %d", e.Code)
	if e.Code == http.StatusTooManyRequests {
		msg += " rate limited (429)"
	}
	if e.RetryAfter != "" {
		msg += " retry after " + e.RetryAfter + "s"
	}
	if desc := errorDescription(e.Body); desc != "" {
		msg += ": " + desc
	}
	return msg
}

// errorDescription pulls chart.error.description out of a Yahoo error body.
func errorDescription(body string) string {
	var v struct {
		Chart struct {
			Error *struct {
				Description string `json:"description"`
			} `json:"error"`
		} `json:"chart"`
	}
	if json.Unmarshal([]byte(body), &v) != nil || v.Chart.Error == nil {
		return ""
	}
	s := strings.TrimSpace(v.Chart.Error.Description)
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var se *statusError
	if errors.As(err, &se) {
		return se.Code == http.StatusTooManyRequests ||
			se.Code == http.StatusForbidden || se.Code >= 500
	}
	return true // transport failure, e.g. connection reset by peer
}

func (f *HTTPFetcher) get(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// Yahoo answers 429 to the default Go/curl User-Agent.
	req.Header.Set("User-Agent", "stocksF/0.1 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/605.1.15")
	req.Header.Set("Accept", "application/json")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// Read the bounded body before checking the status: Yahoo's 4xx bodies
	// carry a useful chart.error.description.
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{
			Code:       resp.StatusCode,
			Body:       string(body),
			RetryAfter: resp.Header.Get("Retry-After"),
		}
	}
	return body, nil
}

// getWithRetry walks the host chain, then once more after a short backoff.
// A transient 403/429/5xx or a connection reset must not drop a cached
// quote straight to demo data.
func (f *HTTPFetcher) getWithRetry(ctx context.Context, urls []string) ([]byte, error) {
	var last error
	for attempt := range 2 {
		for i, u := range urls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if attempt > 0 && i == 0 {
				select {
				case <-time.After(350 * time.Millisecond):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			body, err := f.get(ctx, u)
			if err == nil {
				return body, nil
			}
			last = err
			if !retryable(err) {
				return nil, err
			}
		}
	}
	if last == nil {
		last = errors.New("no endpoint configured")
	}
	return nil, last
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

func (f *HTTPFetcher) fetchYahoo(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	const suffix = "?range=1mo&interval=1h&includePrePost=false&events=div%2Csplits"
	urls := make([]string, 0, len(yahooChartHosts))
	for _, host := range yahooChartHosts {
		urls = append(urls, host+url.PathEscape(symbol)+suffix)
	}
	body, err := f.getWithRetry(ctx, urls)
	if err != nil {
		return Quote{}, err
	}
	var data yahooResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return Quote{}, fmt.Errorf("decode chart: %w", err)
	}
	if data.Chart.Error != nil {
		return Quote{}, fmt.Errorf("%s: %s", data.Chart.Error.Code, data.Chart.Error.Description)
	}
	if len(data.Chart.Result) == 0 {
		return Quote{}, fmt.Errorf("empty chart result")
	}
	r := data.Chart.Result[0]
	if len(r.Indicators.Quote) == 0 {
		return Quote{}, fmt.Errorf("no quote series")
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
		return Quote{}, fmt.Errorf("no usable closes")
	}

	price := r.Meta.RegularMarketPrice
	if !validPrice(price) {
		price = series.Points[len(series.Points)-1].Value
	}
	series = withLiveTick(series, price, now)

	// Yahoo's chartPreviousClose is the close *before the whole 1-month
	// window*, which produces the wrong sign for a daily change. The
	// previous session's close is the right reference; a 24h look-back is
	// the last resort (and matches the crypto feed's semantics).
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

func (f *HTTPFetcher) fetchBinance(ctx context.Context, symbol string, now time.Time) (Quote, error) {
	q := url.Values{}
	q.Set("symbol", symbol)
	q.Set("interval", "1h")
	q.Set("limit", "720") // 30 days of hourly candles covers 1D/1W/1M
	urls := make([]string, 0, len(binanceKlineHosts))
	for _, host := range binanceKlineHosts {
		urls = append(urls, host+"?"+q.Encode())
	}
	body, err := f.getWithRetry(ctx, urls)
	if err != nil {
		return Quote{}, err
	}
	var rows [][]json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return Quote{}, fmt.Errorf("decode klines: %w", err)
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
		return Quote{}, fmt.Errorf("no usable klines")
	}
	price := series.Points[len(series.Points)-1].Value
	series = withLiveTick(series, price, now)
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

// withLiveTick ends the series at "now". Yahoo's 24h instruments (forex,
// futures) return an in-progress final candle whose close is already the
// live price; updating it avoids a duplicate point one minute later.
func withLiveTick(series Series, price float64, now time.Time) Series {
	last := series.Points[len(series.Points)-1]
	age := now.Sub(last.Time)
	sameTick := price > 0 && math.Abs(last.Value-price)/price < 0.001
	if age >= -90*time.Minute && age < 90*time.Minute && sameTick {
		points := append([]Point(nil), series.Points...)
		points[len(points)-1] = Point{Time: now, Value: price}
		return NewSeries(points)
	}
	return NewSeries(append(append([]Point(nil), series.Points...), Point{Time: now, Value: price}))
}

// buildQuote turns one normalized series into all three chart ranges and a
// sparkline. It is shared by every feed so the UI sees identical shapes.
func buildQuote(symbol string, price, reference float64, series Series, now time.Time) Quote {
	day := series.Since(now.Add(-24 * time.Hour))
	if len(day.Points) < 2 {
		day = series.Last(24)
	}
	week := series.Since(now.Add(-7 * 24 * time.Hour))
	if len(week.Points) < 2 {
		week = series.Last(168)
	}
	month := series.Since(now.Add(-30 * 24 * time.Hour))
	if len(month.Points) < 2 {
		month = series
	}
	change := price - reference
	pct := 0.0
	if reference > 0 {
		pct = change / reference * 100
	}
	open := price
	if len(day.Points) > 0 {
		open = day.Points[0].Value
	}
	return Quote{
		Symbol:    symbol,
		Name:      DisplayName(symbol),
		Category:  Classify(symbol),
		Price:     price,
		Change:    change,
		ChangePct: pct,
		Currency:  Currency(symbol),
		Sparkline: day.Downsample(32),
		History: map[string]Series{
			Range1D: day,
			Range1W: week,
			Range1M: month,
		},
		Updated:        now,
		Session:        SessionRegular,
		ReferencePrice: reference,
		OpenPrice:      open,
	}
}

// DemoQuote produces deterministic offline sample data. It is only used
// when no live feed answered and no cached quote exists; the UI marks the
// result as offline so it is never mistaken for a real price.
func DemoQuote(symbol string, now time.Time) Quote {
	base := map[string]float64{
		"AAPL": 232.5, "NVDA": 141.2, "MSFT": 428.7, "TSLA": 248.1,
		"^GSPC": 6052.3, "^DJI": 44210.0, "^IXIC": 19780.0, "^HSI": 19860.0,
		"GC=F": 2668.4, "CL=F": 71.25, "SI=F": 31.4,
		"USDCNY=X": 7.18, "USDHKD=X": 7.79, "USDJPY=X": 152.4,
		"EURUSD=X": 1.052, "GBPUSD=X": 1.268,
		"BTCUSDT": 96840.0, "ETHUSDT": 3382.0, "USDT": 1,
	}[symbol]
	if base == 0 {
		h := fnv.New32a()
		_, _ = h.Write([]byte(symbol))
		base = 40 + float64(h.Sum32()%9000)/10
	}

	points := make([]Point, 0, 720)
	seed := 0.0
	for i, b := range []byte(symbol) {
		seed += float64(b) / float64(i+3)
	}
	for i := 0; i < 720; i++ {
		t := now.Add(-time.Duration(719-i) * time.Hour)
		wave := math.Sin(float64(i)/23+seed)*0.018 +
			math.Sin(float64(i)/97+seed*2)*0.011 +
			math.Sin(float64(i)/7+seed)*0.004
		trend := 1 + wave + float64(i-719)/719*0.035
		points = append(points, Point{Time: t, Value: base * trend})
	}
	series := NewSeries(points)
	price := series.Points[len(series.Points)-1].Value
	// Use the 24h look-back, not the 30-day first sample, so the demo
	// change badge means the same thing as a live quote's.
	reference := price
	if day := series.Since(now.Add(-24 * time.Hour)); len(day.Points) > 0 {
		reference = day.Points[0].Value
	}
	q := buildQuote(symbol, price, reference, series, now)
	q.Session = SessionClosed // sample data has no real session
	q.Exchange = "Offline sample"
	q.Stale = true
	q.Err = "offline sample data"
	return q
}
