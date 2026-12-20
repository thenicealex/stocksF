package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func TestAlertSwitchPersistsToggle(t *testing.T) {
	_, store, tt := newSettingsTester(t)
	if err := store.Update(func(c *config.Config) {
		c.SetAlert(config.Alert{
			Symbol:    "AAPL",
			Direction: config.AlertAbove,
			Target:    250,
			Armed:     true,
		})
	}); err != nil {
		t.Fatalf("seed alert: %v", err)
	}
	mustClick(t, tt, "Data section")

	// Toggle armed true -> false.
	mustClick(t, tt, "Alert AAPL switch")
	al, ok := store.Config().Alert("AAPL")
	if !ok {
		t.Fatal("alert disappeared after toggle off")
	}
	if al.Armed {
		t.Fatal("expected AAPL alert Armed=false after toggling switch off")
	}

	// Toggle armed false -> true.
	mustClick(t, tt, "Alert AAPL switch")
	al, ok = store.Config().Alert("AAPL")
	if !ok {
		t.Fatal("alert disappeared after toggle on")
	}
	if !al.Armed {
		t.Fatal("expected AAPL alert Armed=true after toggling switch on")
	}
}

func TestCmdCIgnoredWhenTextInputFocused(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()

	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)

	// Focus the symbol search input and press Cmd+C.
	mustClick(t, tt, "Symbol")
	tt.Key(mui.Cmd, mui.KeyC)
	settle(tt)

	if strings.HasPrefix(a.symbolHint, "Copied ") {
		t.Fatalf("Cmd+C while search input focused triggered copySelectedQuote: hint=%q", a.symbolHint)
	}
}

func TestChooseSearchResultFullWatchlistMessage(t *testing.T) {
	store := testStore(t)
	if err := store.Update(func(c *config.Config) {
		for i := len(c.Watchlist); i < config.MaxWatchlistSymbols; i++ {
			c.Watchlist = append(c.Watchlist, fmt.Sprintf("T%02d", i))
		}
	}); err != nil {
		t.Fatalf("fill watchlist: %v", err)
	}
	a := New(store, nil)
	a.searchResults = []market.SearchResult{
		{Symbol: "ZZZNEW", Name: "New Corp", Category: market.CategoryStocks},
	}
	a.chooseSearchResult(0)

	want := fmt.Sprintf("Watchlist full (max %d symbols)", config.MaxWatchlistSymbols)
	if a.symbolHint != want {
		t.Fatalf("full watchlist hint = %q, want %q", a.symbolHint, want)
	}

	// Selecting an already-present symbol still reports already on the watchlist.
	existing := store.Config().Watchlist[len(store.Config().Watchlist)-1]
	a.searchResults = []market.SearchResult{
		{Symbol: existing, Name: "Existing Corp", Category: market.CategoryStocks},
	}
	a.chooseSearchResult(0)
	if got, want := a.symbolHint, existing+" is already on the watchlist"; got != want {
		t.Fatalf("existing symbol hint = %q, want %q", got, want)
	}
}

func TestDetailChartCacheInvalidatesOnMinMaxChange(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	base := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	pts := []market.Point{
		{Time: base, Value: 100},
		{Time: base.Add(time.Minute), Value: 105},
		{Time: base.Add(2 * time.Minute), Value: 110},
	}
	q := market.Quote{
		Symbol:         "AAPL",
		Price:          110,
		ReferencePrice: 100,
		History: map[string]market.Series{
			rangeKey(a.rangeIdx): {Points: pts, Min: 100, Max: 110},
		},
	}
	a.snap = market.Snapshot{Quotes: []market.Quote{q}}
	a.selected = "AAPL"
	tt := mui.NewTester(a.view, 420, 720)
	settle(tt)

	if a.chartCache.minVal != 100 || a.chartCache.maxVal != 110 {
		t.Fatalf("initial cache min/max = (%v, %v), want (100, 110)", a.chartCache.minVal, a.chartCache.maxVal)
	}
	origYs := append([]float32(nil), a.chartCache.ys...)

	// Update extrema without changing n, timestamps, or lastVal.
	q.History[rangeKey(a.rangeIdx)] = market.Series{Points: pts, Min: 80, Max: 140}
	a.snap = market.Snapshot{Quotes: []market.Quote{q}}
	settle(tt)

	if a.chartCache.minVal != 80 || a.chartCache.maxVal != 140 {
		t.Fatalf("updated cache min/max = (%v, %v), want (80, 140)", a.chartCache.minVal, a.chartCache.maxVal)
	}
	changed := false
	for i := range origYs {
		if origYs[i] != a.chartCache.ys[i] {
			changed = true
			break
		}
	}
	if !changed {
		t.Fatal("expected detailChartCache.ys to recompute when Min/Max changed")
	}
}

func TestSearchDropdownTracksTopBarBounds(t *testing.T) {
	store := testStore(t)
	a := New(store, nil)
	a.snap = testSnapshot()
	a.recompute()
	a.searchQuery = "a"
	a.searchResults = fakeResults()

	var barRect mui.Rect
	var dropTop float32
	tt := mui.NewTester(func(c *mui.Context) {
		a.view(c)
		barRect = a.topBarHandle.Bounds(c)
		dropTop = a.searchDropdownTop(c, tokens(mui.LightTheme()))
	}, 420, 720)
	settle(tt)

	if barRect.H <= 0 {
		t.Fatalf("expected committed top bar bounds, got %+v", barRect)
	}
	wantWithoutHint := barRect.Y + barRect.H + searchDropdownGap
	if dropTop != wantWithoutHint {
		t.Fatalf("dropdownTop without hint = %v, want %v (bar=%+v)", dropTop, wantWithoutHint, barRect)
	}

	a.symbolHint = "Already on the watchlist"
	settle(tt)

	wantWithHint := barRect.Y + barRect.H + searchDropdownGap
	if dropTop != wantWithHint {
		t.Fatalf("dropdownTop with hint = %v, want %v (bar=%+v)", dropTop, wantWithHint, barRect)
	}
	if dropTop <= wantWithoutHint {
		t.Fatalf("expected dropdownTop to move down when symbol hint appears: without=%v with=%v", wantWithoutHint, dropTop)
	}
}
