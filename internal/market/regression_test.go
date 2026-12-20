package market

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type staticErrProvider struct {
	name string
	err  error
}

func (p staticErrProvider) Name() string         { return p.name }
func (p staticErrProvider) Supports(string) bool { return true }
func (p staticErrProvider) Fetch(context.Context, string, time.Time) (Quote, error) {
	return Quote{}, p.err
}

// #1: URLs containing "429" (0429.HK, 4290.T) must never trigger rate-limit
// backoff on transport failures, while multi-provider chain errors must not
// short-circuit before finding a real 429/rate-limit on a backup provider.
func TestIsRateLimitNeverFalsePositivesOn429Symbols(t *testing.T) {
	hkTransportErr := fmt.Errorf("yahoo: %w", &url.Error{
		Op:  "Get",
		URL: "https://query1.finance.yahoo.com/v8/finance/chart/0429.HK?range=1mo&interval=1h",
		Err: errors.New("connection reset by peer"),
	})
	jpTimeoutErr := fmt.Errorf("stooq: %w", &url.Error{
		Op:  "Get",
		URL: "https://stooq.com/q/d/l/?s=4290.jp&i=d",
		Err: context.DeadlineExceeded,
	})

	if isRateLimit(hkTransportErr) {
		t.Fatalf("0429.HK transport failure misclassified as rate limit: %v", hkTransportErr)
	}
	if isRateLimit(jpTimeoutErr) {
		t.Fatalf("4290.jp timeout misclassified as rate limit: %v", jpTimeoutErr)
	}

	c := NewChain(&http.Client{})
	c.SetProviders([]QuoteProvider{
		staticErrProvider{name: "Yahoo", err: hkTransportErr},
		staticErrProvider{name: "Stooq", err: jpTimeoutErr},
	})
	_, _, chainErr := c.FetchAt(context.Background(), "0429.HK", time.Now())
	if chainErr == nil {
		t.Fatal("expected chain error")
	}
	if isRateLimit(chainErr) {
		t.Fatalf("aggregated 0429.HK transport chainError misclassified as rate limit: %v", chainErr)
	}

	// Engine refresh where only 0429.HK fails with a URL transport error must
	// not put the whole app into throttle backoff.
	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"0429.HK", "AAPL", "MSFT"})
	e.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		if sym == "0429.HK" {
			return Quote{}, chainErr
		}
		q := DemoQuote(sym, time.Now())
		q.Stale, q.Err = false, ""
		return q, nil
	}))
	e.Refresh(context.Background())
	e.mu.RLock()
	backedOff := !e.backoffUntil.IsZero()
	e.mu.RUnlock()
	if backedOff {
		t.Fatal("single 0429.HK transport error falsely triggered engine throttle backoff")
	}

	// Multi-error tree where provider 1 fails with a *url.Error and provider 2
	// fails with a rate-limit error must NOT short-circuit on provider 1.
	c.SetProviders([]QuoteProvider{
		staticErrProvider{name: "Yahoo", err: hkTransportErr},
		staticErrProvider{name: "Backup", err: errors.New("upstream API rate limited")},
	})
	_, _, mixedErr := c.FetchAt(context.Background(), "0429.HK", time.Now())
	if !isRateLimit(mixedErr) {
		t.Fatalf("expected rate-limit detection across multi-provider chainError, got false for %v", mixedErr)
	}
}

type fetcherFunc func(ctx context.Context, symbol string) (Quote, error)

func (fn fetcherFunc) Fetch(ctx context.Context, symbol string) (Quote, error) {
	return fn(ctx, symbol)
}

type gatedProvider struct {
	started  chan struct{}
	release  chan struct{}
	canceled chan struct{}
	calls    atomic.Int32
}

