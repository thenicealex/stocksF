package market

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClassificationAndCatalog(t *testing.T) {
	cases := []struct {
		symbol, currency string
		category         Category
	}{
		{"AAPL", "USD", CategoryStocks},
		{"^GSPC", "USD", CategoryIndices},
		{"^HSI", "HKD", CategoryIndices},
		{"GC=F", "USD", CategoryCommodities},
		{"USDCNY=X", "CNY", CategoryForex},
		{"BTCUSDT", "USDT", CategoryCrypto},
		{"EURJPY=X", "JPY", CategoryForex},
	}
	for _, tc := range cases {
		if got := Classify(tc.symbol); got != tc.category {
			t.Errorf("Classify(%q) = %q, want %q", tc.symbol, got, tc.category)
		}
		if got := Currency(tc.symbol); got != tc.currency {
			t.Errorf("Currency(%q) = %q, want %q", tc.symbol, got, tc.currency)
		}
	}
	if DisplayName("AAPL") != "Apple Inc." || DisplayName("ZZZZ") != "ZZZZ" {
		t.Fatal("DisplayName lookup failed")
	}
	if len(Categories()) != 5 || len(ConvertibleCurrencies()) != 14 {
		t.Fatal("unexpected category/currency list")
	}
}

func TestNormalizeSymbol(t *testing.T) {
	cases := map[string]string{
		" aapl ": "AAPL", "btc": "BTCUSDT", "spx": "^GSPC",
		"gold": "GC=F", "USD/CNY": "USDCNY=X", "^hsi": "^HSI",
		" msft ": "MSFT", "": "",
	}
	for in, want := range cases {
		if got := NormalizeSymbol(in); got != want {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSeriesNormalization(t *testing.T) {
	now := time.Now()
	s := NewSeries([]Point{
		{now.Add(-2 * time.Hour), 12},
		{now.Add(-3 * time.Hour), math.NaN()},
		{now, 8},
		{now.Add(-time.Hour), -4},
	})
	if len(s.Points) != 2 {
		t.Fatalf("non-finite and non-positive samples should be dropped, got %d", len(s.Points))
	}
	if !s.Points[0].Time.Equal(now.Add(-2*time.Hour)) || s.Min != 8 || s.Max != 12 {
		t.Fatalf("series not sorted/bounded: %+v", s)
	}
	if got := s.Downsample(2); len(got) != 2 || got[0] != 12 || got[1] != 8 {
		t.Fatalf("Downsample = %v", got)
	}
	if got := s.Last(1); len(got.Points) != 1 || got.Points[0].Value != 8 {
		t.Fatalf("Last = %+v", got)
	}
	if got := s.Since(now.Add(-30 * time.Minute)); len(got.Points) != 1 {
		t.Fatalf("Since = %+v", got)
	}
	flat := NewSeries([]Point{{now, 5}, {now.Add(time.Hour), 5}})
	if flat.Min >= flat.Max {
		t.Fatal("flat series must get padding so charts stay finite")
	}
}

func TestSnapshotCloneIsDeep(t *testing.T) {
	q := Quote{
		Symbol:    "AAPL",
		Sparkline: []float64{1, 2},
		History:   map[string]Series{Range1D: NewSeries([]Point{{Time: time.Now(), Value: 1}})},
	}
	s := Snapshot{
		Quotes:   []Quote{q},
		BySymbol: map[string]Quote{"AAPL": q},
	}
	c := s.Clone()
	c.Quotes[0].Sparkline[0] = 99
	c.BySymbol["AAPL"] = Quote{Symbol: "MUTATED"}
	if s.Quotes[0].Sparkline[0] != 1 || s.BySymbol["AAPL"].Symbol != "AAPL" {
		t.Fatal("Clone shares mutable state with the original")
	}
}

func fxSnapshot() Snapshot {
	return Snapshot{BySymbol: map[string]Quote{
		"USDCNY=X": {Price: 7.2},  // 7.2 CNY per USD
		"EURUSD=X": {Price: 1.10}, // 1.10 USD per EUR
		"USDJPY=X": {Price: 150},  // 150 JPY per USD
		"BTCUSDT":  {Price: 90000},
		"ETHUSDT":  {Price: 3000},
	}}
}

func TestConvertBidirectionalAndCross(t *testing.T) {
	s := fxSnapshot()
	if r, err := Rate(s, "USD", "CNY"); err != nil || math.Abs(r-7.2) > 1e-9 {
		t.Fatalf("USD->CNY rate = %v, %v", r, err)
	}
	if r, err := Rate(s, "CNY", "USD"); err != nil || math.Abs(r-1/7.2) > 1e-9 {
		t.Fatalf("CNY->USD rate = %v, %v", r, err)
	}
	got, err := Convert(s, 100, "USD", "CNY")
	if err != nil || math.Abs(got-720) > 1e-9 {
		t.Fatalf("100 USD = %v CNY, err %v", got, err)
	}
	back, err := Convert(s, got, "CNY", "USD")
	if err != nil || math.Abs(back-100) > 1e-9 {
		t.Fatalf("round trip = %v, err %v", back, err)
	}
	// Cross rate via USD: EUR -> JPY
	jpy, err := Convert(s, 1, "EUR", "JPY")
	if err != nil || math.Abs(jpy-165) > 1e-9 {
		t.Fatalf("1 EUR = %v JPY, err %v", jpy, err)
	}
	btc, err := Convert(s, 1, "BTC", "USDT")
	if err != nil || math.Abs(btc-90000) > 1e-9 {
		t.Fatalf("1 BTC = %v USDT, err %v", btc, err)
	}
	if _, err := Convert(s, math.NaN(), "USD", "CNY"); err == nil {
		t.Fatal("NaN amount must be rejected")
	}
	if _, err := Convert(s, 1, "USD", "XXX"); err == nil {
		t.Fatal("unknown currency must be reported")
	}
}

// fakeFetcher is deterministic and can fail on demand.
type fakeFetcher struct {
	mu       sync.Mutex
	fail     map[string]bool
	delay    time.Duration
	calls    int
	maxInUse int
	inUse    int
}

func (f *fakeFetcher) Fetch(ctx context.Context, symbol string) (Quote, error) {
	f.mu.Lock()
	f.calls++
	f.inUse++
	if f.inUse > f.maxInUse {
		f.maxInUse = f.inUse
	}
	failed := f.fail[symbol]
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inUse--
		f.mu.Unlock()
	}()
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return Quote{}, ctx.Err()
		}
	}
	if failed {
		return Quote{}, errors.New("HTTP 429 rate limited")
	}
	now := time.Now()
	q := buildQuote(symbol, 100, 90, NewSeries([]Point{
		{now.Add(-2 * time.Hour), 95}, {now.Add(-time.Hour), 98}, {now, 100},
	}), now)
	return q, nil
}

