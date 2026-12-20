package market

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func cacheFixture(now time.Time) Snapshot {
	series := NewSeries([]Point{
		{Time: now.Add(-2 * time.Hour), Value: 230},
		{Time: now.Add(-time.Hour), Value: 231},
		{Time: now, Value: 232.5},
	})
	q := Quote{
		Symbol: "AAPL", Name: "Apple Inc.", Category: CategoryStocks,
		Price: 232.5, Change: 2.5, ChangePct: 1.09, Currency: "USD",
		Sparkline: []float64{230, 231, 232.5},
		History: map[string]Series{
			Range1D: series,
			Range1W: series.Last(2),
			Range1M: series,
		},
		Updated: now, Session: SessionRegular, ReferencePrice: 230,
		OpenPrice: 230, Exchange: "NasdaqGS",
	}
	fx := Quote{Symbol: "USDCNY=X", Price: 6.6722, Currency: "CNY", Updated: now,
		History: map[string]Series{Range1D: NewSeries([]Point{{Time: now, Value: 6.6722}})}}
	return Snapshot{
		Quotes:   []Quote{q, fx},
		BySymbol: map[string]Quote{"AAPL": q, "USDCNY=X": fx},
		Updated:  now,
		Errors:   0,
		Offline:  false,
		Diagnostics: []Diagnostic{{
			Symbol: "NVDA", Provider: providerYahoo, Status: 429,
			Reason: "HTTP 429 rate limited (429)", At: now,
		}},
		ProxyState: "system: http://127.0.0.1:7890",
		Cached:     false,
	}
}

func TestSaveLoadSnapshotRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stocksF", "quotes.json")
	now := time.Date(2026, 12, 10, 17, 58, 12, 0, time.UTC)
	want := cacheFixture(now)
	if err := SaveSnapshot(path, want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("atomic write left a .tmp file behind")
	}
	got, err := LoadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Updated.Equal(want.Updated) || got.ProxyState != want.ProxyState || got.Cached != want.Cached {
		t.Fatalf("snapshot metadata changed: %+v", got)
	}
	if len(got.Quotes) != len(want.Quotes) || len(got.BySymbol) != len(want.BySymbol) {
		t.Fatalf("quotes lost: %d / %d", len(got.Quotes), len(got.BySymbol))
	}
	if len(got.Diagnostics) != 1 || got.Diagnostics[0].Status != 429 ||
		!got.Diagnostics[0].At.Equal(want.Diagnostics[0].At) {
		t.Fatalf("diagnostics lost: %+v", got.Diagnostics)
	}
	for _, symbol := range []string{"AAPL", "USDCNY=X"} {
		a, b := got.BySymbol[symbol], want.BySymbol[symbol]
		if a.Price != b.Price || !a.Updated.Equal(b.Updated) || a.Exchange != b.Exchange {
			t.Fatalf("%s quote changed: %+v vs %+v", symbol, a, b)
		}
		if !reflect.DeepEqual(a.Sparkline, b.Sparkline) {
			t.Fatalf("%s sparkline changed: %v vs %v", symbol, a.Sparkline, b.Sparkline)
		}
		for _, key := range []string{Range1D, Range1W, Range1M} {
			if !reflect.DeepEqual(a.History[key].Points, b.History[key].Points) ||
				a.History[key].Min != b.History[key].Min || a.History[key].Max != b.History[key].Max {
				t.Fatalf("%s %s history changed: %+v vs %+v", symbol, key,
					a.History[key], b.History[key])
			}
		}
	}
}

