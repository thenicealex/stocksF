package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	wsDefaultPing        = 20 * time.Second
	wsDefaultReadTimeout = 45 * time.Second
	wsDefaultBackoffInit = 1 * time.Second
	wsDefaultBackoffMax  = 30 * time.Second
	wsDefaultPublishGap  = 250 * time.Millisecond
	wsHistoryRefreshTTL  = 10 * time.Minute
)

// defaultBinanceWSEndpoints prefers Binance's public market-data mirror
// (companion to data-api.binance.vision) and falls back to the main stream
// host if needed.
var defaultBinanceWSEndpoints = []string{
	"wss://data-stream.binance.vision/stream",
	"wss://stream.binance.com:9443/stream",
}

// defaultBinanceFuturesWSEndpoints connects to Binance USD-M Futures public
// combined ticker stream for *.P perpetual contracts.
var defaultBinanceFuturesWSEndpoints = []string{
	"wss://fstream.binance.com/stream",
}

// defaultOKXFuturesWSEndpoints is the public WebSocket fallback for *.P
// perpetual contracts when Binance Futures WS fails or is geo-blocked.
var defaultOKXFuturesWSEndpoints = []string{
	"wss://ws.okx.com:8443/ws/v5/public",
}

// isStreamableCrypto reports whether symbol is a Binance-style *USDT pair
// supported by the public WebSocket ticker stream.
func isStreamableCrypto(symbol string) bool {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	return strings.HasSuffix(s, "USDT") && len(s) > len("USDT")
}

// binanceStreamURL appends ?streams=btcusdt@ticker/ethusdt@ticker to base.
func binanceStreamURL(base string, symbols []string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid websocket endpoint %q", base)
	}
	streams := make([]string, 0, len(symbols))
	seen := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		if !isStreamableCrypto(sym) {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(sym))
		if seen[key] {
			continue
		}
		seen[key] = true
		streams = append(streams, key+"@ticker")
	}
	if len(streams) == 0 {
		return "", errors.New("no streamable crypto symbols")
	}
	q := u.Query()
	q.Set("streams", strings.Join(streams, "/"))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// binanceFuturesStreamURL appends ?streams=btcusdt@ticker for *.P symbols.
func binanceFuturesStreamURL(base string, symbols []string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid futures websocket endpoint %q", base)
	}
	streams := make([]string, 0, len(symbols))
	seen := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		if !IsCryptoFutures(sym) {
			continue
		}
		key := strings.ToLower(CryptoFuturesBaseSymbol(sym))
		if seen[key] {
			continue
		}
		seen[key] = true
		streams = append(streams, key+"@ticker")
	}
	if len(streams) == 0 {
		return "", errors.New("no streamable crypto futures symbols")
	}
	q := u.Query()
	q.Set("streams", strings.Join(streams, "/"))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// wsTick is one parsed real-time price update from Binance or OKX streams.
type wsTick struct {
	Symbol    string
	Price     float64
	Open24h   float64
	ChangePct float64
	HasPct    bool
	Time      time.Time
	Exchange  string
}