func (p *gatedProvider) Name() string         { return "Yahoo" }
func (p *gatedProvider) Supports(string) bool { return true }
func (p *gatedProvider) Fetch(ctx context.Context, sym string, now time.Time) (Quote, error) {
	if p.calls.Add(1) == 1 && p.started != nil {
		close(p.started)
	}
	select {
	case <-p.release:
		q := buildQuote(sym, 188.5, 185.0, NewSeries([]Point{
			{Time: now.Add(-time.Hour), Value: 185.0},
			{Time: now, Value: 188.5},
		}), now)
		return q, nil
	case <-ctx.Done():
		if p.canceled != nil {
			select {
			case <-p.canceled:
			default:
				close(p.canceled)
			}
		}
		return Quote{}, ctx.Err()
	}
}

// #3: Singleflight leader and followers must never share mutable Quote maps or
// slices, and leader context cancellation must not abort active followers.
func TestChainSingleflightClonesLeaderAndSurvivesLeaderCancel(t *testing.T) {
	c := NewChain(&http.Client{})
	gate := &gatedProvider{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	c.SetProviders([]QuoteProvider{gate})

	leaderCtx, leaderCancel := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		_, _, err := c.FetchAt(leaderCtx, "AAPL", time.Now())
		leaderErr <- err
	}()
	<-gate.started

	const followers = 12
	var wg sync.WaitGroup
	followerErrs := make(chan error, followers)
	for i := 0; i < followers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			q, _, err := c.FetchAt(context.Background(), "AAPL", time.Now())
			if err != nil {
				followerErrs <- err
				return
			}
			// Mutate History map and Sparkline concurrently under -race to verify
			// zero aliasing across callers.
			q.History[Range1D] = NewSeries([]Point{{Time: time.Now(), Value: float64(200 + idx)}})
			if len(q.Sparkline) > 0 {
				q.Sparkline[0] = float64(idx)
			}
			followerErrs <- nil
		}(i)
	}

	// Give followers a moment to attach, then cancel the leader before release.
	time.Sleep(15 * time.Millisecond)
	leaderCancel()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected leader context.Canceled, got %v", err)
	}

	// Release the provider: all remaining followers must succeed from the single call.
	close(gate.release)
	wg.Wait()
	close(followerErrs)
	for err := range followerErrs {
		if err != nil {
			t.Fatalf("follower failed after leader cancel: %v", err)
		}
	}
	if got := gate.calls.Load(); got != 1 {
		t.Fatalf("expected 1 underlying provider call, got %d", got)
	}
}

