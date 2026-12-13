package market

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

// SetSmartPower toggles closed-market polling slowdown and sleep/wake pause.
// Turning it off also clears any sleep-induced suspension.
func (e *Engine) SetSmartPower(enabled bool) {
	e.mu.Lock()
	e.smartPower = enabled
	if !enabled {
		e.suspended = false
	}
	e.mu.Unlock()
	e.signalInterval()
	e.signalWS()
}

// SmartPower reports whether smart power saving is enabled.
func (e *Engine) SmartPower() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.smartPower
}

// SetWSEnabled toggles live Binance WebSocket streaming. When disabled the
// sockets close and the engine falls back to REST polling.
func (e *Engine) SetWSEnabled(enabled bool) {
	e.mu.Lock()
	changed := e.wsEnabled != enabled
	e.wsEnabled = enabled
	e.mu.Unlock()
	if changed {
		e.signalWS()
	}
}

// WSEnabled reports whether Binance WebSocket streaming is enabled.
func (e *Engine) WSEnabled() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.wsEnabled
}

// NetworkProbeResult holds per-provider reachability and latency.
type NetworkProbeResult struct {
	YahooLatency   time.Duration
	YahooErr       error
	BinanceLatency time.Duration
	BinanceErr     error
}

var (
	probeYahooURL   = "https://query1.finance.yahoo.com/v8/finance/chart/AAPL?range=1d&interval=1d"
	probeBinanceURL = "https://data-api.binance.vision/api/v3/ping"
)

// ProbeNetwork concurrently tests Yahoo Finance and Binance through the
// engine's current proxy-aware client without blocking the caller's UI.
func (e *Engine) ProbeNetwork(ctx context.Context) NetworkProbeResult {
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	client := e.HTTPClient()
	var res NetworkProbeResult
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res.YahooLatency, res.YahooErr = probeURL(probeCtx, client, probeYahooURL)
	}()
	go func() {
		defer wg.Done()
		res.BinanceLatency, res.BinanceErr = probeURL(probeCtx, client, probeBinanceURL)
	}()
	wg.Wait()
	return res
}

func probeURL(ctx context.Context, client *http.Client, rawURL string) (time.Duration, error) {
	if client == nil {
		client = DefaultHTTPClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return elapsed, &statusError{Code: resp.StatusCode}
	}
	return elapsed, nil
}
