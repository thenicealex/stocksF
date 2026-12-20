package market

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStockPerpsAndIndexFuturesCatalogAndAliases(t *testing.T) {
	stockPerps := map[string]string{
		"特斯拉永续":      "TSLAUSDT.P",
		"英伟达永续":      "NVDAUSDT.P",
		"苹果永续":       "AAPLUSDT.P",
		"微策略永续":      "MSTRUSDT.P",
		"COINBASE永续": "COINUSDT.P",
		"微软永续":       "MSFTUSDT.P",
		"亚马逊永续":      "AMZNUSDT.P",
		"谷歌永续":       "GOOGLUSDT.P",
		"META永续":     "METAUSDT.P",
		"标普ETF永续":    "SPYUSDT.P",
		"纳指ETF永续":    "QQQUSDT.P",
	}
	for alias, wantSym := range stockPerps {
		if got := NormalizeSymbol(alias); got != wantSym {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", alias, got, wantSym)
		}
		if Classify(wantSym) != CategoryCrypto {
			t.Errorf("Classify(%q) = %q, want %q", wantSym, Classify(wantSym), CategoryCrypto)
		}
		if Currency(wantSym) != "USDT" {
			t.Errorf("Currency(%q) = %q, want USDT", wantSym, Currency(wantSym))
		}
		if _, ok := catalog[wantSym]; !ok {
			t.Errorf("missing %q in catalog", wantSym)
		}
		hits := LocalSearch(alias, 5)
		if len(hits) == 0 || hits[0].Symbol != wantSym {
			t.Errorf("LocalSearch(%q) = %+v, want first hit %q", alias, hits, wantSym)
		}
	}

	indexFutures := map[string]string{
		"标普期货":   "ES=F",
		"纳指期货":   "NQ=F",
		"道指期货":   "YM=F",
		"罗素期货":   "RTY=F",
		"恐慌指数期货": "VX=F",
	}
	for alias, wantSym := range indexFutures {
		if got := NormalizeSymbol(alias); got != wantSym {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", alias, got, wantSym)
		}
		if Classify(wantSym) != CategoryIndices {
			t.Errorf("Classify(%q) = %q, want %q", wantSym, Classify(wantSym), CategoryIndices)
		}
		if MapQuoteType("FUTURE", wantSym) != CategoryIndices {
			t.Errorf("MapQuoteType(FUTURE, %q) = %q, want %q", wantSym, MapQuoteType("FUTURE", wantSym), CategoryIndices)
		}
		hits := LocalSearch(alias, 5)
		if len(hits) == 0 || hits[0].Symbol != wantSym {
			t.Errorf("LocalSearch(%q) = %+v, want first hit %q", alias, hits, wantSym)
		}
	}

	// Offline SearchSymbols surfaces both stock perps and index futures.
	failingYahoo := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Body:       http.NoBody,
			Header:     http.Header{},
		}, nil
	})}
	perpHits, offline, err := SearchSymbols(context.Background(), failingYahoo, "特斯拉永续")
	if err != nil || !offline || len(perpHits) == 0 || perpHits[0].Symbol != "TSLAUSDT.P" {
		t.Fatalf("SearchSymbols(特斯拉永续) = %+v offline=%v err=%v", perpHits, offline, err)
	}
	idxHits, offline, err := SearchSymbols(context.Background(), failingYahoo, "标普期货")
	if err != nil || !offline || len(idxHits) == 0 || idxHits[0].Symbol != "ES=F" {
		t.Fatalf("SearchSymbols(标普期货) = %+v offline=%v err=%v", idxHits, offline, err)
	}
}