// #4: REST refreshes must never overwrite newer in-flight WS ticks, and
// concurrent REST + WS publications must deliver strictly increasing Seq values.
func TestSnapshotSeqMonotonicAndNeverOverwritesNewerWSTick(t *testing.T) {
	enteredREST := make(chan struct{})
	releaseREST := make(chan struct{})
	var once sync.Once

	e := New(time.Minute, &http.Client{})
	e.wsPublishGap = time.Millisecond
	e.SetSymbols([]string{"BTCUSDT", "AAPL"})
	e.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		now := time.Now()
		if sym == "BTCUSDT" {
			once.Do(func() { close(enteredREST) })
			<-releaseREST
			return buildQuote("BTCUSDT", 90000, 89000, NewSeries([]Point{
				{Time: now.Add(-time.Hour), Value: 89000},
				{Time: now.Add(-time.Minute), Value: 90000},
			}), now), nil
		}
		return buildQuote(sym, 200, 195, NewSeries([]Point{
			{Time: now.Add(-time.Hour), Value: 195},
			{Time: now, Value: 200},
		}), now), nil
	}))

	var seqErr atomic.Value
	var lastSeq uint64
	e.Subscribe(func(s Snapshot) {
		if s.Seq == 0 {
			seqErr.CompareAndSwap(nil, errors.New("published snapshot had Seq == 0"))
			return
		}
		if s.Seq <= lastSeq {
			seqErr.CompareAndSwap(nil, fmt.Errorf("out-of-order snapshot Seq: got %d after %d", s.Seq, lastSeq))
			return
		}
		lastSeq = s.Seq
	})

	var refreshDone sync.WaitGroup
	refreshDone.Add(1)
	go func() {
		defer refreshDone.Done()
		e.Refresh(context.Background())
	}()

	<-enteredREST
	// Inject a fresher WebSocket tick while REST is mid-flight with old 90000 data.
	e.applyLiveTick(wsTick{
		Symbol:    "BTCUSDT",
		Price:     99888,
		Open24h:   89000,
		ChangePct: 12.23,
		HasPct:    true,
		Time:      time.Now(),
	})
	close(releaseREST)
	refreshDone.Wait()

	if v := seqErr.Load(); v != nil {
		t.Fatal(v)
	}
	got, ok := e.Snapshot().Quote("BTCUSDT")
	if !ok || got.Price != 99888 {
		t.Fatalf("REST refresh overwrote newer WS tick: ok=%v price=%v (want 99888)", ok, got.Price)
	}

	// Stress concurrent Refresh + applyLiveTick + setWSState under -race.
	var stressWG sync.WaitGroup
	for g := 0; g < 2; g++ {
		stressWG.Add(1)
		go func() {
			defer stressWG.Done()
			for i := 0; i < 20; i++ {
				e.Refresh(context.Background())
			}
		}()
	}
	stressWG.Add(1)
	go func() {
		defer stressWG.Done()
		for i := 0; i < 150; i++ {
			e.applyLiveTick(wsTick{
				Symbol:  "BTCUSDT",
				Price:   100000 + float64(i),
				Open24h: 95000,
				Time:    time.Now(),
			})
			if i%25 == 0 {
				e.setWSState(i%50 == 0, i%50 != 0)
			}
		}
	}()
	stressWG.Wait()

	if v := seqErr.Load(); v != nil {
		t.Fatal(v)
	}
	if e.Snapshot().Seq == 0 {
		t.Fatal("expected non-zero monotonic snapshot Seq")
	}
}

// #5: Lightweight refreshes (flyout open SetForeground and RefreshIfStale)
// must respect active throttle backoff so toggling the popover during 403/429
// never hammers throttled providers.
func TestLightweightRefreshRespectsThrottleBackoff(t *testing.T) {
	f := &throttleFetcher{}
	e := New(30*time.Second, &http.Client{})
	e.SetFetcher(f)
	e.SetSymbols([]string{"AAPL"})

	// First manual refresh hits 403 and arms throttle backoff.
	e.Refresh(context.Background())
	afterThrottle := f.count()
	e.mu.RLock()
	backedOff := time.Until(e.backoffUntil) > 0
	e.mu.RUnlock()
	if !backedOff {
		t.Fatal("expected throttle backoff to be active after systemic 403")
	}

	// Age snapshot so it looks stale, then exercise both lightweight entrypoints.
	e.mu.Lock()
	e.snap.Updated = time.Now().Add(-5 * time.Minute)
	e.mu.Unlock()

	if e.RefreshIfStale(context.Background()) {
		t.Fatal("RefreshIfStale must return false while throttle backoff is active")
	}
	e.SetForeground(true)
	e.refreshMode(context.Background(), refreshLightweight)
	time.Sleep(30 * time.Millisecond)

	if got := f.count(); got != afterThrottle {
		t.Fatalf("lightweight refresh bypassed throttle backoff: calls grew from %d to %d", afterThrottle, got)
	}
}

