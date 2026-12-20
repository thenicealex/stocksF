package market

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"stocksf/internal/config"
)

func TestNewWithProxyAndSetProxy(t *testing.T) {
	e, err := NewWithProxy(time.Minute, config.ProxySystem, "")
	if err != nil {
		t.Fatal(err)
	}
	if e.ProxyState() == "" || e.HTTPClient() == nil {
		t.Fatal("engine must report proxy state and expose its client")
	}
	client := e.HTTPClient()

	if err := e.SetProxy(config.ProxyDirect, ""); err != nil {
		t.Fatal(err)
	}
	if e.ProxyState() != "direct" {
		t.Fatalf("ProxyState = %q, want direct", e.ProxyState())
	}
	if e.HTTPClient() != client {
		t.Fatal("HTTPClient pointer must stay stable across SetProxy (search holds it)")
	}
	if e.Snapshot().ProxyState != "direct" {
		t.Fatal("snapshot must carry the current proxy state")
	}

	if err := e.SetProxy(config.ProxyCustom, "http://127.0.0.1:7890"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(e.ProxyState(), "custom: ") {
		t.Fatalf("custom state = %q", e.ProxyState())
	}
	if err := e.SetProxy(config.ProxyCustom, "gopher://bad"); err == nil {
		t.Fatal("invalid custom proxy must return an error")
	}
	if !strings.HasPrefix(e.ProxyState(), "custom: ") {
		t.Fatal("a rejected proxy must not corrupt the current state")
	}

	// A proxy change clears the escalating throttle so the new route is
	// tried immediately on the next automatic tick.
	e.mu.Lock()
	e.backoffUntil = time.Now().Add(time.Hour)
	e.consecutiveThrottles = 3
	e.mu.Unlock()
	if err := e.SetProxy(config.ProxyDirect, ""); err != nil {
		t.Fatal(err)
	}
	e.mu.RLock()
	cleared := e.backoffUntil.IsZero() && e.consecutiveThrottles == 0
	e.mu.RUnlock()
	if !cleared {
		t.Fatal("SetProxy must clear the backoff")
	}
}

func TestNewWithProxyRejectsBadCustomURL(t *testing.T) {
	if _, err := NewWithProxy(time.Minute, config.ProxyCustom, "not a url"); err == nil {
		t.Fatal("NewWithProxy must reject an invalid custom URL")
	}
}

type diagnosticStub struct{}

func (diagnosticStub) Fetch(context.Context, string) (Quote, error) {
	return Quote{}, errors.New("provider down")
}

func (diagnosticStub) FetchWithDiagnostics(_ context.Context, symbol string) (Quote, []Diagnostic, error) {
	return Quote{}, []Diagnostic{{
		Symbol: symbol, Provider: providerFrankfurter, Status: 429,
		Reason: "HTTP 429 rate limited (429)", At: time.Now(),
	}}, errors.New("provider down")
}

func TestEnginePublishesDiagnosticsAndProxyState(t *testing.T) {
	e, err := NewWithProxy(time.Minute, config.ProxyDirect, "")
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	e.fetcher = diagnosticStub{} // engine's own richer fetcher, not a custom test fetcher
	e.mu.Unlock()
	e.SetSymbols([]string{"AAPL"})
	e.Refresh(context.Background())
	s := e.Snapshot()
	if s.Errors == 0 || !s.Offline || len(s.Diagnostics) == 0 {
		t.Fatalf("failure not reported: %+v", s)
	}
	if s.ProxyState != "direct" || s.Cached {
		t.Fatalf("provenance wrong: %+v", s)
	}
	// Results arrive concurrently, so order is not deterministic.
	foundAAPL := false
	for _, d := range s.Diagnostics {
		if d.Symbol == "AAPL" && d.Status == 429 && d.Reason != "" && !d.At.IsZero() && d.ReasonLabel() != "" {
			foundAAPL = true
		}
		if d.Symbol == "" || d.Reason == "" || d.Provider == "" {
			t.Fatalf("incomplete diagnostic: %+v", d)
		}
	}
	if !foundAAPL {
		t.Fatalf("AAPL failure diagnostic missing: %+v", s.Diagnostics)
	}
}

func TestSetFetcherDefersChainAcrossSetProxy(t *testing.T) {
	e := New(time.Minute, nil)
	f := &fakeFetcher{fail: map[string]bool{}}
	e.SetFetcher(f)
	if err := e.SetProxy(config.ProxyDirect, ""); err != nil {
		t.Fatal(err)
	}
	e.SetSymbols([]string{"AAPL"})
	e.Refresh(context.Background())
	f.mu.Lock()
	calls := f.calls
	f.mu.Unlock()
	if calls == 0 || e.Snapshot().Errors != 0 {
		t.Fatalf("custom fetcher was bypassed (calls=%d): %+v", calls, e.Snapshot())
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.customFetcher {
		t.Fatal("SetFetcher must keep the chain deferred")
	}
}

func TestSearchPlainClientGetsProxyTransport(t *testing.T) {
	plain := &http.Client{Timeout: 6 * time.Second}
	got := proxyAwareSearchClient(plain)
	if got == plain || got.Transport == nil || plain.Transport != nil {
		t.Fatal("a plain caller client must be copied with the proxy transport")
	}
	if got.Timeout != plain.Timeout {
		t.Fatal("the copy must preserve the caller's timeout")
	}
	stub := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse("{}"), nil
	})}
	if proxyAwareSearchClient(stub) != stub {
		t.Fatal("an injected transport must be left alone")
	}
	if proxyAwareSearchClient(nil) != DefaultHTTPClient() {
		t.Fatal("nil client must use the shared proxy-aware client")
	}
}

