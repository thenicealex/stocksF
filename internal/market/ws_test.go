package market

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testWSServer implements a minimal RFC 6455 server on httptest.Server so
// WebSocket live streaming, Ping/Pong heartbeats, reconnects, and 451 fallback
// are tested deterministically without external network access.
func writeServerFrame(w io.Writer, opcode byte, payload []byte) error {
	hdr := []byte{0x80 | (opcode & 0x0F)}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n < 65536:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, 127)
		hdr = append(hdr, ext[:]...)
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func readClientFrame(r *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	length := int(hdr[1] & 0x7F)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return opcode, payload, nil
}

func upgradeTestWS(w http.ResponseWriter, r *http.Request) (io.ReadWriteCloser, *bufio.Reader, error) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("hijack unsupported")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}
	_, _ = fmt.Fprintf(rw,
		"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		accept)
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return conn, rw.Reader, nil
}

func TestCryptoWebSocketStreamsHeartbeatsAndReconnects(t *testing.T) {
	var connections atomic.Int32
	var gotClientPing atomic.Bool
	var gotClientPong atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := connections.Add(1)
		conn, br, err := upgradeTestWS(w, r)
		if err != nil {
			return
		}
		defer conn.Close()

		if n == 1 {
			// First connection: push a live tick, send a server ping (expect
			// client pong), wait for a client heartbeat ping, then drop to
			// trigger automatic reconnect.
			_ = writeServerFrame(conn, 0x1, []byte(`{"stream":"btcusdt@ticker","data":{"s":"BTCUSDT","c":"98123.45","o":"97000.00","P":"1.158","E":1796979600000}}`))
			_ = writeServerFrame(conn, 0x9, []byte("hb"))

			for i := 0; i < 4; i++ {
				op, payload, rErr := readClientFrame(br)
				if rErr != nil {
					break
				}
				if op == 0xA && string(payload) == "hb" {
					gotClientPong.Store(true)
				}
				if op == 0x9 {
					gotClientPing.Store(true)
					_ = writeServerFrame(conn, 0xA, payload)
					break
				}
			}
			return // abruptly close to force reconnect
		}

		// Second connection after automatic reconnect: deliver a new price.
		_ = writeServerFrame(conn, 0x1, []byte(`{"stream":"btcusdt@ticker","data":{"s":"BTCUSDT","c":"99500.00","o":"97000.00","P":"2.577","E":1796979660000}}`))
		// Keep open until client closes.
		for {
			if _, _, rErr := readClientFrame(br); rErr != nil {
				return
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/stream"
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(&fakeFetcher{fail: map[string]bool{}})
	e.SetSymbols([]string{"BTCUSDT"})
	e.wsPingInterval = 25 * time.Millisecond
	e.wsReadTimeout = 2 * time.Second
	e.wsBackoffInit = 20 * time.Millisecond
	e.wsBackoffMax = 50 * time.Millisecond
	e.wsPublishGap = 10 * time.Millisecond
	e.SetWSEndpoints([]string{wsURL})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.runCryptoStream(ctx)

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		snap := e.Snapshot()
		if q, ok := snap.Quote("BTCUSDT"); ok && q.Price == 99500 && snap.WSConnected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	snap := e.Snapshot()
	q, ok := snap.Quote("BTCUSDT")
	if !ok || q.Price != 99500 {
		t.Fatalf("expected reconnected live price 99500, got ok=%v quote=%+v conns=%d", ok, q, connections.Load())
	}
	if !snap.WSConnected || snap.WSReconnecting {
		t.Fatalf("expected WSConnected=true WSReconnecting=false, got %+v", snap)
	}
	if connections.Load() < 2 {
		t.Fatalf("expected >=2 WS connections (reconnect), got %d", connections.Load())
	}
	if !gotClientPong.Load() {
		t.Error("client did not reply Pong to server Ping")
	}
	if !gotClientPing.Load() {
		t.Error("client did not send heartbeat Ping")
	}
}

func TestCryptoWebSocketBlockedFallsBackToRESTPolling(t *testing.T) {
	// Blocked WS server returns HTTP 451.
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
		_, _ = w.Write([]byte(`{"code":451,"msg":"restricted location"}`))
	}))
	defer blocked.Close()

	wsURL := "ws" + strings.TrimPrefix(blocked.URL, "http") + "/stream"
	f := &fakeFetcher{fail: map[string]bool{}}
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(f)
	e.SetSymbols([]string{"BTCUSDT"})
	e.wsBackoffInit = 20 * time.Millisecond
	e.wsBackoffMax = 40 * time.Millisecond
	e.SetWSEndpoints([]string{wsURL})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.runCryptoStream(ctx)

	// Wait until WS attempts and marks reconnecting.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if e.Snapshot().WSReconnecting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !e.Snapshot().WSReconnecting || e.Snapshot().WSConnected {
		t.Fatalf("blocked WS should be reconnecting=true connected=false: %+v", e.Snapshot())
	}

	// Automatic REST polling must seamlessly fetch BTCUSDT while WS is blocked.
	e.RefreshAuto(context.Background())
	q, ok := e.Snapshot().Quote("BTCUSDT")
	if !ok || q.Price != 100 || q.Stale {
		t.Fatalf("REST fallback did not populate BTCUSDT: ok=%v quote=%+v", ok, q)
	}
}