func TestQuoteFundingFieldsCloneAndWSTickPreservation(t *testing.T) {
	nextAt := time.Unix(1700028800, 0).UTC()
	orig := Quote{
		Symbol:        "TSLAUSDT.P",
		Price:         250.0,
		FundingRate:   0.000125,
		HasFunding:    true,
		NextFundingAt: nextAt,
		MarkPrice:     250.15,
		History:       map[string]Series{Range1D: NewSeries([]Point{{Time: nextAt.Add(-time.Hour), Value: 249.0}})},
	}
	cloned := cloneQuote(orig)
	if cloned.FundingRate != orig.FundingRate || !cloned.HasFunding || !cloned.NextFundingAt.Equal(nextAt) || cloned.MarkPrice != orig.MarkPrice {
		t.Fatalf("cloneQuote dropped funding fields: %+v", cloned)
	}

	data, err := json.Marshal(cloned)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	raw := string(data)
	for _, key := range []string{`"fundingRate":0.000125`, `"hasFunding":true`, `"nextFundingAt":`, `"markPrice":250.15`} {
		if !strings.Contains(raw, key) {
			t.Errorf("marshaled quote missing %s: %s", key, raw)
		}
	}

	// applyLiveTick must preserve funding metadata on an existing quote.
	e := New(time.Minute, &http.Client{})
	e.wsPublishGap = time.Millisecond
	e.SetSymbols([]string{"TSLAUSDT.P"})
	e.mu.Lock()
	e.snap.BySymbol["TSLAUSDT.P"] = orig
	e.mu.Unlock()

	e.applyLiveTick(wsTick{
		Symbol:   "TSLAUSDT.P",
		Price:    252.5,
		Open24h:  248.0,
		Time:     nextAt.Add(-30 * time.Minute),
		Exchange: "OKX Futures",
	})
	got, ok := e.Snapshot().Quote("TSLAUSDT.P")
	if !ok || got.Price != 252.5 {
		t.Fatalf("expected updated live price 252.5, got ok=%v quote=%+v", ok, got)
	}
	if got.FundingRate != 0.000125 || !got.HasFunding || !got.NextFundingAt.Equal(nextAt) || got.MarkPrice != 250.15 {
		t.Fatalf("applyLiveTick clobbered funding fields: %+v", got)
	}
}

func TestBinanceFuturesCooldownAndResetSession(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
		_, _ = w.Write([]byte(`{"code":0,"msg":"Service unavailable from a restricted location."}`))
	}))
	defer srv.Close()

	bf := &BinanceFuturesProvider{client: srv.Client(), klineURL: srv.URL}
	if _, err := bf.Fetch(context.Background(), "TSLAUSDT.P", now); err == nil {
		t.Fatal("expected 451 error on first fetch")
	}
	afterFirst := calls.Load()
	if afterFirst == 0 {
		t.Fatal("expected at least one HTTP call before cooldown")
	}

	// During cooldown, Fetch must fail fast with zero network calls.
	_, err := bf.Fetch(context.Background(), "TSLAUSDT.P", now.Add(time.Minute))
	if err == nil || !strings.Contains(err.Error(), "binance futures cooling down") {
		t.Fatalf("expected cooldown error, got %v", err)
	}
	if calls.Load() != afterFirst {
		t.Fatalf("expected no network calls during cooldown, got %d -> %d", afterFirst, calls.Load())
	}

	// Chain.ResetSession clears the cooldown so the next call hits the network again.
	chain := NewChain(srv.Client())
	chain.SetProviders([]QuoteProvider{bf})
	chain.ResetSession()
	if bf.isCoolingDown(now.Add(time.Minute)) {
		t.Fatal("ResetSession did not clear BinanceFuturesProvider cooldown")
	}

	// Verify HTML challenge and 403 also trip cooldown.
	if !shouldTripBinanceFuturesCooldown(&statusError{Code: http.StatusForbidden}) {
		t.Error("expected 403 to trip cooldown")
	}
	if !shouldTripBinanceFuturesCooldown(&htmlBlockError{Reason: "js challenge"}) {
		t.Error("expected htmlBlockError to trip cooldown")
	}
	if !shouldTripBinanceFuturesCooldown(&statusError{Code: http.StatusBadRequest, Body: `{"msg":"Service unavailable from a restricted location"}`}) {
		t.Error("expected restricted location body to trip cooldown")
	}
}