func TestLoadSnapshotCorruptAndEmpty(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSnapshot(corrupt); err == nil {
		t.Fatal("corrupt cache must be rejected")
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte(`{"quotes":null,"bySymbol":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSnapshot(empty); err == nil {
		t.Fatal("empty cache must be rejected")
	}
	if _, err := LoadSnapshot(filepath.Join(dir, "missing.json")); !os.IsNotExist(err) {
		t.Fatalf("missing cache = %v", err)
	}
	if p, err := CachePath(); err != nil || !strings.HasSuffix(p, filepath.Join("stocksF", "quotes.json")) {
		t.Fatalf("CachePath = %q, %v", p, err)
	}
}

func TestEngineLoadCacheMarksStaleAndPublishes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.json")
	now := time.Date(2026, 12, 10, 17, 58, 12, 0, time.UTC)
	if err := SaveSnapshot(path, cacheFixture(now)); err != nil {
		t.Fatal(err)
	}
	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"AAPL", "USDCNY=X"})
	var published Snapshot
	e.Subscribe(func(s Snapshot) { published = s })
	if err := e.LoadCacheAt(path); err != nil {
		t.Fatal(err)
	}
	s := e.Snapshot()
	if !s.Cached || !s.Offline || s.ProxyState == "" {
		t.Fatalf("cache provenance missing: %+v", s)
	}
	if len(s.Quotes) != 2 {
		t.Fatalf("cached quotes not published: %+v", s.Quotes)
	}
	for _, q := range s.BySymbol {
		if !q.Stale || q.Price <= 0 || q.Err != "" {
			t.Fatalf("cached quote must be badged Stale with real price: %+v", q)
		}
		if len(q.History[Range1D].Points) == 0 {
			t.Fatal("cached history lost")
		}
	}
	if !published.Cached || len(published.Quotes) != 2 || !published.Quotes[0].Stale {
		t.Fatalf("subscriber did not get stale cached snapshot: %+v", published)
	}
	if got := e.Snapshot(); !got.Updated.Equal(now) {
		t.Fatalf("cache age must come from Updated, got %v", got.Updated)
	}
}

func TestEngineKeepsCachedQuotesOnTotalFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.json")
	now := time.Date(2026, 12, 10, 17, 58, 12, 0, time.UTC)
	if err := SaveSnapshot(path, cacheFixture(now)); err != nil {
		t.Fatal(err)
	}
	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"AAPL", "USDCNY=X"})
	if err := e.LoadCacheAt(path); err != nil {
		t.Fatal(err)
	}
	e.SetFetcher(alwaysFail{})
	e.Refresh(context.Background())
	s := e.Snapshot()
	if !s.Offline || !s.Cached || s.Errors == 0 || len(s.Quotes) != 2 {
		t.Fatalf("total failure must keep cached quotes: %+v", s)
	}
	for _, q := range s.Quotes {
		if !q.Stale || q.Err == "" || q.Price != cacheFixture(now).BySymbol[q.Symbol].Price {
			t.Fatalf("cached quote changed or lost its failure reason: %+v", q)
		}
		if q.Exchange == "Offline sample" || q.Err == "offline sample data" {
			t.Fatal("demo data leaked onto the display path")
		}
	}
	if len(s.Diagnostics) == 0 {
		t.Fatal("failures must be diagnosable")
	}
}

func TestNoFabricatedQuotesWithoutCache(t *testing.T) {
	e := New(time.Minute, &http.Client{})
	e.SetCachePath(filepath.Join(t.TempDir(), "quotes.json"))
	e.SetFetcher(alwaysFail{})
	e.SetSymbols([]string{"AAPL", "BTCUSDT"})
	e.Refresh(context.Background())
	s := e.Snapshot()
	if len(s.Quotes) != 0 || len(s.BySymbol) != 0 || !s.Offline || s.Errors == 0 {
		t.Fatalf("fabricated/empty state wrong: %+v", s)
	}
	e.mu.RLock()
	wantErrors := len(e.symbols)
	e.mu.RUnlock()
	if s.Errors != wantErrors {
		t.Fatalf("errors = %d, want %d (all symbols failed)", s.Errors, wantErrors)
	}
	if s.Cached {
		t.Fatal("no cache was ever loaded")
	}
	for _, q := range s.Quotes {
		if q.Price > 0 {
			t.Fatalf("fabricated quote: %+v", q)
		}
	}
}

func TestSuccessfulRefreshSavesCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.json")
	e := New(time.Minute, &http.Client{})
	e.SetCachePath(path)
	e.SetSymbols([]string{"AAPL"})
	// Emulate the engine's own chain (not a custom test fetcher), so the
	// cache write path is exercised without touching the user's cache.
	e.mu.Lock()
	e.fetcher = &alwaysGood{}
	e.customFetcher = false
	e.mu.Unlock()
	e.Refresh(context.Background())
	if e.Snapshot().Errors != 0 {
		t.Fatal("refresh should succeed")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("successful refresh did not save the snapshot: %v", err)
	}
	loaded, err := LoadSnapshot(path)
	if err != nil || len(loaded.BySymbol) == 0 || loaded.Cached {
		t.Fatalf("saved snapshot = %+v, %v", loaded, err)
	}
}

type alwaysGood struct{}

func (alwaysGood) Fetch(_ context.Context, sym string) (Quote, error) {
	now := time.Now()
	return buildQuote(sym, 100, 99, NewSeries([]Point{
		{Time: now.Add(-time.Hour), Value: 99}, {Time: now, Value: 100},
	}), now), nil
}

func TestPartialLiveRefreshClearsCachedFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.json")
	seed := Snapshot{
		Updated: time.Now().Add(-time.Hour),
		Quotes: []Quote{
			{Symbol: "AAPL", Price: 190},
			{Symbol: "DEAD", Price: 10},
		},
		BySymbol: map[string]Quote{
			"AAPL": {Symbol: "AAPL", Price: 190},
			"DEAD": {Symbol: "DEAD", Price: 10},
		},
	}
	if err := SaveSnapshot(path, seed); err != nil {
		t.Fatal(err)
	}

	e := New(time.Minute, &http.Client{})
	e.SetSymbols([]string{"AAPL", "DEAD"})
	if err := e.LoadCacheAt(path); err != nil {
		t.Fatal(err)
	}
	if !e.Snapshot().Cached {
		t.Fatal("loaded snapshot must be marked Cached")
	}

	e.SetFetcher(fetcherFunc(func(_ context.Context, sym string) (Quote, error) {
		if sym == "DEAD" {
			return Quote{}, errors.New("delisted")
		}
		now := time.Now()
		return buildQuote(sym, 200, 195, NewSeries([]Point{
			{Time: now.Add(-time.Hour), Value: 195},
			{Time: now, Value: 200},
		}), now), nil
	}))
	e.Refresh(context.Background())

	snap := e.Snapshot()
	if snap.Errors != 1 {
		t.Fatalf("Errors = %d, want 1", snap.Errors)
	}
	if snap.Cached {
		t.Fatal("snap.Cached must be cleared once at least one symbol fetches live")
	}
	if !snap.BySymbol["DEAD"].Stale {
		t.Fatal("failing symbol must remain marked Stale")
	}
	if snap.BySymbol["AAPL"].Stale {
		t.Fatal("live symbol must not be marked Stale")
	}
}