// #6: Manual Refresh called while an automatic refresh is running must not be
// silently dropped; multiple concurrent manual clicks coalesce into one
// immediate follow-up pass.
func TestManualRefreshQueuesAndCoalescesBehindInFlightAutoRefresh(t *testing.T) {
	autoEntered := make(chan struct{})
	releaseAuto := make(chan struct{})
	var autoGate sync.Once
	var mu sync.Mutex
	calls := map[string]int{}

	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"AAPL"})
	e.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		if sym == "AAPL" {
			autoGate.Do(func() {
				close(autoEntered)
				<-releaseAuto
			})
		}
		mu.Lock()
		calls[sym]++
		n := calls[sym]
		mu.Unlock()
		now := time.Now()
		q := buildQuote(sym, float64(100+n), 100, NewSeries([]Point{
			{Time: now.Add(-time.Hour), Value: 100},
			{Time: now, Value: float64(100 + n)},
		}), now)
		q.Session = SessionClosed
		return q, nil
	}))

	var autoWG sync.WaitGroup
	autoWG.Add(1)
	go func() {
		defer autoWG.Done()
		e.RefreshAuto(context.Background())
	}()
	<-autoEntered

	// Add MSFT while RefreshAuto is already running with the old symbol snapshot,
	// and fire 5 overlapping manual Refresh requests.
	e.SetSymbols([]string{"AAPL", "MSFT"})
	const clicks = 5
	var manualWG sync.WaitGroup
	for i := 0; i < clicks; i++ {
		manualWG.Add(1)
		go func() {
			defer manualWG.Done()
			e.Refresh(context.Background())
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(releaseAuto)

	autoWG.Wait()
	manualWG.Wait()

	mu.Lock()
	aaplCalls := calls["AAPL"]
	msftCalls := calls["MSFT"]
	mu.Unlock()

	// RefreshAuto fetched AAPL once; the 5 overlapping manual Refresh calls
	// must coalesce into exactly 1 follow-up manual pass (AAPL=2, MSFT=1).
	if aaplCalls != 2 || msftCalls != 1 {
		t.Fatalf("expected coalesced follow-up manual pass (AAPL=2, MSFT=1), got AAPL=%d MSFT=%d", aaplCalls, msftCalls)
	}
	if _, ok := e.Snapshot().Quote("MSFT"); !ok {
		t.Fatal("newly added MSFT missing after queued manual Refresh completed")
	}
}

// #7: Percent-encoded characters ('@', ':', '%') in proxy credentials must be
// unescaped before Base64 Proxy-Authorization encoding.
func TestProxyBasicAuthDecodesPercentEncodedCredentials(t *testing.T) {
	u, err := url.Parse("http://alice%40corp:p%40ss%3Aw%25rd!@proxy.example.com:8080")
	if err != nil {
		t.Fatal(err)
	}
	got := proxyBasicAuth(u.User)
	want := base64.StdEncoding.EncodeToString([]byte("alice@corp:p@ss:w%rd!"))
	if got != want {
		decoded, _ := base64.StdEncoding.DecodeString(got)
		t.Fatalf("proxyBasicAuth = %q (decoded %q), want %q (%q)", got, decoded, want, "alice@corp:p@ss:w%rd!")
	}
}

func TestSetSymbolsPrunesTrackingAndBackgroundCacheSaveThrottles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.json")
	e := New(time.Minute, &http.Client{})
	e.SetCachePath(path)
	e.SetSymbols([]string{"AAPL", "BTCUSDT"})
	e.mu.Lock()
	e.fetcher = &alwaysGood{}
	e.customFetcher = false
	e.wsLastTick["BTCUSDT"] = time.Now()
	e.wsLastTick["OBSOLETE"] = time.Now()
	e.lastRESTFetch["OBSOLETE"] = time.Now()
	e.mu.Unlock()

	// Removing OBSOLETE (and keeping AAPL) prunes removed non-rate symbols.
	e.SetSymbols([]string{"AAPL"})
	e.mu.RLock()
	_, hasObsoleteWS := e.wsLastTick["OBSOLETE"]
	_, hasObsoleteREST := e.lastRESTFetch["OBSOLETE"]
	e.mu.RUnlock()
	if hasObsoleteWS || hasObsoleteREST {
		t.Fatalf("SetSymbols failed to prune removed tracking entries: ws=%v rest=%v", hasObsoleteWS, hasObsoleteREST)
	}

	// First automatic pass saves cache immediately.
	e.RefreshAuto(context.Background())
	info1, err := os.Stat(path)
	if err != nil {
		t.Fatalf("initial RefreshAuto should write cache: %v", err)
	}
	// Back-to-back automatic pass within 60s must throttle disk writes.
	time.Sleep(15 * time.Millisecond)
	// Clear lastRESTFetch so RefreshAuto actually performs a fetch pass.
	e.mu.Lock()
	e.lastRESTFetch = make(map[string]time.Time)
	e.mu.Unlock()
	e.RefreshAuto(context.Background())
	info2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info2.ModTime().Equal(info1.ModTime()) {
		t.Fatalf("throttled RefreshAuto should not rewrite disk within 60s (%v vs %v)", info1.ModTime(), info2.ModTime())
	}
}