func TestEngineConcurrentRefreshAndSubscribe(t *testing.T) {
	f := &fakeFetcher{delay: 10 * time.Millisecond, fail: map[string]bool{}}
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(f)
	e.SetSymbols([]string{"AAPL", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"})

	var mu sync.Mutex
	var published Snapshot
	e.Subscribe(func(s Snapshot) {
		mu.Lock()
		published = s
		mu.Unlock()
	})
	e.Refresh(context.Background())

	s := e.Snapshot()
	if len(s.Quotes) != 5 {
		t.Fatalf("want 5 watchlist quotes, got %d", len(s.Quotes))
	}
	for i, want := range []string{"AAPL", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"} {
		if s.Quotes[i].Symbol != want {
			t.Fatalf("quote %d = %q, want %q", i, s.Quotes[i].Symbol, want)
		}
	}
	// Converter rate symbols are fetched even when not on the watchlist.
	if _, ok := s.BySymbol["EURUSD=X"]; !ok {
		t.Fatal("expected EURUSD=X rate quote in memory")
	}
	if len(s.BySymbol) < 10 {
		t.Fatalf("expected watchlist + rate symbols, got %d", len(s.BySymbol))
	}
	if s.Quotes[0].Price != 100 || math.Abs(s.Quotes[0].ChangePct-11.111111) > 0.001 {
		t.Fatalf("unexpected quote: %+v", s.Quotes[0])
	}
	if _, ok := s.Quotes[0].History[Range1M]; !ok {
		t.Fatal("missing 1M history")
	}
	mu.Lock()
	gotPub := published
	mu.Unlock()
	if len(gotPub.Quotes) != 5 {
		t.Fatal("subscriber did not receive the snapshot")
	}
	f.mu.Lock()
	inUse, calls := f.maxInUse, f.calls
	f.mu.Unlock()
	if inUse < 2 {
		t.Fatalf("fetches did not overlap (max concurrent %d)", inUse)
	}
	if inUse > maxConcurrentFetches || calls != len(s.BySymbol) {
		t.Fatalf("concurrency %d / calls %d out of range", inUse, calls)
	}
}

func TestEngineKeepsStaleQuotesOnFailure(t *testing.T) {
	f := &fakeFetcher{fail: map[string]bool{}}
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(f)
	e.SetSymbols([]string{"AAPL"})
	e.Refresh(context.Background())
	first := e.Snapshot()
	if first.Offline || first.Errors != 0 {
		t.Fatalf("first refresh should be healthy: %+v", first)
	}

	f.mu.Lock()
	f.fail = map[string]bool{"AAPL": true}
	f.mu.Unlock()
	e.Refresh(context.Background())
	second := e.Snapshot()
	if second.Errors == 0 {
		t.Fatal("expected an error count")
	}
	q := second.Quotes[0]
	if !q.Stale || q.Price != first.Quotes[0].Price || !strings.Contains(q.Err, "429") {
		t.Fatalf("failed refresh should serve the cached price as stale: %+v", q)
	}
	if _, err := Convert(second, 1, "USD", "CNY"); err != nil {
		t.Fatalf("converter broke after a partial failure: %v", err)
	}
}

func TestEngineOfflineDemoNeverPanics(t *testing.T) {
	// v0.3: fabricating sine-wave demo quotes on the display path is gone.
	// With no cache and no live feed, Quotes must be empty so the UI shows
	// its empty/error state, and every failure is diagnosable.
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(alwaysFail{})
	e.SetSymbols([]string{"AAPL", "BTCUSDT"})
	e.Refresh(context.Background())
	s := e.Snapshot()
	if !s.Offline || len(s.Quotes) != 0 || len(s.BySymbol) != 0 {
		t.Fatalf("expected an honest empty offline snapshot: %+v", s)
	}
	if s.Errors == 0 || len(s.Diagnostics) == 0 {
		t.Fatalf("failures must be reported: %+v", s)
	}
	for _, d := range s.Diagnostics {
		if d.Symbol == "" || d.Reason == "" || d.At.IsZero() {
			t.Fatalf("incomplete diagnostic: %+v", d)
		}
	}
	if _, err := Convert(s, 10, "USD", "BTC"); err == nil {
		t.Fatal("converter must not invent rates without real quotes")
	}
}

type alwaysFail struct{}

func (alwaysFail) Fetch(context.Context, string) (Quote, error) {
	return Quote{}, fmt.Errorf("network unreachable")
}

// roundTripFunc lets the HTTP fetchers be tested against JSON fixtures
// without touching the network.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func jsonResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{},
	}
}

