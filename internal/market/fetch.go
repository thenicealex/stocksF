package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Public, zero-auth endpoints. Every request goes through the proxy-aware
// client built by BuildTransport; the provider chain in providers.go adds
// host fallbacks, retries and per-provider diagnostics.
const maxResponseSize = 4 << 20 // 4 MiB; the largest observed chart is ~130 KiB

// Fetcher obtains one instrument's quote plus its history. Injecting it
// keeps the engine testable without network access.
type Fetcher interface {
	Fetch(ctx context.Context, symbol string) (Quote, error)
}

// HTTPFetcher is the backward-compatible facade over the provider chain.
// It keeps the original Client/Now injection points used by the unit
// tests (and by SearchSymbols) while all live traffic now goes through the
// multi-provider chain with proxy support, browser headers and retries.
type HTTPFetcher struct {
	Client *http.Client
	Now    func() time.Time

	mu    sync.Mutex
	chain *Chain
}

// NewHTTPFetcher builds a fetcher with a conservative default client.
// A nil client gets the system-proxy-aware default client: a GUI-launched
// app has no HTTP_PROXY environment, so this is the fix for Yahoo's 403.
func NewHTTPFetcher(client *http.Client) *HTTPFetcher {
	return &HTTPFetcher{Client: client, Now: time.Now, chain: NewChain(client)}
}

func (f *HTTPFetcher) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return DefaultHTTPClient()
}

func (f *HTTPFetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *HTTPFetcher) getChain() *Chain {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.chain == nil {
		f.chain = NewChain(f.client())
	}
	return f.chain
}

// Fetch delegates to the ordered provider chain, passing the injected clock
// so time-dependent tests stay deterministic.
func (f *HTTPFetcher) Fetch(ctx context.Context, symbol string) (Quote, error) {
	q, _, err := f.getChain().FetchAt(ctx, symbol, f.now())
	return q, err
}

// Typed upstream failure classes so the engine and retry loops inspect
// structured errors via errors.Is instead of fragile substring heuristics.
var (
	ErrRateLimited = errors.New("rate limited")
	ErrGeoBlocked  = errors.New("geo blocked")
)

// statusError keeps the HTTP status, the (bounded) body and Retry-After so
// callers can both surface Yahoo's own error description and back off.
type statusError struct {
	Code       int
	Body       string
	RetryAfter string
}

func (e *statusError) Is(target error) bool {
	switch target {
	case ErrRateLimited:
		return e.Code == http.StatusTooManyRequests
	case ErrGeoBlocked:
		return e.Code == http.StatusForbidden || e.Code == http.StatusUnavailableForLegalReasons
	default:
		return false
	}
}

func (e *statusError) Error() string {
	msg := fmt.Sprintf("HTTP %d", e.Code)
	if e.Code == http.StatusTooManyRequests {
		msg += " rate limited (429)"
	}
	if e.Code == http.StatusUnavailableForLegalReasons {
		msg += " restricted location (451)"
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
			se.Code == http.StatusForbidden ||
			se.Code == http.StatusUnauthorized ||
			se.Code == http.StatusUnavailableForLegalReasons ||
			se.Code >= 500
	}
	var blocked *htmlBlockError
	if errors.As(err, &blocked) {
		return true // another host / proxy attempt may return real data
	}
	return true // transport failure, e.g. connection reset by peer
}

// get and getWithRetry keep the original helper shape (SearchSymbols and a
// few tests use them) while sharing the new bounded, header-rich client.
func (f *HTTPFetcher) get(ctx context.Context, rawURL string) ([]byte, error) {
	r, err := getResult(ctx, f.client(), rawURL, true)
	return r.Body, err
}

func (f *HTTPFetcher) getWithRetry(ctx context.Context, urls []string) ([]byte, error) {
	r, err := fetchWithRetry(ctx, f.client(), urls, true, 2,
		[]time.Duration{350 * time.Millisecond}, nil)
	return r.Body, err
}

const (
	maxRange1DPoints = 240
	maxRange1DWindow = 26 * time.Hour
)