// Reorder regression: SetSymbols must immediately reorder e.snap.Quotes (while
// preserving converter rate symbols in e.snap.BySymbol) and must not signal a
// WebSocket reconnect when the set of streamable crypto symbols is unchanged.
func TestSetSymbolsReordersSnapshotWithoutSpuriousWSReload(t *testing.T) {
	e := New(time.Minute, &http.Client{})
	e.SetFetcher(&alwaysGood{})
	e.SetSymbols([]string{"AAPL", "BTCUSDT", "NVDA"})
	e.Refresh(context.Background())

	// Drain any pending wsReload notification from initial setup.
	select {
	case <-e.wsReload:
	default:
	}

	// Reorder only (same crypto symbol set: {BTCUSDT}).
	e.SetSymbols([]string{"NVDA", "AAPL", "BTCUSDT"})

	select {
	case <-e.wsReload:
		t.Fatal("pure watchlist reorder must not trigger wsReload")
	default:
	}

	snap := e.Snapshot()
	if len(snap.Quotes) != 3 ||
		snap.Quotes[0].Symbol != "NVDA" ||
		snap.Quotes[1].Symbol != "AAPL" ||
		snap.Quotes[2].Symbol != "BTCUSDT" {
		t.Fatalf("SetSymbols did not reorder e.snap.Quotes: got %v", snap.Quotes)
	}
	for _, rateSym := range RateSymbols() {
		if _, ok := snap.BySymbol[rateSym]; !ok {
			t.Fatalf("SetSymbols dropped rate symbol %s from e.snap.BySymbol", rateSym)
		}
	}

	// Adding a new streamable crypto symbol must still signal wsReload.
	e.SetSymbols([]string{"NVDA", "AAPL", "BTCUSDT", "XRPUSDT"})
	select {
	case <-e.wsReload:
	default:
		t.Fatal("adding streamable crypto symbol XRPUSDT must trigger wsReload")
	}
}

// Regression: RefreshIfStale must not read e.snap.BySymbol outside e.mu while
// applyLiveTick writes e.snap.BySymbol concurrently (prevents fatal map crash).
func TestRefreshIfStaleConcurrentWithApplyLiveTickNoMapRace(t *testing.T) {
	e := New(time.Hour, &http.Client{})
	e.wsPublishGap = time.Hour
	e.SetFetcher(&alwaysGood{})
	e.SetSymbols([]string{"BTCUSDT", "ETHUSDT"})
	e.Refresh(context.Background())

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			e.applyLiveTick(wsTick{
				Symbol:  "BTCUSDT",
				Price:   90000 + float64(i),
				Open24h: 89000,
				Time:    time.Now(),
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = e.RefreshIfStale(context.Background())
		}
	}()
	wg.Wait()
}

