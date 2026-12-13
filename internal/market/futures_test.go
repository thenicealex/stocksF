package market

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCryptoFuturesNormalizationAndMetadata(t *testing.T) {
	cases := map[string]string{
		"BTCUSDT.P":    "BTCUSDT.P",
		"btcusdt.p":    "BTCUSDT.P",
		"btc-perp":     "BTCUSDT.P",
		"BTC_PERP":     "BTCUSDT.P",
		"BTCUSDT-PERP": "BTCUSDT.P",
		"ETHUSDTPERP":  "ETHUSDT.P",
		"btc.p":        "BTCUSDT.P",
		"sol.p":        "SOLUSDT.P",
		"avax-perp":    "AVAXUSDT.P",
	}
	for in, want := range cases {
		if got := NormalizeSymbol(in); got != want {
			t.Errorf("NormalizeSymbol(%q) = %q, want %q", in, got, want)
		}
		if !IsCryptoFutures(want) {
			t.Errorf("IsCryptoFutures(%q) = false, want true", want)
		}
		if Classify(want) != CategoryCrypto {
			t.Errorf("Classify(%q) = %q, want %q", want, Classify(want), CategoryCrypto)
		}
		if Currency(want) != "USDT" {
			t.Errorf("Currency(%q) = %q, want USDT", want, Currency(want))
		}
	}
	if IsCryptoFutures("BTCUSDT") || IsCryptoFutures("AAPL") || IsCryptoFutures("USDT.P") {
		t.Fatal("non-futures symbols must not match IsCryptoFutures")
	}
	if got := DisplayName("AVAXUSDT.P"); got != "AVAX / USDT Perp" {
		t.Fatalf("DisplayName(AVAXUSDT.P) = %q, want AVAX / USDT Perp", got)
	}
}

func TestCryptoFuturesProvidersAndFallbackChain(t *testing.T) {
	c := NewChain(&http.Client{})
	provs := c.providersFor("BTCUSDT.P")
	if len(provs) < 2 || provs[0].Name() != providerBinanceFutures || provs[1].Name() != providerOKXFutures {
		t.Fatalf("providersFor(BTCUSDT.P) = %v, want [%s, %s]", provs, providerBinanceFutures, providerOKXFutures)
	}

	now := time.Unix(1700000000, 0).UTC()
	t1 := now.Add(-2 * time.Hour).UnixMilli()
	t2 := now.Add(-1 * time.Hour).UnixMilli()

	// Binance Futures happy path.
	binanceClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Host, "fapi.binance.com") || r.URL.Query().Get("symbol") != "BTCUSDT" {
			t.Errorf("unexpected binance futures request: %s", r.URL)
		}
		body := `[[` + int64Str(t1) + `,"95000","95500","94800","95200"],[` + int64Str(t2) + `,"95200","96500","95100","96400"]]`
		return jsonResponse(body), nil
	})}
	bf := &BinanceFuturesProvider{client: binanceClient}
	q, err := bf.Fetch(context.Background(), "BTCUSDT.P", now)
	if err != nil {
		t.Fatalf("BinanceFuturesProvider.Fetch: %v", err)
	}
	if q.Symbol != "BTCUSDT.P" || q.Price != 96400 || q.Exchange != "Binance Futures" || q.Category != CategoryCrypto {
		t.Fatalf("unexpected binance futures quote: %+v", q)
	}

	// OKX Futures backup parsing (reverse chronological response).
	okxClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Host, "okx.com") || r.URL.Query().Get("instId") != "SOL-USDT-SWAP" {
			t.Errorf("unexpected okx futures request: %s", r.URL)
		}
		body := `{"code":"0","msg":"","data":[["` + int64Str(t2) + `","185","190","184","188"],["` + int64Str(t1) + `","180","186","179","185"]]}`
		return jsonResponse(body), nil
	})}
	okx := &OKXFuturesProvider{client: okxClient}
	q2, err := okx.Fetch(context.Background(), "SOLUSDT.P", now)
	if err != nil {
		t.Fatalf("OKXFuturesProvider.Fetch: %v", err)
	}
	if q2.Symbol != "SOLUSDT.P" || q2.Price != 188 || q2.Exchange != "OKX Futures" {
		t.Fatalf("unexpected okx futures quote: %+v", q2)
	}

	// Futures-only *USDT symbol without .P (e.g. ANTUSDT stock perpetual):
	// Binance Spot returns 400 -> Chain automatically falls back to Binance Futures.
	futuresOnlyClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "data-api.binance.vision") {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       io.NopCloser(strings.NewReader(`{"code":-1121,"msg":"Invalid symbol."}`)),
				Header:     http.Header{},
			}, nil
		}
		if strings.Contains(r.URL.Host, "fapi.binance.com") && r.URL.Query().Get("symbol") == "ANTUSDT" {
			body := `[[` + int64Str(t1) + `,"120.0","122.0","119.0","121.0"],[` + int64Str(t2) + `,"121.0","125.0","120.5","124.5"]]`
			return jsonResponse(body), nil
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	})}
	chain := NewChain(futuresOnlyClient)
	q3, _, err := chain.FetchAt(context.Background(), "ANTUSDT", now)
	if err != nil {
		t.Fatalf("Chain.FetchAt(ANTUSDT) failed: %v", err)
	}
	if q3.Symbol != "ANTUSDT" || q3.Price != 124.5 || q3.Exchange != "Binance Futures" {
		t.Fatalf("unexpected ANTUSDT futures fallback quote: %+v", q3)
	}
}