func TestFundingRateParsingAndCaching(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	t1 := now.Add(-2 * time.Hour).UnixMilli()
	t2 := now.Add(-1 * time.Hour).UnixMilli()
	nextMS := now.Add(4 * time.Hour).UnixMilli()

	// OKX funding-rate with empty nextFundingRate (real-world live behavior).
	var okxFundingCalls atomic.Int32
	okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/candles":
			_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[["` + int64Str(t2) + `","250","252","249","251"],["` + int64Str(t1) + `","248","251","247","250"]]}`))
		case "/funding":
			okxFundingCalls.Add(1)
			if got := r.URL.Query().Get("instId"); got != "TSLA-USDT-SWAP" {
				t.Errorf("unexpected OKX funding instId: %q", got)
			}
			_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[{"instId":"TSLA-USDT-SWAP","fundingRate":"0.00018","fundingTime":"` + int64Str(nextMS) + `","nextFundingRate":""}]}`))
		}
	}))
	defer okxSrv.Close()

	okx := &OKXFuturesProvider{
		client:     okxSrv.Client(),
		candleURL:  okxSrv.URL + "/candles",
		fundingURL: okxSrv.URL + "/funding",
	}
	q1, err := okx.Fetch(context.Background(), "TSLAUSDT.P", now)
	if err != nil {
		t.Fatalf("OKXFuturesProvider.Fetch: %v", err)
	}
	if !q1.HasFunding || q1.FundingRate != 0.00018 || !q1.NextFundingAt.Equal(time.UnixMilli(nextMS).UTC()) {
		t.Fatalf("unexpected OKX funding fields: %+v", q1)
	}
	// Second fetch within 60s hits cache.
	q2, err := okx.Fetch(context.Background(), "TSLAUSDT.P", now.Add(15*time.Second))
	if err != nil || !q2.HasFunding || okxFundingCalls.Load() != 1 {
		t.Fatalf("expected OKX funding cache hit (calls=%d), q=%+v err=%v", okxFundingCalls.Load(), q2, err)
	}

	// Binance premiumIndex with markPrice, lastFundingRate, nextFundingTime.
	var binanceFundingCalls atomic.Int32
	bnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/klines":
			_, _ = w.Write([]byte(`[[` + int64Str(t1) + `,"248","251","247","250"],[` + int64Str(t2) + `,"250","252","249","251"]]`))
		case "/premiumIndex":
			binanceFundingCalls.Add(1)
			if got := r.URL.Query().Get("symbol"); got != "TSLAUSDT" {
				t.Errorf("unexpected Binance premiumIndex symbol: %q", got)
			}
			_, _ = w.Write([]byte(`{"symbol":"TSLAUSDT","markPrice":"251.25","lastFundingRate":"0.0001","nextFundingTime":` + int64Str(nextMS) + `}`))
		}
	}))
	defer bnSrv.Close()

	bf := &BinanceFuturesProvider{
		client:     bnSrv.Client(),
		klineURL:   bnSrv.URL + "/klines",
		fundingURL: bnSrv.URL + "/premiumIndex",
	}
	bq, err := bf.Fetch(context.Background(), "TSLAUSDT.P", now)
	if err != nil {
		t.Fatalf("BinanceFuturesProvider.Fetch: %v", err)
	}
	if !bq.HasFunding || bq.FundingRate != 0.0001 || bq.MarkPrice != 251.25 || !bq.NextFundingAt.Equal(time.UnixMilli(nextMS).UTC()) {
		t.Fatalf("unexpected Binance funding fields: %+v", bq)
	}
	// Second fetch within 60s hits cache.
	if _, err := bf.Fetch(context.Background(), "TSLAUSDT.P", now.Add(20*time.Second)); err != nil || binanceFundingCalls.Load() != 1 {
		t.Fatalf("expected Binance funding cache hit (calls=%d), err=%v", binanceFundingCalls.Load(), err)
	}

	// Best-effort: funding error does not fail quote fetch.
	okx.fundingURL = okxSrv.URL + "/missing"
	if _, err := okx.Fetch(context.Background(), "NVDAUSDT.P", now); err != nil {
		t.Fatalf("funding failure must not fail quote fetch: %v", err)
	}
}