// Regression: cancelling Run(ctx) must cancel Engine.Context() so SetForeground
// and UI-triggered refreshes abort cleanly on app shutdown.
func TestEngineRunCancellationCancelsDerivedRefreshes(t *testing.T) {
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	e := New(time.Hour, &http.Client{})
	e.SetSymbols([]string{"AAPL"})
	e.SetFetcher(fetcherFunc(func(ctx context.Context, sym string) (Quote, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case canceled <- struct{}{}:
		default:
		}
		return Quote{}, ctx.Err()
	}))

	runCtx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		e.Run(runCtx)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("initial Run fetch did not start")
	}

	// Trigger a foreground refresh bound to Run's lifecycle context, then cancel Run.
	e.SetForeground(true)
	cancel()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight fetch was not canceled when Run(ctx) ended")
	}
	select {
	case <-runDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after cancellation")
	}
	if e.Context().Err() == nil {
		t.Fatal("Engine.Context() must be canceled after Run exits")
	}
}

// Regression: HTTP CONNECT proxy returning 200 coalesced with initial tunnel
// bytes must not lose the pre-read payload.
func TestDialTunnelPreservesCoalescedBytes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		srv, err := ln.Accept()
		if err != nil {
			return
		}
		defer srv.Close()
		buf := make([]byte, 512)
		_, _ = srv.Read(buf)
		// Send CONNECT 200 and first tunnel bytes in a single write (coalesced).
		_, _ = srv.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\nHELLO-TUNNEL"))
	}()

	proxyURL, _ := url.Parse("http://" + ln.Addr().String())
	conn, err := dialTunnel(context.Background(), "example.com:443", proxyURL)
	if err != nil {
		t.Fatalf("dialTunnel: %v", err)
	}
	defer conn.Close()

	got := make([]byte, len("HELLO-TUNNEL"))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("reading coalesced tunnel payload failed: %v", err)
	}
	if string(got) != "HELLO-TUNNEL" {
		t.Fatalf("got %q, want HELLO-TUNNEL", string(got))
	}
}

// Regression: live Range1D series, dailyHistoryCache, discovered catalog, and
// crumbManager.Reset stay bounded and clean across long uptimes & proxy swaps.
func TestBoundedCachesAndCrumbReset(t *testing.T) {
	now := time.Now().UTC()
	pts := make([]Point, 0, maxRange1DPoints+80)
	for i := 0; i < maxRange1DPoints+80; i++ {
		pts = append(pts, Point{Time: now.Add(-time.Duration(maxRange1DPoints+80-i) * time.Minute), Value: 100 + float64(i)})
	}
	trimmed := trimLiveRange1D(NewSeries(pts), now)
	if len(trimmed.Points) != maxRange1DPoints {
		t.Fatalf("trimmed Range1D len = %d, want %d", len(trimmed.Points), maxRange1DPoints)
	}

	var dc dailyHistoryCache
	for i := 0; i < maxDailyHistoryEntries+10; i++ {
		dc.put(fmt.Sprintf("SYM%d", i), NewSeries([]Point{{Time: now, Value: float64(i + 1)}}), now.Add(time.Duration(i)*time.Second))
	}
	if len(dc.entries) > maxDailyHistoryEntries {
		t.Fatalf("dailyHistoryCache grew unboundedly: %d > %d", len(dc.entries), maxDailyHistoryEntries)
	}

	cm := newCrumbManagerWith(&http.Client{}, true)
	origJar := cm.client.Jar
	cm.mu.Lock()
	cm.crumb = "stale-crumb"
	cm.crumbAt = now
	cm.mu.Unlock()
	cm.Reset()
	if cm.Cached() != "" {
		t.Fatal("crumbManager.Reset did not clear cached crumb")
	}
	if cm.client.Jar == origJar {
		t.Fatal("crumbManager.Reset did not replace CookieJar")
	}
}