func TestCryptoFuturesSearchAndWebSocketParsing(t *testing.T) {
	// Direct perp search works even when Yahoo returns empty results.
	emptyYahoo := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(`{"count":0,"quotes":[]}`), nil
	})}
	hits, _, err := SearchSymbols(context.Background(), emptyYahoo, "AVAX-PERP")
	if err != nil || len(hits) == 0 || hits[0].Symbol != "AVAXUSDT.P" || hits[0].Category != CategoryCrypto {
		t.Fatalf("SearchSymbols(AVAX-PERP) = %+v, err %v", hits, err)
	}
	spotHits, _, err := SearchSymbols(context.Background(), emptyYahoo, "ANTUSDT")
	if err != nil || len(spotHits) < 2 || spotHits[0].Symbol != "ANTUSDT" || spotHits[1].Symbol != "ANTUSDT.P" {
		t.Fatalf("SearchSymbols(ANTUSDT) = %+v, err %v", spotHits, err)
	}

	streamURL, err := binanceFuturesStreamURL("wss://fstream.binance.com/stream", []string{"BTCUSDT.P", "ETHUSDT.P", "BTCUSDT"})
	if err != nil {
		t.Fatalf("binanceFuturesStreamURL: %v", err)
	}
	if !strings.Contains(streamURL, "btcusdt%40ticker%2Fethusdt%40ticker") && !strings.Contains(streamURL, "btcusdt@ticker/ethusdt@ticker") {
		t.Fatalf("unexpected futures stream URL: %s", streamURL)
	}

	raw := []byte(`{"stream":"btcusdt@ticker","data":{"s":"BTCUSDT","c":"97123.5","o":"95000","P":"2.24","E":1700000000000}}`)
	tick, ok := parseBinanceFuturesTickerMessage(raw, time.Now())
	if !ok || tick.Symbol != "BTCUSDT.P" || tick.Price != 97123.5 {
		t.Fatalf("parseBinanceFuturesTickerMessage = %+v, ok=%v", tick, ok)
	}

	// Spot BTCUSDT and Perp BTCUSDT.P stay independent in Engine.Snapshot().
	e := New(time.Minute, &http.Client{})
	e.wsPublishGap = time.Millisecond
	e.SetSymbols([]string{"BTCUSDT", "BTCUSDT.P"})
	e.applyLiveTick(wsTick{Symbol: "BTCUSDT", Price: 97000, Open24h: 95000, Time: time.Now()})
	e.applyLiveTick(tick)
	snap := e.Snapshot()
	spot, okS := snap.Quote("BTCUSDT")
	perp, okP := snap.Quote("BTCUSDT.P")
	if !okS || !okP || spot.Price != 97000 || perp.Price != 97123.5 || perp.Exchange != "Binance Futures" {
		t.Fatalf("spot/perp isolation failed: spot=%+v (%v) perp=%+v (%v)", spot, okS, perp, okP)
	}
}

func int64Str(v int64) string {
	return strings.TrimSpace(time.UnixMilli(v).UTC().Format("2006"))[:0] + func(n int64) string {
		if n == 0 {
			return "0"
		}
		var b [20]byte
		i := len(b)
		for n > 0 {
			i--
			b[i] = byte('0' + n%10)
			n /= 10
		}
		return string(b[i:])
	}(v)
}