func TestHTTPFetcherYahooParsing(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	ts := []int64{now.Add(-3 * time.Hour).Unix(), now.Add(-2 * time.Hour).Unix(), now.Add(-time.Hour).Unix()}
	body := fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"^GSPC","regularMarketPrice":6100,"chartPreviousClose":6000,"currency":"USD"},"timestamp":[%d,%d,%d],"indicators":{"quote":[{"close":[6000,null,6050]}]}}],"error":null}}`,
		ts[0], ts[1], ts[2])
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.String(), "query1.finance.yahoo.com") {
			t.Errorf("unexpected URL %s", r.URL)
		}
		if !strings.Contains(r.URL.String(), "%5EGSPC") {
			t.Errorf("symbol not escaped: %s", r.URL)
		}
		return jsonResponse(body), nil
	})}
	f := NewHTTPFetcher(client)
	f.Now = func() time.Time { return now }
	q, err := f.Fetch(context.Background(), "^GSPC")
	if err != nil {
		t.Fatal(err)
	}
	if q.Price != 6100 || math.Abs(q.ChangePct-1.666666) > 0.001 || q.Currency != "USD" {
		t.Fatalf("yahoo quote = %+v", q)
	}
	if len(q.History[Range1D].Points) < 3 || len(q.Sparkline) < 3 {
		t.Fatalf("missing chart data: %+v", q.History[Range1D])
	}
}

func TestHTTPFetcherBinanceParsingAndRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	body := `[[1733731200000,"95000","96000","94000","95500","10"],[1733734800000,"95500","97500","95000","97000","12"]]`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Host, "binance") || !strings.Contains(r.URL.String(), "BTCUSDT") {
			t.Errorf("unexpected URL %s", r.URL)
		}
		return jsonResponse(body), nil
	})}
	f := NewHTTPFetcher(client)
	f.Now = func() time.Time { return now }
	q, err := f.Fetch(context.Background(), "BTCUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if q.Price != 97000 || q.Category != CategoryCrypto {
		t.Fatalf("binance quote = %+v", q)
	}

	limited := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests,
			Body: io.NopCloser(strings.NewReader("")), Header: http.Header{"Retry-After": []string{"5"}}}, nil
	})}
	f2 := NewHTTPFetcher(limited)
	_, err = f2.Fetch(context.Background(), "AAPL")
	if err == nil || !isRateLimit(err) || !strings.Contains(err.Error(), "5s") {
		t.Fatalf("rate limit not reported: %v", err)
	}
}

func TestDemoQuoteDeterministic(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	a, b := DemoQuote("AAPL", now), DemoQuote("AAPL", now)
	if !a.Stale || a.Price != b.Price || a.Price <= 0 || len(a.Sparkline) == 0 {
		t.Fatalf("demo quote not deterministic/useful: %+v", a)
	}
	if _, ok := a.History[Range1W]; !ok {
		t.Fatal("demo quote missing weekly history")
	}
}

func TestYahooUsesPreviousSessionClose(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	ts := []int64{now.Add(-3 * time.Hour).Unix(), now.Add(-2 * time.Hour).Unix(), now.Add(-time.Hour).Unix()}
	// chartPreviousClose is the close before the 1-month window; using it
	// would flip a +0.48% day into -1.62%. previousClose is the right one.
	body := fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"^GSPC","regularMarketPrice":7257.08,"chartPreviousClose":7376.86,"previousClose":7222.54,"currency":"USD"},"timestamp":[%d,%d,%d],"indicators":{"quote":[{"close":[7220,7230,7240]}]}}],"error":null}}`,
		ts[0], ts[1], ts[2])
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(body), nil
	})}
	f := NewHTTPFetcher(client)
	f.Now = func() time.Time { return now }
	q, err := f.Fetch(context.Background(), "^GSPC")
	if err != nil {
		t.Fatal(err)
	}
	want := (7257.08 - 7222.54) / 7222.54 * 100
	if math.Abs(q.ChangePct-want) > 0.001 || q.ChangePct <= 0 {
		t.Fatalf("daily change = %+.4f%%, want %+.4f%%", q.ChangePct, want)
	}
}

