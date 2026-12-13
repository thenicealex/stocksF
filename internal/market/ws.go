package market

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	xproxy "golang.org/x/net/proxy"
)

const (
	wsGUID               = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxFramePayload    = 1 << 20 // 1 MiB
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

// wsTick is one parsed real-time price update from Binance's @ticker or
// @miniTicker stream.
type wsTick struct {
	Symbol    string
	Price     float64
	Open24h   float64
	ChangePct float64
	HasPct    bool
	Time      time.Time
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
	open24h, _ := strconv.ParseFloat(strings.TrimSpace(msg.Open), 64)
	var pct float64
	hasPct := false
	if msg.ChangePct != "" {
		if v, pErr := strconv.ParseFloat(strings.TrimSpace(msg.ChangePct), 64); pErr == nil {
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
	return tick, true
}

// ---- minimal pure-Go RFC 6455 client with proxy support -------------------

type wsConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
}

func dialWS(ctx context.Context, rawURL string, proxyFn func(*http.Request) (*url.URL, error)) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	useTLS := false
	switch strings.ToLower(u.Scheme) {
	case "wss":
		useTLS = true
	case "ws":
	default:
		return nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if useTLS {
			port = "443"
		} else {
			port = "80"
		}
	}
	targetAddr := net.JoinHostPort(host, port)

	var proxyURL *url.URL
	if proxyFn != nil {
		probeScheme := "http"
		if useTLS {
			probeScheme = "https"
		}
		probeReq := &http.Request{URL: &url.URL{Scheme: probeScheme, Host: targetAddr}}
		if p, pErr := proxyFn(probeReq); pErr == nil {
			proxyURL = p
		}
	}

	rawConn, err := dialTunnel(ctx, targetAddr, proxyURL)
	if err != nil {
		return nil, err
	}

	conn := rawConn
	if useTLS {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("ws tls handshake: %w", err)
		}
		conn = tlsConn
	}

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	hostHeader := u.Host
	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", hostHeader)
	reqBuf.WriteString("Upgrade: websocket\r\n")
	reqBuf.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Key: %s\r\n", secKey)
	reqBuf.WriteString("Sec-WebSocket-Version: 13\r\n")
	fmt.Fprintf(&reqBuf, "User-Agent: %s\r\n\r\n", browserUserAgent)

	if _, err := io.WriteString(conn, reqBuf.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	dummyReq, _ := http.NewRequest(http.MethodGet, rawURL, nil)
	resp, err := http.ReadResponse(br, dummyReq)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ws handshake response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		_ = conn.Close()
		return nil, &statusError{Code: resp.StatusCode, Body: string(body)}
	}
	_ = resp.Body.Close()

	sum := sha1.Sum([]byte(secKey + wsGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")) != wantAccept {
		_ = conn.Close()
		return nil, errors.New("ws handshake: invalid Sec-WebSocket-Accept")
	}

	_ = conn.SetDeadline(time.Time{})
	return &wsConn{conn: conn, br: br}, nil
}

// bufferedConn preserves any bytes already pre-read by a bufio.Reader during
// HTTP CONNECT negotiation (e.g. a coalesced TLS ServerHello) so they are
// delivered first to subsequent readers on the tunnel.
type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}

func dialTunnel(ctx context.Context, targetAddr string, proxyURL *url.URL) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	if proxyURL == nil {
		return dialer.DialContext(ctx, "tcp", targetAddr)
	}
	switch strings.ToLower(proxyURL.Scheme) {
	case "socks5", "socks5h":
		d, err := xproxy.FromURL(proxyURL, dialer)
		if err != nil {
			return nil, fmt.Errorf("socks5 proxy: %w", err)
		}
		if cd, ok := d.(xproxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", targetAddr)
		}
		return d.Dial("tcp", targetAddr)
	case "http", "https":
		proxyAddr := proxyURL.Host
		if proxyURL.Port() == "" {
			if strings.EqualFold(proxyURL.Scheme, "https") {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
			} else {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "80")
			}
		}
		conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
		if err != nil {
			return nil, fmt.Errorf("proxy dial: %w", err)
		}
		if strings.EqualFold(proxyURL.Scheme, "https") {
			tlsConn := tls.Client(conn, &tls.Config{
				ServerName: proxyURL.Hostname(),
				MinVersion: tls.VersionTLS12,
			})
			if err := tlsConn.HandshakeContext(ctx); err != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("proxy tls: %w", err)
			}
			conn = tlsConn
		}
		var req strings.Builder
		fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", targetAddr, targetAddr)
		if auth := proxyBasicAuth(proxyURL.User); auth != "" {
			fmt.Fprintf(&req, "Proxy-Authorization: Basic %s\r\n", auth)
		}
		req.WriteString("\r\n")
		if dl, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(dl)
		} else {
			_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		}
		if _, err := io.WriteString(conn, req.String()); err != nil {
			_ = conn.Close()
			return nil, err
		}
		br := bufio.NewReader(conn)
		connectReq := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: targetAddr}}
		resp, err := http.ReadResponse(br, connectReq)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("proxy connect: %w", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			return nil, &statusError{Code: resp.StatusCode, Body: "proxy CONNECT rejected"}
		}
		_ = conn.SetDeadline(time.Time{})
		if br.Buffered() > 0 {
			return &bufferedConn{Conn: conn, br: br}, nil
		}
		return conn, nil
	default:
		return dialer.DialContext(ctx, "tcp", targetAddr)
	}
}