type sessionFetcher struct {
	mu      sync.Mutex
	calls   map[string]int
	session map[string]Session
}

func (f *sessionFetcher) Fetch(_ context.Context, symbol string) (Quote, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(map[string]int)
	}
	f.calls[symbol]++
	sess := f.session[symbol]
	f.mu.Unlock()

	now := time.Now()
	q := buildQuote(symbol, 150, 148, NewSeries([]Point{
		{now.Add(-2 * time.Hour), 148}, {now, 150},
	}), now)
	if sess != "" {
		q.Session = sess
	}
	return q, nil
}

func (f *sessionFetcher) count(sym string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[sym]
}

func TestSmartPollingClosedMarketsSleepAndWakeRefreshIfStale(t *testing.T) {
	f := &sessionFetcher{
		session: map[string]Session{
			"AAPL":    SessionClosed,
			"BTCUSDT": SessionRegular,
		},
	}
	e := New(30*time.Second, &http.Client{})
	e.SetFetcher(f)
	e.SetSymbols([]string{"AAPL", "BTCUSDT"})

	// First automatic poll fetches everything.
	e.RefreshAuto(context.Background())
	if f.count("AAPL") != 1 || f.count("BTCUSDT") != 1 {
		t.Fatalf("initial auto poll counts: AAPL=%d BTC=%d", f.count("AAPL"), f.count("BTCUSDT"))
	}

	// Second immediate automatic poll skips closed AAPL while still polling open BTCUSDT.
	e.RefreshAuto(context.Background())
	if f.count("AAPL") != 1 {
		t.Fatalf("closed market AAPL should be slowed down, got %d fetches", f.count("AAPL"))
	}
	if f.count("BTCUSDT") != 2 {
		t.Fatalf("open market BTCUSDT should continue polling, got %d fetches", f.count("BTCUSDT"))
	}

	// Manual Refresh always fetches closed markets too.
	e.Refresh(context.Background())
	if f.count("AAPL") != 2 {
		t.Fatalf("manual Refresh must override closed-market slowdown, got %d", f.count("AAPL"))
	}

	// Suspend pauses all automatic polling and RefreshIfStale.
	e.Suspend()
	if !e.IsSuspended() {
		t.Fatal("expected engine to be suspended")
	}
	beforeBTC := f.count("BTCUSDT")
	e.RefreshAuto(context.Background())
	if f.count("BTCUSDT") != beforeBTC {
		t.Fatal("suspended engine must not run automatic polls")
	}
	if e.RefreshIfStale(context.Background()) {
		t.Fatal("suspended engine must not refresh on RefreshIfStale")
	}

	// Resume clears suspension; RefreshIfStale skips fresh data, refreshes stale data.
	e.mu.Lock()
	e.suspended = false
	e.snap.Updated = time.Now()
	e.mu.Unlock()
	if e.RefreshIfStale(context.Background()) {
		t.Fatal("fresh snapshot should not trigger RefreshIfStale")
	}

	// Age snapshot past interval → RefreshIfStale triggers immediately.
	e.mu.Lock()
	e.snap.Updated = time.Now().Add(-2 * time.Minute)
	e.mu.Unlock()
	if !e.RefreshIfStale(context.Background()) {
		t.Fatal("stale snapshot should trigger RefreshIfStale")
	}
	if f.count("BTCUSDT") <= beforeBTC {
		t.Fatal("RefreshIfStale did not fetch stale quotes")
	}
}

func TestBuildQuoteExpandedChartRanges(t *testing.T) {
	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	q := DemoQuote("AAPL", now)
	for _, rng := range ChartRanges() {
		s, ok := q.History[rng]
		if !ok || !nonDegenerate(s) {
			t.Errorf("range %s missing or degenerate: ok=%v len=%d", rng, ok, len(s.Points))
		}
	}
	if len(q.History[Range1Y].Points) <= len(q.History[Range3M].Points) {
		t.Errorf("1Y (%d) should have more points than 3M (%d)",
			len(q.History[Range1Y].Points), len(q.History[Range3M].Points))
	}
	if len(q.History[Range3M].Points) <= len(q.History[Range1M].Points) {
		t.Errorf("3M (%d) should have more points than 1M (%d)",
			len(q.History[Range3M].Points), len(q.History[Range1M].Points))
	}
}