func TestSearchUsesBrowserHeadersAndRetries(t *testing.T) {
	var headers http.Header
	var hosts []string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		if headers == nil {
			headers = r.Header.Clone()
		}
		if strings.Contains(r.URL.Host, "query1") {
			return fixtureResponse(http.StatusTooManyRequests, "text/html", "Too Many Requests"), nil
		}
		return jsonResponse(`{"count":1,"quotes":[{"symbol":"NVDA","shortname":"NVIDIA Corp.","longname":"NVIDIA Corp.","exchange":"NMS","exchDisp":"NASDAQ","quoteType":"EQUITY","score":999}]}`), nil
	})}
	got, offline, err := SearchSymbols(context.Background(), client, "nvidia")
	if err != nil || offline || len(got) < 1 || got[0].Symbol != "NVDA" {
		t.Fatalf("search = %+v, offline %v, err %v", got, offline, err)
	}
	if len(got) > 1 && got[1].Symbol != "NVDAUSDT.P" {
		t.Fatalf("unexpected secondary search hit: %+v", got)
	}
	if len(hosts) < 2 || !strings.Contains(hosts[0], "query1") || !strings.Contains(hosts[1], "query2") {
		t.Fatalf("search host fallback = %v", hosts)
	}
	if headers.Get("Referer") != "https://finance.yahoo.com/" ||
		headers.Get("Accept") != "application/json,text/plain,*/*" ||
		!strings.Contains(headers.Get("User-Agent"), "Chrome") {
		t.Fatalf("search headers = %v", headers)
	}
}

func TestSearchFallsBackOfflineOnHTMLGeoblock(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return fixtureResponse(http.StatusOK, "text/html", "<!DOCTYPE html>mainland China geoblock"), nil
	})}
	got, offline, err := SearchSymbols(context.Background(), client, "gold")
	if err != nil || !offline || len(got) == 0 || got[0].Symbol != "GC=F" {
		t.Fatalf("HTML geoblock must fall back to LocalSearch: %+v, %v, %v", got, offline, err)
	}
}