// proxyBasicAuth encodes unescaped username:password credentials per RFC 7617.
// url.Userinfo.String() returns percent-encoded text and breaks passwords
// containing '@', ':' or '%'.
func proxyBasicAuth(u *url.Userinfo) string {
	if u == nil {
		return ""
	}
	username := u.Username()
	password, _ := u.Password()
	return base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
}

func (c *wsConn) Close() error {
	return c.conn.Close()
}

func (c *wsConn) WritePing(payload []byte) error {
	return c.writeFrame(0x9, payload)
}

func (c *wsConn) WritePong(payload []byte) error {
	return c.writeFrame(0xA, payload)
}

func (c *wsConn) WriteClose() error {
	return c.writeFrame(0x8, nil)
}

// writeFrame sends one masked client-to-server RFC 6455 frame.
func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|(opcode&0x0F))
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 0x80|127)
		hdr = append(hdr, ext[:]...)
	}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	if len(masked) > 0 {
		if _, err := c.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

// ReadMessage reads the next complete text/binary WebSocket message,
// transparently answering server Ping frames and handling Pong/Close frames.
func (c *wsConn) ReadMessage(timeout time.Duration) ([]byte, error) {
	var assembled []byte
	inFragment := false
	for {
		if timeout > 0 {
			_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
		}
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		if opcode >= 0x8 {
			if !fin {
				return nil, errors.New("ws protocol error: fragmented control frame")
			}
			if len(payload) > 125 {
				return nil, errors.New("ws protocol error: control frame payload too large")
			}
		}
		switch opcode {
		case 0x9: // Ping → echo payload as Pong
			_ = c.WritePong(payload)
			continue
		case 0xA: // Pong → heartbeat alive
			continue
		case 0x8: // Close
			_ = c.WriteClose()
			return nil, io.EOF
		case 0x1, 0x2:
			if inFragment {
				return nil, errors.New("ws protocol error: new data frame while fragmented message in progress")
			}
			assembled = append(assembled, payload...)
			if len(assembled) > wsMaxFramePayload {
				return nil, errors.New("ws message too large")
			}
			if fin {
				return assembled, nil
			}
			inFragment = true
		case 0x0:
			if !inFragment {
				return nil, errors.New("ws protocol error: unexpected continuation frame")
			}
			assembled = append(assembled, payload...)
			if len(assembled) > wsMaxFramePayload {
				return nil, errors.New("ws message too large")
			}
			if fin {
				return assembled, nil
			}
		default:
			return nil, fmt.Errorf("ws protocol error: unsupported opcode 0x%x", opcode)
		}
	}
}

func (c *wsConn) readFrame() (bool, byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin := hdr[0]&0x80 != 0
	opcode := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > wsMaxFramePayload {
		return false, 0, nil, errors.New("ws frame exceeds max size")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return fin, opcode, payload, nil
}

// ---- Engine WebSocket lifecycle -------------------------------------------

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

func (e *Engine) runCryptoStream(ctx context.Context) {
	e.runBinanceStream(ctx, false)
}

func (e *Engine) runFuturesStream(ctx context.Context) {
	e.runBinanceStream(ctx, true)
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
			return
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
	if IsCryptoFutures(tick.Symbol) {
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
