package market

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixtureResponse(status int, contentType, body string) *http.Response {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     h,
	}
}

func chartFixture(now time.Time, symbol string, price float64) string {
	ts := []int64{
		now.Add(-3 * time.Hour).Unix(),
		now.Add(-2 * time.Hour).Unix(),
		now.Add(-time.Hour).Unix(),
	}
	return fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":%q,"regularMarketPrice":%v,"previousClose":%v,"currency":"USD","fullExchangeName":"NasdaqGS"},"timestamp":[%d,%d,%d],"indicators":{"quote":[{"close":[%v,null,%v]}]}}],"error":null}}`,
		symbol, price, price-2, ts[0], ts[1], ts[2], price-3, price-1)
}

func TestYahooProviderHeadersHostFallbackAndRetry(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var hosts []string
	var headers http.Header
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		hosts = append(hosts, r.URL.Host)
		if headers == nil {
			headers = r.Header.Clone()
		}
		mu.Unlock()
		if strings.Contains(r.URL.Host, "query1") {
			return fixtureResponse(http.StatusForbidden, "text/html",
				"<!DOCTYPE html>Yahoo mainland China geoblock"), nil
		}
		return jsonResponse(chartFixture(now, "AAPL", 232.5)), nil
	})}
	p := &YahooProvider{client: client, crumbs: newCrumbManagerWith(client, false)}
	q, err := p.Fetch(context.Background(), "AAPL", now)
	if err != nil {
		t.Fatal(err)
	}
	if q.Price != 232.5 || q.Exchange != "NasdaqGS" || q.Currency != "USD" {
		t.Fatalf("yahoo quote = %+v", q)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hosts) < 2 || !strings.Contains(hosts[0], "query1") || !strings.Contains(hosts[1], "query2") {
		t.Fatalf("expected query1 → query2 fallback, got %v", hosts)
	}
	if !strings.Contains(headers.Get("User-Agent"), "Chrome") ||
		headers.Get("Accept") != "application/json,text/plain,*/*" ||
		headers.Get("Accept-Language") != "en-US,en;q=0.9" ||
		headers.Get("Referer") != "https://finance.yahoo.com/" {
		t.Fatalf("missing browser headers: %v", headers)
	}
}

func TestYahooProviderRejectsHTMLGeoblockWith200(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return fixtureResponse(http.StatusOK, "text/html",
			`<!DOCTYPE html><html lang="zh">As of November 1st, 2021 Yahoo's suite of services will no longer be accessible from mainland China</html>`), nil
	})}
	p := &YahooProvider{client: client, crumbs: newCrumbManagerWith(client, false)}
	_, err := p.Fetch(context.Background(), "AAPL", time.Now())
	if err == nil || !strings.Contains(err.Error(), "HTML geoblock") {
		t.Fatalf("HTML geoblock must be a provider failure, got %v", err)
	}
	if !retryable(err) {
		t.Fatal("a geoblock page must be retryable across hosts")
	}
}

func TestYahooProviderRetryableLegalBlock(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return fixtureResponse(http.StatusUnavailableForLegalReasons, "application/json",
			`{"code":451,"msg":"restricted location"}`), nil
	})}
	p := &YahooProvider{client: client, crumbs: newCrumbManagerWith(client, false)}
	_, err := p.Fetch(context.Background(), "AAPL", time.Now())
	if err == nil || !strings.Contains(err.Error(), "451") {
		t.Fatalf("451 JSON must be a provider failure, got %v", err)
	}
	if !retryable(&statusError{Code: http.StatusUnavailableForLegalReasons}) {
		t.Fatal("451 must be retryable")
	}
}

func TestStooqProviderDetectsProofOfWorkChallenge(t *testing.T) {
	const challenge = `<!DOCTYPE html><html><head><meta charset="utf-8"></head><body><noscript>` +
		`This site requires JavaScript to verify your browser.</noscript><script>` +
		`const h=await crypto.subtle.digest("SHA-256",e.encode(c+n))</script></body></html>`
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return fixtureResponse(http.StatusOK, "text/html; charset=utf-8", challenge), nil
	})}
	p := &StooqProvider{client: client}
	_, err := p.Fetch(context.Background(), "AAPL", time.Now())
	if err == nil || !strings.Contains(err.Error(), "proof-of-work") {
		t.Fatalf("Stooq HTML challenge must be reported clearly: %v", err)
	}
	if strings.Contains(err.Error(), "decode CSV") {
		t.Fatal("HTML must never be parsed as CSV")
	}
}