func TestParseBinanceTickerRejectsNonFiniteNumbers(t *testing.T) {
	now := time.Now().UTC()

	// Non-finite ChangePct ("P") must not produce NaN/Inf ChangePct.
	for _, badPct := range []string{"NaN", "Inf", "+Inf", "-Inf", "Infinity"} {
		raw := []byte(fmt.Sprintf(`{"stream":"btcusdt@ticker","data":{"s":"BTCUSDT","c":"98000","o":"97000","P":%q,"E":1796979600000}}`, badPct))
		tick, ok := parseBinanceTickerMessage(raw, now)
		if !ok {
			t.Fatalf("expected valid price tick with bad P=%q to still parse", badPct)
		}
		if tick.HasPct || math.IsNaN(tick.ChangePct) || math.IsInf(tick.ChangePct, 0) {
			t.Fatalf("non-finite ChangePct accepted for P=%q: %+v", badPct, tick)
		}
	}

	// Non-finite Close ("c") must reject the entire message.
	for _, badPrice := range []string{"NaN", "Inf", "-Inf"} {
		raw := []byte(fmt.Sprintf(`{"stream":"btcusdt@ticker","data":{"s":"BTCUSDT","c":%q,"o":"97000","P":"1.0"}}`, badPrice))
		if tick, ok := parseBinanceTickerMessage(raw, now); ok {
			t.Fatalf("expected non-finite price c=%q to be rejected, got %+v", badPrice, tick)
		}
	}

	// Non-finite Open ("o") must not leak NaN/Inf into Open24h.
	rawOpen := []byte(`{"stream":"btcusdt@ticker","data":{"s":"BTCUSDT","c":"98000","o":"NaN","P":"1.0"}}`)
	tick, ok := parseBinanceTickerMessage(rawOpen, now)
	if !ok || math.IsNaN(tick.Open24h) || math.IsInf(tick.Open24h, 0) {
		t.Fatalf("non-finite Open24h leaked: ok=%v tick=%+v", ok, tick)
	}
}

func TestFuturesWSConnectedDoesNotSuppressSpotRESTFallback(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}

	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"BTCUSDT", "BTCUSDT.P"})
	e.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		mu.Lock()
		calls[sym]++
		mu.Unlock()
		now := time.Now()
		return buildQuote(sym, 95000, 94000, NewSeries([]Point{
			{Time: now.Add(-time.Hour), Value: 94000},
			{Time: now, Value: 95000},
		}), now), nil
	}))

	// Initial pass populates fresh REST quotes and lastRESTFetch.
	e.Refresh(context.Background())

	// Simulate futures WS connected + spot WS disconnected, with fresh WS ticks
	// previously recorded for both symbols.
	e.setWSStateFor(true, true, false)
	e.setWSStateFor(false, false, true)
	now := time.Now()
	e.mu.Lock()
	e.wsLastTick["BTCUSDT"] = now
	e.wsLastTick["BTCUSDT.P"] = now
	e.mu.Unlock()

	mu.Lock()
	calls = map[string]int{}
	mu.Unlock()

	e.RefreshAuto(context.Background())

	mu.Lock()
	spotCalls := calls["BTCUSDT"]
	perpCalls := calls["BTCUSDT.P"]
	mu.Unlock()
	if spotCalls != 1 {
		t.Fatalf("disconnected spot WS must not suppress REST fallback for BTCUSDT (calls=%d)", spotCalls)
	}
	if perpCalls != 0 {
		t.Fatalf("connected futures WS should skip redundant REST poll for BTCUSDT.P (calls=%d)", perpCalls)
	}
}

func TestRunBinanceStreamInvalidEndpointWaitsForReload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, br, err := upgradeTestWS(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := readClientFrame(br); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	validWS := "ws" + strings.TrimPrefix(srv.URL, "http") + "/stream"

	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"BTCUSDT"})
	e.SetWSEndpoints([]string{"://bad-url"})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.runBinanceStream(ctx, false)
	}()

	// Give the goroutine time to hit the invalid URL and park on reloadCh.
	time.Sleep(50 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("runBinanceStream exited permanently on invalid endpoint URL")
	default:
	}

	// Updating to a valid endpoint signals wsReload and the goroutine connects.
	e.SetWSEndpoints([]string{validWS})
	deadline := time.Now().Add(2 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		e.mu.RLock()
		connected = e.wsConnected
		e.mu.RUnlock()
		if connected {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !connected {
		t.Fatal("runBinanceStream did not recover and connect after valid endpoint reload")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runBinanceStream did not exit on ctx cancel")
	}
}