func parseBinanceTickerMessage(raw []byte, fallbackNow time.Time) (wsTick, bool) {
	var envelope struct {
		Stream string          `json:"stream"`
		Data   json.RawMessage `json:"data"`
	}
	payload := raw
	if json.Unmarshal(raw, &envelope) == nil && len(envelope.Data) > 0 {
		payload = envelope.Data
	}
	var msg struct {
		Symbol    string `json:"s"`
		Close     string `json:"c"`
		Open      string `json:"o"`
		ChangePct string `json:"P"`
		EventTime int64  `json:"E"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return wsTick{}, false
	}
	sym := strings.ToUpper(strings.TrimSpace(msg.Symbol))
	if !isStreamableCrypto(sym) {
		return wsTick{}, false
	}
	price, err := strconv.ParseFloat(strings.TrimSpace(msg.Close), 64)
	if err != nil || !validPrice(price) {
		return wsTick{}, false
	}
	var open24h float64
	if o, oErr := strconv.ParseFloat(strings.TrimSpace(msg.Open), 64); oErr == nil && validPrice(o) {
		open24h = o
	}
	var pct float64
	hasPct := false
	if msg.ChangePct != "" {
		if v, pErr := strconv.ParseFloat(strings.TrimSpace(msg.ChangePct), 64); pErr == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			pct = v
			hasPct = true
		}
	}
	at := fallbackNow
	if msg.EventTime > 0 {
		at = time.UnixMilli(msg.EventTime).UTC()
	}
	return wsTick{
		Symbol:    sym,
		Price:     price,
		Open24h:   open24h,
		ChangePct: pct,
		HasPct:    hasPct,
		Time:      at,
	}, true
}

func parseBinanceFuturesTickerMessage(raw []byte, fallbackNow time.Time) (wsTick, bool) {
	tick, ok := parseBinanceTickerMessage(raw, fallbackNow)
	if !ok {
		return wsTick{}, false
	}
	tick.Symbol = tick.Symbol + ".P"
	tick.Exchange = "Binance Futures"
	return tick, true
}

func okxSwapInstIDToSymbol(instID string) (string, bool) {
	s := strings.ToUpper(strings.TrimSpace(instID))
	if !strings.HasSuffix(s, "-USDT-SWAP") {
		return "", false
	}
	base := strings.TrimSuffix(s, "-USDT-SWAP")
	if base == "" {
		return "", false
	}
	return base + "USDT.P", true
}

func buildOKXFuturesSubscribeMessage(symbols []string) ([]byte, error) {
	args := make([]map[string]string, 0, len(symbols))
	seen := make(map[string]bool, len(symbols))
	for _, sym := range symbols {
		if !IsCryptoFutures(sym) {
			continue
		}
		instID := okxSwapInstID(sym)
		if seen[instID] {
			continue
		}
		seen[instID] = true
		args = append(args, map[string]string{
			"channel": "tickers",
			"instId":  instID,
		})
	}
	if len(args) == 0 {
		return nil, errors.New("no streamable crypto futures symbols")
	}
	return json.Marshal(map[string]any{
		"op":   "subscribe",
		"args": args,
	})
}

func parseOKXFuturesTickerMessage(raw []byte, fallbackNow time.Time) (wsTick, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || strings.EqualFold(trimmed, "pong") {
		return wsTick{}, false
	}
	var msg struct {
		Event string `json:"event"`
		Arg   struct {
			Channel string `json:"channel"`
			InstID  string `json:"instId"`
		} `json:"arg"`
		Data []struct {
			InstID  string `json:"instId"`
			Last    string `json:"last"`
			Open24h string `json:"open24h"`
			SodUtc0 string `json:"sodUtc0"`
			TS      string `json:"ts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return wsTick{}, false
	}
	if msg.Event != "" || len(msg.Data) == 0 {
		return wsTick{}, false
	}
	if msg.Arg.Channel != "" && msg.Arg.Channel != "tickers" {
		return wsTick{}, false
	}
	d := msg.Data[0]
	instID := d.InstID
	if instID == "" {
		instID = msg.Arg.InstID
	}
	sym, ok := okxSwapInstIDToSymbol(instID)
	if !ok {
		return wsTick{}, false
	}
	price, err := strconv.ParseFloat(strings.TrimSpace(d.Last), 64)
	if err != nil || !validPrice(price) {
		return wsTick{}, false
	}
	var open24h float64
	if o, oErr := strconv.ParseFloat(strings.TrimSpace(d.Open24h), 64); oErr == nil && validPrice(o) {
		open24h = o
	} else if s, sErr := strconv.ParseFloat(strings.TrimSpace(d.SodUtc0), 64); sErr == nil && validPrice(s) {
		open24h = s
	}
	at := fallbackNow
	if ms, tErr := strconv.ParseInt(strings.TrimSpace(d.TS), 10, 64); tErr == nil && ms > 0 {
		at = time.UnixMilli(ms).UTC()
	}
	return wsTick{
		Symbol:   sym,
		Price:    price,
		Open24h:  open24h,
		Time:     at,
		Exchange: "OKX Futures",
	}, true
}