func TestParseStooqCSVBothShapes(t *testing.T) {
	intraday := "Date,Time,Open,High,Low,Close,Volume\n" +
		"2026-12-09,15:00:00,231.1,233.0,230.0,232.0,1000\n" +
		"2026-12-10,15:00:00,232.0,234.0,231.5,233.5,1200\n"
	s1, err := parseStooqCSV([]byte(intraday))
	if err != nil || len(s1.Points) != 2 || s1.Points[1].Value != 233.5 {
		t.Fatalf("intraday CSV = %+v, %v", s1.Points, err)
	}
	daily := "Date,Open,High,Low,Close,Volume\n" +
		"2026-12-09,231.1,233.0,230.0,232.0,1000\n" +
		"2026-12-10,232.0,234.0,231.5,233.5,1200\n"
	s2, err := parseStooqCSV([]byte(daily))
	if err != nil || len(s2.Points) != 2 || !s2.Points[0].Time.Before(s2.Points[1].Time) {
		t.Fatalf("daily CSV = %+v, %v", s2.Points, err)
	}
	if _, err := parseStooqCSV([]byte("no,close,columns\n1,2,3\n")); err == nil {
		t.Fatal("CSV without Date/Close must be rejected")
	}
}

func TestFrankfurterProviderFXMappingAndHistory(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var latestQuery, historyPath string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/v1/latest") {
			latestQuery = r.URL.Query().Encode()
			return jsonResponse(`{"amount":1.0,"base":"USD","date":"2026-12-10","rates":{"CNY":6.6722}}`), nil
		}
		historyPath = r.URL.Path
		return jsonResponse(`{"amount":1.0,"base":"USD","start_date":"2026-12-01","end_date":"2026-12-10","rates":{` +
			`"2026-12-01":{"CNY":6.6646},"2026-12-02":{"CNY":6.6700},"2026-12-03":{"CNY":6.6722}}}`), nil
	})}
	p := &FrankfurterProvider{client: client}
	q, err := p.Fetch(context.Background(), "USDCNY=X", now)
	if err != nil {
		t.Fatal(err)
	}
	if q.Price != 6.6722 || q.Currency != "CNY" || q.Exchange == "" {
		t.Fatalf("FX quote = %+v", q)
	}
	if len(q.History[Range1M].Points) < 3 {
		t.Fatalf("daily FX history missing: %+v", q.History[Range1M])
	}
	for _, s := range q.History {
		if len(s.Points) > 1 && s.Points[0].Time.Equal(s.Points[len(s.Points)-1].Time) {
			t.Fatal("degenerate FX range")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(latestQuery, "base=USD") || !strings.Contains(latestQuery, "symbols=CNY") {
		t.Fatalf("latest query = %q", latestQuery)
	}
	if !strings.Contains(historyPath, "..") {
		t.Fatalf("time-series path = %q", historyPath)
	}
}

func TestFrankfurterEURBaseMapping(t *testing.T) {
	var query string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/v1/latest") {
			query = r.URL.Query().Encode()
			return jsonResponse(`{"amount":1.0,"base":"EUR","date":"2026-12-10","rates":{"USD":1.10}}`), nil
		}
		return fixtureResponse(http.StatusBadGateway, "text/plain", "no history"), nil
	})}
	p := &FrankfurterProvider{client: client}
	q, err := p.Fetch(context.Background(), "EURUSD=X", time.Now())
	if err != nil || q.Price != 1.10 {
		t.Fatalf("EURUSD = %+v, %v", q, err)
	}
	if !strings.Contains(query, "base=EUR") || !strings.Contains(query, "symbols=USD") {
		t.Fatalf("EUR base/USD symbol mapping wrong: %q", query)
	}
	// A failed history request must leave one real observation, not a curve.
	for _, s := range q.History {
		if len(s.Points) != 1 {
			t.Fatalf("history must not be fabricated: %+v", s.Points)
		}
	}
}