// trimLiveRange1D bounds the live 1D history series by sliding time window and
// maximum point count so multi-day WebSocket sessions never grow memory or
// quotes.json unboundedly.
func trimLiveRange1D(s Series, now time.Time) Series {
	if len(s.Points) == 0 {
		return s
	}
	cutoff := now.Add(-maxRange1DWindow)
	start := 0
	for start < len(s.Points)-2 && s.Points[start].Time.Before(cutoff) {
		start++
	}
	pts := s.Points[start:]
	if len(pts) > maxRange1DPoints {
		pts = pts[len(pts)-maxRange1DPoints:]
	}
	if start == 0 && len(pts) == len(s.Points) {
		return s
	}
	return NewSeries(append([]Point(nil), pts...))
}

// withLiveTick ends the series at "now". Yahoo's 24h instruments (forex,
// futures) return an in-progress final candle whose close is already the
// live price; updating it avoids a duplicate point one minute later.
func withLiveTick(series Series, price float64, now time.Time) Series {
	if len(series.Points) == 0 {
		return NewSeries([]Point{{Time: now, Value: price}})
	}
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
//
// A range is only usable when it spans at least two distinct timestamps.
// Yahoo can return a single in-progress candle, and fiat feeds are daily;
// an empty "17:58 → 17:58" range must never reach the UI. When a window
// is degenerate we widen it to the last n real samples (or the whole
// series). If there is genuinely only one observation we leave a
// single-point series: the UI renders "No history for this range" rather
// than us inventing a curve.
func buildQuote(symbol string, price, reference float64, series Series, now time.Time) Quote {
	series = distinctTimes(series)
	total := len(series.Points)
	ytdStart := time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, now.Location())
	day := rangeFor(series.Since(now.Add(-24*time.Hour)), series, 24)
	week := rangeFor(series.Since(now.Add(-7*24*time.Hour)), series, 168)
	month := rangeFor(series.Since(now.Add(-30*24*time.Hour)), series, min(720, max(total, 1)))
	threeMonths := rangeFor(series.Since(now.AddDate(0, -3, 0)), series, total)
	year := rangeFor(series.Since(now.AddDate(-1, 0, 0)), series, total)
	ytd := rangeFor(series.Since(ytdStart), series, total)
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
			Range1D:  day,
			Range1W:  week,
			Range1M:  month,
			Range3M:  threeMonths,
			Range1Y:  year,
			RangeYTD: ytd,
		},
		Updated:        now,
		Session:        SessionRegular,
		ReferencePrice: reference,
		OpenPrice:      open,
	}
}

// distinctTimes keeps the last observation for any repeated timestamp.
// Live ticks occasionally land on exactly the last candle's timestamp.
func distinctTimes(series Series) Series {
	if len(series.Points) < 2 {
		return series
	}
	points := make([]Point, 0, len(series.Points))
	for i, p := range series.Points {
		if i > 0 && p.Time.Equal(series.Points[i-1].Time) {
			points[len(points)-1] = p
			continue
		}
		points = append(points, p)
	}
	return NewSeries(points)
}

func rangeFor(candidate, full Series, lastN int) Series {
	if nonDegenerate(candidate) {
		return candidate
	}
	if r := full.Last(lastN); nonDegenerate(r) {
		return r
	}
	if nonDegenerate(full) {
		return full
	}
	if len(candidate.Points) > 0 {
		return candidate
	}
	return full.Last(1)
}

func nonDegenerate(s Series) bool {
	if len(s.Points) < 2 {
		return false
	}
	return !s.Points[0].Time.Equal(s.Points[len(s.Points)-1].Time)
}

// DemoQuote produces deterministic offline sample data. It is ONLY a test
// helper now: the engine's display path serves the disk cache or an empty
// state and never calls DemoQuote.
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

	points := make([]Point, 0, 340+720)
	seed := 0.0
	for i, b := range []byte(symbol) {
		seed += float64(b) / float64(i+3)
	}
	// Daily observations from -370d up to -31d give 3M, 1Y and YTD realistic
	// multi-month history before the final 30 days of hourly samples.
	for d := 370; d >= 31; d-- {
		t := now.Add(-time.Duration(d) * 24 * time.Hour)
		idx := float64(370 - d)
		wave := math.Sin(idx/17+seed)*0.045 + math.Sin(idx/53+seed*1.7)*0.03
		trend := 0.88 + wave + idx/370*0.085
		points = append(points, Point{Time: t, Value: base * trend})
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