// ---- Engine WebSocket lifecycle -------------------------------------------

// sameFuturesWSSymbolSet reports whether two symbol lists contain the exact
// same set of USDT-margined perpetual futures symbols (ignoring order).
func sameFuturesWSSymbolSet(a, b []string) bool {
	setA := make(map[string]struct{})
	for _, s := range a {
		if IsCryptoFutures(s) {
			setA[s] = struct{}{}
		}
	}
	seenB := make(map[string]struct{}, len(setA))
	for _, s := range b {
		if !IsCryptoFutures(s) {
			continue
		}
		if _, ok := seenB[s]; ok {
			continue
		}
		seenB[s] = struct{}{}
		if _, ok := setA[s]; !ok {
			return false
		}
	}
	return len(seenB) == len(setA)
}

// sameWSSymbolSet reports whether two symbol lists contain the exact same set
// of streamable crypto symbols (ignoring order), so pure watchlist reorders
// do not tear down and reconnect the live WebSocket stream.
func sameWSSymbolSet(a, b []string) bool {
	setA := make(map[string]struct{})
	for _, s := range a {
		if isStreamableCrypto(s) {
			setA[s] = struct{}{}
		}
	}
	seenB := make(map[string]struct{}, len(setA))
	for _, s := range b {
		if !isStreamableCrypto(s) {
			continue
		}
		if _, ok := seenB[s]; ok {
			continue
		}
		seenB[s] = struct{}{}
		if _, ok := setA[s]; !ok {
			return false
		}
	}
	return len(seenB) == len(setA)
}

func (e *Engine) wsCryptoSymbols() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]string, 0, len(e.symbols))
	for _, sym := range e.symbols {
		if isStreamableCrypto(sym) {
			out = append(out, sym)
		}
	}
	return out
}

func (e *Engine) wsFuturesSymbols() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]string, 0, len(e.symbols))
	for _, sym := range e.symbols {
		if IsCryptoFutures(sym) {
			out = append(out, sym)
		}
	}
	return out
}

func (e *Engine) currentProxyFunc() func(*http.Request) (*url.URL, error) {
	e.mu.RLock()
	sw := e.switcher
	client := e.client
	e.mu.RUnlock()
	if sw != nil {
		sw.mu.RLock()
		rt := sw.current
		sw.mu.RUnlock()
		if tr, ok := rt.(*http.Transport); ok {
			return tr.Proxy
		}
	}
	if client != nil {
		if tr, ok := client.Transport.(*http.Transport); ok {
			return tr.Proxy
		}
	}
	return nil
}

// signalWS nudges both spot and futures WebSocket goroutines to re-evaluate
// symbols, proxy, or sleep state immediately.
func (e *Engine) signalWS() {
	e.signalSpotWS()
	e.signalFuturesWS()
}

func (e *Engine) signalSpotWS() {
	if e.wsReload == nil {
		return
	}
	select {
	case e.wsReload <- struct{}{}:
	default:
	}
}

func (e *Engine) signalFuturesWS() {
	if e.wsFuturesReload == nil {
		return
	}
	select {
	case e.wsFuturesReload <- struct{}{}:
	default:
	}
}

// SetWSEndpoints overrides Binance's default spot WebSocket endpoints. Empty
// slice disables spot WebSocket streaming; unit tests point it at a local
// httptest server.
func (e *Engine) SetWSEndpoints(urls []string) {
	e.mu.Lock()
	e.wsEndpoints = append([]string(nil), urls...)
	e.wsEndpointsSet = true
	e.mu.Unlock()
	e.signalSpotWS()
}

// SetFuturesWSEndpoints overrides Binance USD-M Futures WebSocket endpoints.
func (e *Engine) SetFuturesWSEndpoints(urls []string) {
	e.mu.Lock()
	e.wsFuturesEndpoints = append([]string(nil), urls...)
	e.wsFuturesEndpointsSet = true
	e.mu.Unlock()
	e.signalFuturesWS()
}