func TestExchangeRateProviderPriceOnlyNoFabricatedCurve(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(`{"result":"success","base_code":"USD","time_last_update_unix":1733731200,` +
			`"rates":{"USD":1,"CNY":6.67,"EUR":0.92,"HKD":7.83,"JPY":161.2}}`), nil
	})}
	p := &ExchangeRateProvider{client: client}
	q, err := p.Fetch(context.Background(), "USDCNY=X", time.Now())
	if err != nil || q.Price != 6.67 {
		t.Fatalf("USDCNY = %+v, %v", q, err)
	}
	for _, s := range q.History {
		if len(s.Points) != 1 {
			t.Fatalf("price-only feed must have a single observation: %+v", s.Points)
		}
	}
	cross, err := p.Fetch(context.Background(), "EURUSD=X", time.Now())
	if err != nil || cross.Price < 1.08 || cross.Price > 1.09 {
		t.Fatalf("EURUSD cross = %+v, %v", cross, err)
	}
}

func TestCoinGeckoProviderSimplePriceAndMarketChart(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ms := now.Add(-2 * time.Hour).UnixMilli()
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "/simple/price"):
			if r.URL.Query().Get("ids") != "bitcoin" {
				t.Errorf("unexpected coin id: %s", r.URL)
			}
			return jsonResponse(`{"bitcoin":{"usd":46941,"usd_24h_change":-1.7939}}`), nil
		case strings.Contains(r.URL.Path, "/market_chart"):
			return jsonResponse(fmt.Sprintf(`{"prices":[[%d,46000],[%d,46500],[%d,46941]]}`,
				ms-7200000, ms-3600000, ms)), nil
		default:
			return fixtureResponse(http.StatusNotFound, "text/plain", "not found"), nil
		}
	})}
	p := &CoinGeckoProvider{client: client}
	q, err := p.Fetch(context.Background(), "BTCUSDT", now)
	if err != nil {
		t.Fatal(err)
	}
	if q.Price != 46941 || q.Exchange != "CoinGecko" || q.Session != SessionRegular {
		t.Fatalf("coingecko quote = %+v", q)
	}
	if len(q.History[Range1M].Points) < 2 {
		t.Fatalf("market_chart history missing: %+v", q.History[Range1M])
	}
	if coinGeckoID("ETHUSDT") != "ethereum" || coinGeckoID("BTCUSDT") != "bitcoin" {
		t.Fatal("crypto id mapping broken")
	}
}

func TestBinanceProviderUsesPublicDataMirror(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	var host string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		host = r.URL.Host
		return jsonResponse(`[[1796976000000,"46304.67","46876.85","46266.47","46515.20","10"],` +
			`[1796979600000,"46515.20","46900.00","46400.00","46800.00","12"]]`), nil
	})}
	p := &BinanceProvider{client: client}
	q, err := p.Fetch(context.Background(), "BTCUSDT", now)
	if err != nil || q.Price != 46800 || q.Exchange != "Binance" {
		t.Fatalf("binance quote = %+v, %v", q, err)
	}
	if !strings.Contains(host, "data-api.binance.vision") {
		t.Fatalf("unexpected klines host %q", host)
	}
}

func TestBuildQuoteNeverProducesDegenerateRanges(t *testing.T) {
	now := time.Date(2026, 12, 11, 17, 58, 0, 0, time.UTC)

	// One observation: honest "no history" (≤1 point per range).
	single := NewSeries([]Point{{Time: now, Value: 100}})
	q := buildQuote("USDCNY=X", 100, 100, single, now)
	for key, s := range q.History {
		if len(s.Points) > 1 || len(s.Points) == 0 {
			t.Fatalf("%s with one observation = %+v", key, s.Points)
		}
	}

	// Daily FX data whose newest sample is older than 24h: every range must
	// widen to real samples with strictly increasing, distinct endpoints.
	points := make([]Point, 0, 30)
	for i := 29; i >= 0; i-- {
		points = append(points, Point{
			Time:  now.Add(-time.Duration(i+3) * 24 * time.Hour),
			Value: 100 + float64(30-i),
		})
	}
	q = buildQuote("USDCNY=X", 130, 129, NewSeries(points), now)
	for _, key := range []string{Range1D, Range1W, Range1M} {
		s := q.History[key]
		if !nonDegenerate(s) {
			t.Fatalf("%s is degenerate: %+v", key, s.Points)
		}
		for i := 1; i < len(s.Points); i++ {
			if !s.Points[i].Time.After(s.Points[i-1].Time) {
				t.Fatalf("%s timestamps not strictly increasing: %+v", key, s.Points)
			}
		}
	}
	if len(q.Sparkline) < 2 {
		t.Fatal("sparkline must have at least two real samples")
	}

	// Duplicate live ticks must be collapsed, not shown as 17:58 → 17:58.
	duplicated := NewSeries([]Point{
		{Time: now.Add(-2 * time.Hour), Value: 98},
		{Time: now, Value: 100},
		{Time: now, Value: 101},
	})
	q = buildQuote("AAPL", 101, 98, duplicated, now)
	if got := distinctTimes(duplicated); len(got.Points) != 2 {
		t.Fatalf("duplicate timestamps not collapsed: %+v", got.Points)
	}
	for _, s := range q.History {
		if s.Points[0].Time.Equal(s.Points[len(s.Points)-1].Time) {
			t.Fatalf("range collapsed to a single timestamp: %+v", s.Points)
		}
	}
}