func TestOKXFuturesWSSubscribePingPongAndFallback(t *testing.T) {
	// Blocked Binance Futures WS returns HTTP 451.
	blockedBinance := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
		_, _ = w.Write([]byte(`{"code":451,"msg":"restricted location"}`))
	}))
	defer blockedBinance.Close()

	var gotSubscribe atomic.Bool
	var gotTextPing atomic.Bool

	okxWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, br, err := upgradeTestWS(w, r)
		if err != nil {
			return
		}
		defer conn.Close()

		// First client frame must be subscribe JSON for TSLA-USDT-SWAP.
		op, payload, rErr := readClientFrame(br)
		if rErr != nil {
			return
		}
		if op == 0x1 && strings.Contains(string(payload), `"op":"subscribe"`) &&
			strings.Contains(string(payload), `"channel":"tickers"`) &&
			strings.Contains(string(payload), `"instId":"TSLA-USDT-SWAP"`) {
			gotSubscribe.Store(true)
		}
		// Send ack, plain text pong, then live tick.
		_ = writeServerFrame(conn, 0x1, []byte(`{"event":"subscribe","arg":{"channel":"tickers","instId":"TSLA-USDT-SWAP"}}`))
		_ = writeServerFrame(conn, 0x1, []byte("pong"))
		_ = writeServerFrame(conn, 0x1, []byte(`{"arg":{"channel":"tickers","instId":"TSLA-USDT-SWAP"},"data":[{"instType":"SWAP","instId":"TSLA-USDT-SWAP","last":"255.40","open24h":"250.00","ts":"1796979600000"}]}`))

		// Wait for plain text "ping" keepalive from client and reply "pong".
		for {
			op, p, err := readClientFrame(br)
			if err != nil {
				return
			}
			if op == 0x1 && string(p) == "ping" {
				gotTextPing.Store(true)
				_ = writeServerFrame(conn, 0x1, []byte("pong"))
			}
		}
	}))
	defer okxWS.Close()

	bnURL := "ws" + strings.TrimPrefix(blockedBinance.URL, "http") + "/stream"
	okxURL := "ws" + strings.TrimPrefix(okxWS.URL, "http") + "/ws/v5/public"

	e := New(time.Minute, &http.Client{})
	e.SetFetcher(&fakeFetcher{fail: map[string]bool{}})
	e.SetSymbols([]string{"TSLAUSDT.P"})
	e.wsPingInterval = 25 * time.Millisecond
	e.wsReadTimeout = 2 * time.Second
	e.wsBackoffInit = 20 * time.Millisecond
	e.wsBackoffMax = 50 * time.Millisecond
	e.wsPublishGap = 10 * time.Millisecond
	e.SetFuturesWSEndpoints([]string{bnURL})
	e.SetOKXFuturesWSEndpoints([]string{okxURL})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.runFuturesStream(ctx)

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		snap := e.Snapshot()
		if q, ok := snap.Quote("TSLAUSDT.P"); ok && q.Price == 255.4 && gotTextPing.Load() && snap.WSConnected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	snap := e.Snapshot()
	q, ok := snap.Quote("TSLAUSDT.P")
	if !ok || q.Price != 255.4 || q.ReferencePrice != 250.0 || q.Exchange != "OKX Futures" {
		t.Fatalf("unexpected OKX WS tick quote: ok=%v quote=%+v", ok, q)
	}
	if !gotSubscribe.Load() {
		t.Error("OKX WS client did not send valid subscribe frame")
	}
	if !gotTextPing.Load() {
		t.Error("OKX WS client did not send plain text ping keepalive")
	}
	if !snap.WSConnected || snap.WSReconnecting {
		t.Fatalf("expected WSConnected=true WSReconnecting=false, got %+v", snap)
	}

	// Unit test pong ignoring directly.
	if _, ok := parseOKXFuturesTickerMessage([]byte("pong"), time.Now()); ok {
		t.Error("expected plain text pong to be ignored")
	}
}