// Regression: wsConn.ReadMessage must enforce RFC 6455 fragmentation rules.
func TestWSReadMessageEnforcesRFC6455Fragmentation(t *testing.T) {
	writeRaw := func(frames ...[]byte) *wsConn {
		clientConn, serverConn := net.Pipe()
		t.Cleanup(func() {
			_ = clientConn.Close()
			_ = serverConn.Close()
		})
		go func() {
			for _, f := range frames {
				_, _ = serverConn.Write(f)
			}
			// Drain any pong replies so client WritePong doesn't block.
			_, _ = io.Copy(io.Discard, serverConn)
		}()
		return &wsConn{conn: clientConn, br: bufio.NewReader(clientConn)}
	}
	frame := func(fin bool, opcode byte, payload string) []byte {
		b0 := opcode & 0x0F
		if fin {
			b0 |= 0x80
		}
		out := []byte{b0, byte(len(payload))}
		return append(out, []byte(payload)...)
	}

	// 1. Fragmented control frame (!fin on Ping) must error.
	if _, err := writeRaw(frame(false, 0x9, "hi")).ReadMessage(time.Second); err == nil {
		t.Fatal("expected error for fragmented control frame")
	}
	// 2. Orphan continuation frame (0x0 with no active fragment) must error.
	if _, err := writeRaw(frame(true, 0x0, "orphan")).ReadMessage(time.Second); err == nil {
		t.Fatal("expected error for unexpected continuation frame")
	}
	// 3. New data frame (0x1) while a fragmented message is in progress must error.
	if _, err := writeRaw(frame(false, 0x1, "part1"), frame(true, 0x1, "part2")).ReadMessage(time.Second); err == nil {
		t.Fatal("expected error for interleaved data frame during fragmentation")
	}
	// 4. Valid fragmented text message with an interleaved Ping must assemble cleanly.
	msg, err := writeRaw(
		frame(false, 0x1, "hel"),
		frame(true, 0x9, "ping"),
		frame(true, 0x0, "lo"),
	).ReadMessage(time.Second)
	if err != nil {
		t.Fatalf("valid fragmented message failed: %v", err)
	}
	if string(msg) != "hello" {
		t.Fatalf("assembled message = %q, want hello", string(msg))
	}
}

// Regression (H4): a single bad/delisted symbol failing with a non-throttle error
// must never engage systemic backoff even when len(toFetch) == 1 or 2.
func TestSingleInvalidSymbolAloneDoesNotTriggerSystemicBackoff(t *testing.T) {
	e := New(time.Minute, &http.Client{})
	e.mu.Lock()
	e.watchlist = []string{"DELISTED"}
	e.symbols = []string{"DELISTED"}
	e.mu.Unlock()
	e.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		return Quote{}, errors.New("not found")
	}))

	e.Refresh(context.Background())

	e.mu.RLock()
	backedOff := !e.backoffUntil.IsZero()
	throttles := e.consecutiveThrottles
	e.mu.RUnlock()
	if backedOff || throttles != 0 {
		t.Fatalf("len(toFetch)==1 invalid symbol engaged backoff: backoffUntil=%v throttles=%d", backedOff, throttles)
	}

	// Also verify len(toFetch) == 2 with 1 failing and 1 succeeding does not back off.
	e2 := New(time.Minute, &http.Client{})
	e2.mu.Lock()
	e2.watchlist = []string{"DELISTED", "AAPL"}
	e2.symbols = []string{"DELISTED", "AAPL"}
	e2.mu.Unlock()
	e2.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		if sym == "DELISTED" {
			return Quote{}, errors.New("not found")
		}
		return DemoQuote(sym, time.Now()), nil
	}))
	e2.Refresh(context.Background())

	e2.mu.RLock()
	backedOff2 := !e2.backoffUntil.IsZero()
	throttles2 := e2.consecutiveThrottles
	e2.mu.RUnlock()
	if backedOff2 || throttles2 != 0 {
		t.Fatalf("len(toFetch)==2 with 1 bad symbol engaged backoff: backoffUntil=%v throttles=%d", backedOff2, throttles2)
	}
}