func TestGetWithRetryFallsBackToSecondHost(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	ts := now.Add(-time.Hour).Unix()
	good := fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"AAPL","regularMarketPrice":354.05,"previousClose":349.46,"currency":"USD"},"timestamp":[%d],"indicators":{"quote":[{"close":[350]}]}}],"error":null}}`, ts)
	var mu sync.Mutex
	var hosts []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		hosts = append(hosts, r.URL.Host)
		mu.Unlock()
		if strings.Contains(r.URL.Host, "query1") {
			return &http.Response{StatusCode: http.StatusForbidden,
				Body: io.NopCloser(strings.NewReader("geo block")), Header: http.Header{}}, nil
		}
		return jsonResponse(good), nil
	})}
	f := NewHTTPFetcher(client)
	f.Now = func() time.Time { return now }
	q, err := f.Fetch(context.Background(), "AAPL")
	if err != nil {
		t.Fatalf("transient 403 should fall back to the second host: %v", err)
	}
	if q.Price != 354.05 {
		t.Fatalf("price = %v", q.Price)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hosts) < 2 || !strings.Contains(hosts[0], "query1") || !strings.Contains(hosts[1], "query2") {
		t.Fatalf("expected query1 then query2, got %v", hosts)
	}
}

func TestStatusErrorSurfacesYahooDescription(t *testing.T) {
	e := &statusError{Code: 404, Body: `{"chart":{"result":null,"error":{"code":"Not Found","description":"No data found, symbol may be delisted"}}}`}
	if !strings.Contains(e.Error(), "No data found") || retryable(e) {
		t.Fatalf("statusError = %q", e.Error())
	}
	if retryable(&statusError{Code: 400}) {
		t.Fatal("a 400 must not be retried")
	}
	if retryable(context.Canceled) {
		t.Fatal("cancellation must not be retried")
	}
}

func TestWithLiveTickAvoidsDuplicateInProgressCandle(t *testing.T) {
	now := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	recent := NewSeries([]Point{
		{Time: now.Add(-3 * time.Hour), Value: 100},
		{Time: now.Add(-10 * time.Minute), Value: 101},
	})
	got := withLiveTick(recent, 101.0001, now)
	if len(got.Points) != 2 || got.Points[1].Value != 101.0001 {
		t.Fatalf("in-progress candle should be updated, not duplicated: %+v", got.Points)
	}
	old := NewSeries([]Point{
		{Time: now.Add(-12 * time.Hour), Value: 100},
		{Time: now.Add(-11 * time.Hour), Value: 101},
	})
	got2 := withLiveTick(old, 102, now)
	if len(got2.Points) != 3 || got2.Points[2].Value != 102 {
		t.Fatalf("stale series should get a new live tick: %+v", got2.Points)
	}
}

// TestLiveEndpoints is an opt-in smoke test against the real public feeds.
// It is skipped by default so the unit suite never depends on the network.
func TestLiveEndpoints(t *testing.T) {
	if os.Getenv("STOCKSF_LIVE") == "" {
		t.Skip("set STOCKSF_LIVE=1 to probe the live feeds")
	}
	f := NewHTTPFetcher(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, sym := range []string{"AAPL", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"} {
		q, err := f.Fetch(ctx, sym)
		if err != nil {
			t.Errorf("%s: %v", sym, err)
			continue
		}
		if q.Price <= 0 || len(q.Sparkline) < 2 || len(q.History[Range1D].Points) < 2 {
			t.Errorf("%s: incomplete quote %+v", sym, q)
			continue
		}
		t.Logf("%-9s %-12s %12.4f %+7.3f%%  %d spark points, 1D/1W/1M %d/%d/%d",
			sym, q.Currency, q.Price, q.ChangePct, len(q.Sparkline),
			len(q.History[Range1D].Points), len(q.History[Range1W].Points), len(q.History[Range1M].Points))
	}
}

func TestSessionFromPeriods(t *testing.T) {
	base := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC).Unix()
	p := TradingPeriods{
		Pre:     TradingPeriod{Start: base, End: base + 3600},
		Regular: TradingPeriod{Start: base + 3600, End: base + 3600*7},
		Post:    TradingPeriod{Start: base + 3600*7, End: base + 3600*11},
	}
	cases := []struct {
		at   int64
		want Session
	}{
		{base + 60, SessionPre},
		{base + 3600 + 60, SessionRegular},
		{base + 3600*7 + 60, SessionAfter},
		{base + 3600*12, SessionClosed},
		{base - 3600, SessionClosed},
	}
	for _, tc := range cases {
		got := SessionFromPeriods(time.Unix(tc.at, 0), p)
		if got != tc.want {
			t.Errorf("at %d: session %q, want %q", tc.at, got, tc.want)
		}
	}
	// Degenerate pre/post windows + a ~24h regular window = 24h market.
	day := TradingPeriods{
		Regular: TradingPeriod{Start: base - 3600, End: base - 3600 + 86340},
	}
	if got := SessionFromPeriods(time.Unix(base+40000, 0), day); got != SessionRegular {
		t.Errorf("24h market session = %q", got)
	}
	if got := SessionFromPeriods(time.Unix(base, 0), TradingPeriods{}); got != SessionRegular {
		t.Errorf("missing metadata should degrade to Regular, got %q", got)
	}
	if !SessionRegular.IsOpen() || SessionClosed.IsOpen() {
		t.Fatal("IsOpen semantics wrong")
	}
}

func TestQuoteTypeAndFeedSymbolMapping(t *testing.T) {
	cases := []struct {
		qt, sym string
		want    Category
	}{
		{"EQUITY", "AAPL", CategoryStocks},
		{"ETF", "SPY", CategoryStocks},
		{"INDEX", "^GSPC", CategoryIndices},
		{"FUTURE", "GC=F", CategoryCommodities},
		{"CURRENCY", "CNY=X", CategoryForex},
		{"CRYPTOCURRENCY", "BTC-USD", CategoryCrypto},
		{"MUTUALFUND", "VFIAX", CategoryStocks},
	}
	for _, tc := range cases {
		if got := MapQuoteType(tc.qt, tc.sym); got != tc.want {
			t.Errorf("MapQuoteType(%q,%q) = %q, want %q", tc.qt, tc.sym, got, tc.want)
		}
	}
	feeds := map[string]string{
		"BTC-USD": "BTCUSDT", "ETH-USD": "ETHUSDT", "^SPX": "^GSPC",
		"CNY=X": "USDCNY=X", "JPY=X": "USDJPY=X", "GC=F": "GC=F",
		"EURUSD=X": "EURUSD=X", "AAPL": "AAPL",
	}
	for in, want := range feeds {
		if got := FeedSymbolFor(in); got != want {
			t.Errorf("FeedSymbolFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLocalSearchCoversFiveAssetClasses(t *testing.T) {
	for _, q := range []string{"AAPL", "GOLD", "SPX", "USD/CNY", "BTC"} {
		results := LocalSearch(q, 8)
		if len(results) == 0 {
			t.Errorf("LocalSearch(%q) returned nothing", q)
		}
	}
	seen := map[Category]bool{}
	for _, r := range LocalSearch("", 0) {
		_ = r
	}
	for _, q := range []string{"A", "G", "^", "=F", "=X", "USD"} {
		for _, r := range LocalSearch(q, 100) {
			seen[r.Category] = true
			if r.Symbol == "" || r.Name == "" || r.Category == "" {
				t.Fatalf("incomplete local result %+v", r)
			}
		}
	}
	if len(seen) != 5 {
		t.Fatalf("local catalog must cover all five classes, got %v", seen)
	}
	if got := LocalSearch("AAPL", 3); len(got) > 3 {
		t.Fatalf("limit ignored: %d", len(got))
	}
}

func TestRegisterInstrument(t *testing.T) {
	const sym = "ZZTESTONLY"
	if got := DisplayName(sym); got != sym {
		t.Fatalf("unregistered name = %q", got)
	}
	RegisterInstrument(sym, "Zed Test Industries", "EUR", CategoryIndices)
	if got := DisplayName(sym); got != "Zed Test Industries" {
		t.Fatalf("DisplayName = %q", got)
	}
	if got := Classify(sym); got != CategoryIndices {
		t.Fatalf("Classify = %q", got)
	}
	if got := Currency(sym); got != "EUR" {
		t.Fatalf("Currency = %q", got)
	}
}

func TestAlertCrossedIgnoresStaleAndInvalid(t *testing.T) {
	s := Snapshot{BySymbol: map[string]Quote{"AAPL": {Price: 210, Stale: false}}}
	if ok, p := AlertCrossed(s, "AAPL", "above", 200); !ok || p != 210 {
		t.Fatalf("above threshold should cross: %v %v", ok, p)
	}
	if ok, _ := AlertCrossed(s, "AAPL", "above", 300); ok {
		t.Fatal("above threshold must not cross below target")
	}
	if ok, _ := AlertCrossed(s, "AAPL", "below", 250); !ok {
		t.Fatal("below threshold should cross")
	}
	if ok, _ := AlertCrossed(s, "AAPL", "below", 200); ok {
		t.Fatal("price above a below-threshold must not cross")
	}
	if ok, _ := AlertCrossed(s, "AAPL", "sideways", 200); ok {
		t.Fatal("invalid direction must not fire")
	}
	stale := Snapshot{BySymbol: map[string]Quote{"AAPL": {Price: 999, Stale: true}}}
	if ok, _ := AlertCrossed(stale, "AAPL", "above", 1); ok {
		t.Fatal("offline sample prices must never trigger an alert")
	}
}

func TestSearchSymbolsParsesAndFallsBackOffline(t *testing.T) {
	body := `{"count":2,"quotes":[` +
		`{"exchange":"CCC","shortname":"Bitcoin USD","quoteType":"CRYPTOCURRENCY","symbol":"BTC-USD","score":1064323.2,"typeDisp":"Cryptocurrency","longname":"Bitcoin USD","exchDisp":"CCC","isYahooFinance":true},` +
		`{"exchange":"NMS","shortname":"Apple Inc.","quoteType":"EQUITY","symbol":"AAPL","score":50000,"typeDisp":"Equity","longname":"Apple Inc.","exchDisp":"NASDAQ","isYahooFinance":true}]}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, "/v1/finance/search") || r.URL.Query().Get("q") != "btc" {
			t.Errorf("unexpected search URL %s", r.URL)
		}
		return jsonResponse(body), nil
	})}
	got, offline, err := SearchSymbols(context.Background(), client, "btc")
	if err != nil || offline || len(got) != 3 {
		t.Fatalf("live search = %+v, offline %v, err %v", got, offline, err)
	}
	if got[0].Symbol != "BTCUSDT" || got[0].Category != CategoryCrypto || got[0].Name != "Bitcoin USD" {
		t.Fatalf("first hit = %+v", got[0])
	}
	if got[1].Symbol != "AAPL" || got[1].ExchDisp != "NASDAQ" {
		t.Fatalf("second hit = %+v", got[1])
	}
	if got[2].Symbol != "BTCUSDT.P" || got[2].Category != CategoryCrypto {
		t.Fatalf("third hit (perpetual) = %+v", got[2])
	}

	blocked := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests,
			Body: io.NopCloser(strings.NewReader("Too Many Requests")), Header: http.Header{}}, nil
	})}
	got, offline, err = SearchSymbols(context.Background(), blocked, "gold")
	if err != nil || !offline || len(got) == 0 {
		t.Fatalf("429 should fall back to the local catalog: %+v, offline %v, err %v", got, offline, err)
	}
	if got[0].Symbol != "GC=F" {
		t.Fatalf("offline gold hit = %+v", got[0])
	}
}