func TestCrumbManagerIsNoOpWhenDisabled(t *testing.T) {
	var calls int
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return fixtureResponse(http.StatusOK, "text/plain", "crumb"), nil
	})}
	m := newCrumbManagerWith(client, false)
	if m.Enabled() || m.Cached() != "" {
		t.Fatal("disabled crumb manager must be inert")
	}
	if _, err := m.Ensure(context.Background()); !errors.Is(err, errCrumbUnavailable) {
		t.Fatalf("disabled Ensure = %v", err)
	}
	if calls != 0 {
		t.Fatalf("disabled crumb manager issued %d requests", calls)
	}
	if got := appendCrumb("https://x/y?a=1", ""); got != "https://x/y?a=1" {
		t.Fatalf("empty crumb changed URL: %s", got)
	}
}

func TestCrumbManagerBootstrapAndYahooRetry(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var withCrumb int
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "fc.yahoo.com":
			h := http.Header{}
			h.Set("Set-Cookie", "A1=abc; Domain=.yahoo.com; Path=/")
			return &http.Response{StatusCode: http.StatusNotFound,
				Body: io.NopCloser(strings.NewReader("not found")), Header: h}, nil
		case strings.HasSuffix(r.URL.Path, "/v1/test/getcrumb"):
			return fixtureResponse(http.StatusOK, "text/plain", "crumb123"), nil
		case strings.Contains(r.URL.RawQuery, "crumb=crumb123"):
			mu.Lock()
			withCrumb++
			mu.Unlock()
			return jsonResponse(chartFixture(now, "AAPL", 232.5)), nil
		default:
			return fixtureResponse(http.StatusForbidden, "text/plain", "crummy"), nil
		}
	})}
	m := newCrumbManagerWith(client, true)
	crumb, err := m.Ensure(context.Background())
	if err != nil || crumb != "crumb123" {
		t.Fatalf("crumb bootstrap = %q, %v", crumb, err)
	}
	if got, _ := m.Ensure(context.Background()); got != crumb {
		t.Fatal("crumb must be cached")
	}
	if m.client.Jar == nil {
		t.Fatal("crumb manager must share a cookie jar")
	}

	// A fresh manager proves the 403 → bootstrap → retry-with-crumb path.
	m2 := newCrumbManagerWith(client, true)
	p := &YahooProvider{client: client, crumbs: m2}
	q, err := p.Fetch(context.Background(), "AAPL", now)
	if err != nil || q.Price != 232.5 {
		t.Fatalf("crumb retry = %+v, %v", q, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if withCrumb == 0 {
		t.Fatal("crumm'd chart URL was never requested")
	}
	if !strings.Contains(appendCrumb("https://x/y?a=1", "a b"), "a+b") {
		t.Fatal("crumb must be query-escaped")
	}
}

func TestYahooProviderSendsCrumbSessionCookiesAndResetIsRaceFree(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var seenChartCookies []string
	var seenDailyCookies []string

	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "fc.yahoo.com":
			h := http.Header{}
			h.Set("Set-Cookie", "A1=session-cookie; Domain=.yahoo.com; Path=/")
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader("not found")),
				Header:     h,
			}, nil
		case strings.HasSuffix(r.URL.Path, "/v1/test/getcrumb"):
			if c, err := r.Cookie("A1"); err != nil || c.Value != "session-cookie" {
				return fixtureResponse(http.StatusUnauthorized, "text/plain", "missing bootstrap cookie"), nil
			}
			return fixtureResponse(http.StatusOK, "text/plain", "crumb-xyz"), nil
		case strings.Contains(r.URL.RawQuery, "crumb=crumb-xyz"):
			cookieVal := ""
			if c, err := r.Cookie("A1"); err == nil {
				cookieVal = c.Value
			}
			mu.Lock()
			if r.URL.Query().Get("range") == "1y" {
				seenDailyCookies = append(seenDailyCookies, cookieVal)
			} else {
				seenChartCookies = append(seenChartCookies, cookieVal)
			}
			mu.Unlock()
			if cookieVal != "session-cookie" {
				return fixtureResponse(http.StatusUnauthorized, "text/plain", "missing chart cookie"), nil
			}
			return jsonResponse(chartFixture(now, "AAPL", 235.0)), nil
		default:
			return fixtureResponse(http.StatusUnauthorized, "text/plain", "need crumb+cookie"), nil
		}
	})}

	cm := newCrumbManagerWith(client, true)
	p := &YahooProvider{client: client, crumbs: cm}
	q, err := p.Fetch(context.Background(), "AAPL", now)
	if err != nil || q.Price != 235.0 {
		t.Fatalf("YahooProvider.Fetch with cookies = %+v, err=%v", q, err)
	}
	mu.Lock()
	chartGot := append([]string(nil), seenChartCookies...)
	dailyGot := append([]string(nil), seenDailyCookies...)
	mu.Unlock()
	if len(chartGot) == 0 || chartGot[0] != "session-cookie" {
		t.Fatalf("YahooProvider chart request did not receive bootstrapped cookie: %v", chartGot)
	}
	if len(dailyGot) == 0 || dailyGot[0] != "session-cookie" {
		t.Fatalf("YahooProvider daily request did not receive bootstrapped cookie: %v", dailyGot)
	}

	// Concurrent Client() reads + Reset() swaps must be race-free under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				c := cm.Client()
				if c == nil || c.Jar == nil {
					t.Errorf("Client() returned client without Jar: %v", c)
					return
				}
				_, _ = p.Fetch(context.Background(), "AAPL", now)
			}
		}()
	}
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				cm.Reset()
			}
		}()
	}
	wg.Wait()
}