// SetOKXFuturesWSEndpoints overrides OKX public WebSocket fallback endpoints
// for *.P perpetual contracts.
func (e *Engine) SetOKXFuturesWSEndpoints(urls []string) {
	e.mu.Lock()
	e.wsOKXFuturesEndpoints = append([]string(nil), urls...)
	e.wsOKXFuturesEndpointsSet = true
	e.mu.Unlock()
	e.signalFuturesWS()
}

func (e *Engine) binanceFuturesCoolingDown(now time.Time) bool {
	e.mu.RLock()
	f := e.fetcher
	e.mu.RUnlock()
	var chain *Chain
	switch t := f.(type) {
	case *Chain:
		chain = t
	case *HTTPFetcher:
		chain = t.getChain()
	}
	if chain == nil {
		return false
	}
	for _, p := range chain.providerList() {
		if bf, ok := p.(*BinanceFuturesProvider); ok {
			return bf.isCoolingDown(now)
		}
	}
	return false
}

func (e *Engine) runCryptoStream(ctx context.Context) {
	e.runBinanceStream(ctx, false)
}

func (e *Engine) runFuturesStream(ctx context.Context) {
	reloadCh := e.wsFuturesReload
	backoff := e.wsBackoffInit
	if backoff <= 0 {
		backoff = wsDefaultBackoffInit
	}
	maxBackoff := e.wsBackoffMax
	if maxBackoff <= 0 {
		maxBackoff = wsDefaultBackoffMax
	}
	binanceIdx := 0
	okxIdx := 0
	preferOKX := false

	for {
		if ctx.Err() != nil {
			e.setWSStateFor(true, false, false)
			return
		}
		for {
			select {
			case <-reloadCh:
			default:
				goto futuresStateReady
			}
		}
	futuresStateReady:
		e.mu.RLock()
		suspended := e.suspended
		wsEnabled := e.wsEnabled
		customFetcher := e.customFetcher
		binanceEndpoints := e.wsFuturesEndpoints
		binanceSet := e.wsFuturesEndpointsSet
		okxEndpoints := e.wsOKXFuturesEndpoints
		okxSet := e.wsOKXFuturesEndpointsSet
		e.mu.RUnlock()

		if suspended || !wsEnabled || (customFetcher && !binanceSet && !okxSet) || (len(binanceEndpoints) == 0 && len(okxEndpoints) == 0) {
			e.setWSStateFor(true, false, false)
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				continue
			}
		}

		syms := e.wsFuturesSymbols()
		if len(syms) == 0 {
			e.setWSStateFor(true, false, false)
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				continue
			}
		}

		cooling := e.binanceFuturesCoolingDown(time.Now())
		useOKX := len(okxEndpoints) > 0 && (len(binanceEndpoints) == 0 || cooling || preferOKX)

		if useOKX {
			streamURL := okxEndpoints[okxIdx%len(okxEndpoints)]
			okxIdx++
			dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
			conn, err := dialWS(dialCtx, streamURL, e.currentProxyFunc())
			cancelDial()
			if err == nil {
				subFrame, sErr := buildOKXFuturesSubscribeMessage(syms)
				if sErr == nil {
					err = conn.WriteText(subFrame)
				} else {
					err = sErr
				}
				if err != nil {
					_ = conn.Close()
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					e.setWSStateFor(true, false, false)
					return
				}
				if !cooling && len(binanceEndpoints) > 0 {
					preferOKX = false
				}
				e.setWSStateFor(true, false, true)
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					e.setWSStateFor(true, false, false)
					return
				case <-reloadCh:
					timer.Stop()
					backoff = e.wsBackoffInit
					if backoff <= 0 {
						backoff = wsDefaultBackoffInit
					}
				case <-timer.C:
					backoff = min(backoff*2, maxBackoff)
				}
				continue
			}

			backoff = e.wsBackoffInit
			if backoff <= 0 {
				backoff = wsDefaultBackoffInit
			}
			e.setWSStateFor(true, true, false)
			reloaded := e.serveOKXWSConn(ctx, conn, reloadCh)
			_ = conn.Close()
			if ctx.Err() != nil {
				e.setWSStateFor(true, false, false)
				return
			}
			if reloaded {
				continue
			}
			if !e.binanceFuturesCoolingDown(time.Now()) && len(binanceEndpoints) > 0 {
				preferOKX = false
			}
			e.setWSStateFor(true, false, true)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				e.setWSStateFor(true, false, false)
				return
			case <-reloadCh:
				timer.Stop()
			case <-timer.C:
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		// Binance Futures primary path.
		base := binanceEndpoints[binanceIdx%len(binanceEndpoints)]
		binanceIdx++
		streamURL, err := binanceFuturesStreamURL(base, syms)
		if err != nil {
			if len(okxEndpoints) > 0 {
				preferOKX = true
				continue
			}
			e.setWSStateFor(true, false, false)
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				continue
			}
		}

		dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
		conn, err := dialWS(dialCtx, streamURL, e.currentProxyFunc())
		cancelDial()
		if err != nil {
			if ctx.Err() != nil {
				e.setWSStateFor(true, false, false)
				return
			}
			if len(okxEndpoints) > 0 {
				// Fall straight through to OKX public WS without waiting for backoff.
				preferOKX = true
				continue
			}
			e.setWSStateFor(true, false, true)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				e.setWSStateFor(true, false, false)
				return
			case <-reloadCh:
				timer.Stop()
				backoff = e.wsBackoffInit
				if backoff <= 0 {
					backoff = wsDefaultBackoffInit
				}
			case <-timer.C:
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		backoff = e.wsBackoffInit
		if backoff <= 0 {
			backoff = wsDefaultBackoffInit
		}
		e.setWSStateFor(true, true, false)
		reloaded := e.serveWSConnFor(ctx, conn, true, reloadCh)
		_ = conn.Close()
		if ctx.Err() != nil {
			e.setWSStateFor(true, false, false)
			return
		}
		if reloaded {
			continue
		}
		if len(okxEndpoints) > 0 {
			preferOKX = true
			continue
		}
		e.setWSStateFor(true, false, true)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			e.setWSStateFor(true, false, false)
			return
		case <-reloadCh:
			timer.Stop()
		case <-timer.C:
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

func (e *Engine) serveOKXWSConn(ctx context.Context, conn *wsConn, reloadCh <-chan struct{}) (reloaded bool) {
	pingInterval := e.wsPingInterval
	if pingInterval <= 0 {
		pingInterval = wsDefaultPing
	}
	readTimeout := e.wsReadTimeout
	if readTimeout <= 0 {
		readTimeout = wsDefaultReadTimeout
	}

	done := make(chan struct{})
	var reloadFlag sync.Mutex
	wasReload := false

	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				_ = conn.Close()
				return
			case <-reloadCh:
				reloadFlag.Lock()
				wasReload = true
				reloadFlag.Unlock()
				_ = conn.Close()
				return
			case <-ticker.C:
				// OKX public WS uses plain text "ping" / "pong" keepalive.
				if err := conn.WriteText([]byte("ping")); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	defer close(done)
	for {
		msg, err := conn.ReadMessage(readTimeout)
		if err != nil {
			reloadFlag.Lock()
			r := wasReload
			reloadFlag.Unlock()
			return r
		}
		if tick, ok := parseOKXFuturesTickerMessage(msg, time.Now()); ok {
			e.applyLiveTick(tick)
		}
	}
}

func (e *Engine) runBinanceStream(ctx context.Context, futures bool) {
	reloadCh := e.wsReload
	if futures {
		reloadCh = e.wsFuturesReload
	}
	backoff := e.wsBackoffInit
	if backoff <= 0 {
		backoff = wsDefaultBackoffInit
	}
	maxBackoff := e.wsBackoffMax
	if maxBackoff <= 0 {
		maxBackoff = wsDefaultBackoffMax
	}
	endpointIdx := 0

	for {
		if ctx.Err() != nil {
			e.setWSStateFor(futures, false, false)
			return
		}
		// Drain any pending reload notification before reading the latest
		// symbols/proxy/suspended state, so a signal queued before connecting
		// does not immediately tear down the fresh connection.
		for {
			select {
			case <-reloadCh:
			default:
				goto stateReady
			}
		}
	stateReady:
		e.mu.RLock()
		suspended := e.suspended
		wsEnabled := e.wsEnabled
		customFetcher := e.customFetcher
		endpoints := e.wsEndpoints
		endpointsSet := e.wsEndpointsSet
		if futures {
			endpoints = e.wsFuturesEndpoints
			endpointsSet = e.wsFuturesEndpointsSet
		}
		e.mu.RUnlock()

		// Custom test fetchers stay offline unless the test explicitly
		// configured local WebSocket endpoints via SetWSEndpoints / SetFuturesWSEndpoints.
		if suspended || !wsEnabled || (customFetcher && !endpointsSet) || len(endpoints) == 0 {
			e.setWSStateFor(futures, false, false)
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				continue
			}
		}

		var syms []string
		if futures {
			syms = e.wsFuturesSymbols()
		} else {
			syms = e.wsCryptoSymbols()
		}
		if len(syms) == 0 {
			e.setWSStateFor(futures, false, false)
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				continue
			}
		}

		base := endpoints[endpointIdx%len(endpoints)]
		endpointIdx++
		var streamURL string
		var err error
		if futures {
			streamURL, err = binanceFuturesStreamURL(base, syms)
		} else {
			streamURL, err = binanceStreamURL(base, syms)
		}
		if err != nil {
			e.setWSStateFor(futures, false, false)
			select {
			case <-ctx.Done():
				return
			case <-reloadCh:
				continue
			}
		}

		dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
		conn, err := dialWS(dialCtx, streamURL, e.currentProxyFunc())
		cancelDial()
		if err != nil {
			if ctx.Err() != nil {
				e.setWSStateFor(futures, false, false)
				return
			}
			e.setWSStateFor(futures, false, true)
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				e.setWSStateFor(futures, false, false)
				return
			case <-reloadCh:
				timer.Stop()
				backoff = e.wsBackoffInit
				if backoff <= 0 {
					backoff = wsDefaultBackoffInit
				}
			case <-timer.C:
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		// Connected! Reset backoff and stream until drop, timeout, or reload.
		backoff = e.wsBackoffInit
		if backoff <= 0 {
			backoff = wsDefaultBackoffInit
		}
		e.setWSStateFor(futures, true, false)
		reloaded := e.serveWSConnFor(ctx, conn, futures, reloadCh)
		_ = conn.Close()

		if ctx.Err() != nil {
			e.setWSStateFor(futures, false, false)
			return
		}
		if reloaded {
			continue
		}
		e.setWSStateFor(futures, false, true)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			e.setWSStateFor(futures, false, false)
			return
		case <-reloadCh:
			timer.Stop()
		case <-timer.C:
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

func (e *Engine) serveWSConnFor(ctx context.Context, conn *wsConn, futures bool, reloadCh <-chan struct{}) (reloaded bool) {
	pingInterval := e.wsPingInterval
	if pingInterval <= 0 {
		pingInterval = wsDefaultPing
	}
	readTimeout := e.wsReadTimeout
	if readTimeout <= 0 {
		readTimeout = wsDefaultReadTimeout
	}

	done := make(chan struct{})
	var reloadFlag sync.Mutex
	wasReload := false

	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				_ = conn.Close()
				return
			case <-reloadCh:
				reloadFlag.Lock()
				wasReload = true
				reloadFlag.Unlock()
				_ = conn.Close()
				return
			case <-ticker.C:
				if err := conn.WritePing([]byte("ping")); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	defer close(done)
	for {
		msg, err := conn.ReadMessage(readTimeout)
		if err != nil {
			reloadFlag.Lock()
			r := wasReload
			reloadFlag.Unlock()
			return r
		}
		var (
			tick wsTick
			ok   bool
		)
		if futures {
			tick, ok = parseBinanceFuturesTickerMessage(msg, time.Now())
		} else {
			tick, ok = parseBinanceTickerMessage(msg, time.Now())
		}
		if ok {
			e.applyLiveTick(tick)
		}
	}
}

func (e *Engine) setWSState(connected, reconnecting bool) {
	e.setWSStateFor(false, connected, reconnecting)
}

func (e *Engine) setWSStateFor(futures, connected, reconnecting bool) {
	e.mu.Lock()
	if futures {
		e.wsFuturesConnected = connected
		e.wsFuturesReconnecting = reconnecting
	} else {
		e.wsSpotConnected = connected
		e.wsSpotReconnecting = reconnecting
	}
	nextConnected := e.wsSpotConnected || e.wsFuturesConnected
	nextReconnecting := e.wsSpotReconnecting || e.wsFuturesReconnecting
	changed := e.wsConnected != nextConnected || e.wsReconnecting != nextReconnecting
	e.wsConnected = nextConnected
	e.wsReconnecting = nextReconnecting
	e.snap.WSConnected = nextConnected
	e.snap.WSReconnecting = nextReconnecting
	if !changed {
		e.mu.Unlock()
		return
	}
	e.enqueuePublishLocked(true)
	e.mu.Unlock()
	e.drainPublications()
}

func (e *Engine) applyLiveTick(tick wsTick) {
	now := time.Now()
	if tick.Time.IsZero() {
		tick.Time = now
	}
	publishGap := e.wsPublishGap
	if publishGap <= 0 {
		publishGap = wsDefaultPublishGap
	}

	e.mu.Lock()
	if e.wsLastTick == nil {
		e.wsLastTick = make(map[string]time.Time)
	}
	e.wsLastTick[tick.Symbol] = now

	defaultExchange := "Binance"
	if tick.Exchange != "" {
		defaultExchange = tick.Exchange
	} else if IsCryptoFutures(tick.Symbol) {
		defaultExchange = "Binance Futures"
	}
	q, existed := e.snap.BySymbol[tick.Symbol]
	if !existed {
		ref := tick.Open24h
		if !validPrice(ref) {
			ref = tick.Price
		}
		q = buildQuote(tick.Symbol, tick.Price, ref, NewSeries([]Point{{Time: tick.Time, Value: tick.Price}}), now)
		q.Exchange = defaultExchange
		q.Session = SessionRegular
	} else {
		q = cloneQuoteShallow(q)
		q.Price = tick.Price
		if validPrice(tick.Open24h) {
			q.ReferencePrice = tick.Open24h
		}
		if tick.HasPct {
			q.ChangePct = tick.ChangePct
			if q.ReferencePrice > 0 {
				q.Change = q.Price - q.ReferencePrice
			}
		} else if q.ReferencePrice > 0 {
			q.Change = q.Price - q.ReferencePrice
			q.ChangePct = q.Change / q.ReferencePrice * 100
		}
		q.Updated = now
		q.Stale = false
		q.Err = ""
		q.Session = SessionRegular
		if q.Exchange == "" {
			q.Exchange = defaultExchange
		}
		if q.History == nil {
			q.History = make(map[string]Series)
		}
		day := trimLiveRange1D(withLiveTick(q.History[Range1D], tick.Price, tick.Time), now)
		q.History[Range1D] = day
		if len(day.Points) >= 2 {
			q.Sparkline = day.Downsample(32)
		}
	}

	if e.snap.BySymbol == nil {
		e.snap.BySymbol = make(map[string]Quote)
	}
	e.snap.BySymbol[tick.Symbol] = q

	// Keep Quotes slice in watchlist order.
	quotes := make([]Quote, 0, len(e.watchlist))
	for _, sym := range e.watchlist {
		if item, ok := e.snap.BySymbol[sym]; ok {
			quotes = append(quotes, item)
		}
	}
	e.snap.Quotes = quotes
	e.snap.Updated = now
	e.snap.Offline = false
	e.snap.WSConnected = e.wsConnected
	e.snap.WSReconnecting = e.wsReconnecting

	shouldPublish := now.Sub(e.wsLastPublish) >= publishGap
	if shouldPublish {
		e.wsLastPublish = now
		e.enqueuePublishLocked(true)
	}
	e.mu.Unlock()

	if shouldPublish {
		e.drainPublications()
	}
}