func TestYahooSessionMetadataParsed(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	base := now.Unix()
	ts := now.Add(-time.Hour).Unix()
	body := fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"AAPL","regularMarketPrice":354.05,"previousClose":349.46,"currency":"USD","fullExchangeName":"NasdaqGS","regularMarketTime":%d,"currentTradingPeriod":{"pre":{"start":%d,"end":%d},"regular":{"start":%d,"end":%d},"post":{"start":%d,"end":%d}}},"timestamp":[%d],"indicators":{"quote":[{"close":[350]}]}}],"error":null}}`,
		base, base-7200, base-3600, base-3600, base+3600, base+3600, base+7200, ts)
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(body), nil
	})}
	f := NewHTTPFetcher(client)
	f.Now = func() time.Time { return now }
	q, err := f.Fetch(context.Background(), "AAPL")
	if err != nil {
		t.Fatal(err)
	}
	if q.Session != SessionRegular || q.Exchange != "NasdaqGS" ||
		q.ReferencePrice != 349.46 || q.OpenPrice <= 0 {
		t.Fatalf("v0.2 metadata = %+v", q)
	}
}

// TestLiveSearch is an opt-in smoke test; skipped by default so the unit
// suite never depends on the Yahoo search endpoint being reachable.
func TestLiveSearch(t *testing.T) {
	if os.Getenv("STOCKSF_LIVE") == "" {
		t.Skip("set STOCKSF_LIVE=1 to probe the live search endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	got, offline, err := SearchSymbols(ctx, nil, "nvidia")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("no results and no offline fallback")
	}
	t.Logf("offline=%v first=%+v", offline, got[0])
}

// TestLiveEngine is an opt-in diagnostic for the full concurrent refresh.
// It reports per-symbol errors so rate limiting is distinguishable from a
// parsing regression. Skipped by default.
func TestLiveEngine(t *testing.T) {
	if os.Getenv("STOCKSF_LIVE") == "" {
		t.Skip("set STOCKSF_LIVE=1 to probe the live engine")
	}
	e := New(time.Minute, nil)
	e.SetSymbols([]string{"AAPL", "NVDA", "^GSPC", "GC=F", "USDCNY=X", "BTCUSDT"})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e.Refresh(ctx)
	s := e.Snapshot()
	t.Logf("errors=%d offline=%v quotes=%d bySymbol=%d", s.Errors, s.Offline, len(s.Quotes), len(s.BySymbol))
	for _, q := range s.Quotes {
		t.Logf("%-9s price=%10.4f stale=%v err=%q", q.Symbol, q.Price, q.Stale, q.Err)
	}
}

// throttleFetcher always reports a 403 geo block and counts calls, so the
// escalating backoff can be verified without touching the network.
type throttleFetcher struct {
	mu    sync.Mutex
	calls int
}

func (f *throttleFetcher) Fetch(context.Context, string) (Quote, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return Quote{}, errors.New("HTTP 403")
}

func (f *throttleFetcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestThrottleBackoffEscalatesAndManualRefreshBypasses(t *testing.T) {
	f := &throttleFetcher{}
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(f)
	e.SetSymbols([]string{"AAPL"})
	ctx := context.Background()

	backoff := func() time.Duration {
		e.mu.RLock()
		defer e.mu.RUnlock()
		return time.Until(e.backoffUntil)
	}
	e.mu.RLock()
	perRefresh := len(e.symbols) // watchlist + always-fetched FX/crypto rates
	e.mu.RUnlock()
	prev := time.Duration(0)
	for i := 0; i < 4; i++ {
		// Manual Refresh ignores the backoff, so each call really fetches
		// and the pause grows 30s → 60s → 120s → 240s.
		before := f.count()
		e.Refresh(ctx)
		if got := f.count() - before; got != perRefresh {
			t.Fatalf("attempt %d: %d fetches, want %d (manual refresh must bypass backoff)", i, got, perRefresh)
		}
		got := backoff()
		if got <= prev {
			t.Fatalf("attempt %d: backoff %v did not grow from %v", i, got, prev)
		}
		if got > maxThrottleBackoff+time.Second {
			t.Fatalf("backoff %v exceeds the cap", got)
		}
		prev = got
	}

	// Automatic ticker refreshes are suppressed while the pause is active.
	before := f.count()
	e.refresh(ctx, true)
	if f.count() != before {
		t.Fatal("automatic refresh should be skipped during backoff")
	}

	// A healthy refresh clears the escalation and the pause.
	e.SetFetcher(&fakeFetcher{fail: map[string]bool{}})
	e.Refresh(ctx)
	e.mu.RLock()
	cleared, n := e.backoffUntil.IsZero(), e.consecutiveThrottles
	e.mu.RUnlock()
	if !cleared || n != 0 {
		t.Fatalf("success should clear the throttle: zero=%v count=%d", cleared, n)
	}
}

type timeoutFetcher struct{}

func (timeoutFetcher) Fetch(context.Context, string) (Quote, error) {
	return Quote{}, context.DeadlineExceeded
}

// partialFetcher fails a single symbol with a plain (non-429) error.
type partialFetcher struct{}

func (partialFetcher) Fetch(_ context.Context, sym string) (Quote, error) {
	if sym == "AAPL" {
		return Quote{}, errors.New("symbol not found")
	}
	q := DemoQuote(sym, time.Now())
	q.Stale, q.Err = false, ""
	return q, nil
}

func TestSystemicFailuresBackOffButOneBadSymbolDoesNot(t *testing.T) {
	ctx := context.Background()
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(timeoutFetcher{})
	e.SetSymbols([]string{"AAPL"})
	e.Refresh(ctx)
	e.mu.RLock()
	timeoutBackoff := e.backoffUntil
	e.mu.RUnlock()
	if timeoutBackoff.IsZero() {
		t.Fatal("a full round of timeouts must trigger the backoff")
	}

	e2 := New(time.Minute, &http.Client{})
	e2.SetFetcher(partialFetcher{})
	e2.SetSymbols([]string{"AAPL"})
	e2.Refresh(ctx)
	e2.mu.RLock()
	singleBackoff := e2.backoffUntil
	e2.mu.RUnlock()
	if !singleBackoff.IsZero() {
		t.Fatal("one failing symbol must not pause the whole agent")
	}
	s := e2.Snapshot()
	if s.Errors != 1 || s.Offline {
		t.Fatalf("partial failure = errors %d offline %v", s.Errors, s.Offline)
	}
}