func TestFrankfurterCachesDailyHistory(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	latestCalls := 0
	historyCalls := 0

	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/v1/latest"):
			latestCalls++
			return jsonResponse(`{"date":"2026-12-19","rates":{"CNY":7.25}}`), nil
		case strings.Contains(r.URL.Path, ".."):
			historyCalls++
			return jsonResponse(`{"rates":{"2026-12-17":{"CNY":7.20},"2026-12-18":{"CNY":7.22},"2026-12-19":{"CNY":7.25}}}`), nil
		default:
			return fixtureResponse(http.StatusNotFound, "text/plain", "unexpected path"), nil
		}
	})}

	p := &FrankfurterProvider{client: client}
	q1, err := p.Fetch(context.Background(), "USDCNY=X", now)
	if err != nil {
		t.Fatalf("first Fetch failed: %v", err)
	}
	if len(q1.History[Range1M].Points) != 3 || q1.ReferencePrice != 7.22 {
		t.Fatalf("first quote history=%d ref=%v, want 3 and 7.22", len(q1.History[Range1M].Points), q1.ReferencePrice)
	}

	q2, err := p.Fetch(context.Background(), "USDCNY=X", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("second Fetch failed: %v", err)
	}
	if len(q2.History[Range1M].Points) != 3 || q2.ReferencePrice != 7.22 {
		t.Fatalf("second quote history=%d ref=%v, want 3 and 7.22", len(q2.History[Range1M].Points), q2.ReferencePrice)
	}
	if latestCalls != 2 {
		t.Fatalf("latestCalls = %d, want 2", latestCalls)
	}
	if historyCalls != 1 {
		t.Fatalf("historyCalls = %d, want 1 (should be cached across refreshes)", historyCalls)
	}
}
