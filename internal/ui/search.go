package ui

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// drainSearch applies a lookup published by a headless (run-loop-free)
// search. It is the only place a background result reaches App state when
// there is no main thread to marshal onto.
func (a *App) drainSearch() {
	a.searchMu.Lock()
	out := a.searchPending
	a.searchPending = nil
	a.searchMu.Unlock()
	if out != nil {
		a.applySearch(out)
	}
}

// searchOnce performs one lookup. In the running app it is always called
// from the debounce goroutine; headless tests call it directly with an
// injected offline fake.
func (a *App) searchOnce(ctx context.Context, fn func(context.Context, *http.Client, string) ([]market.SearchResult, bool, error), client *http.Client, query string, gen uint64, onMain bool) {
	if fn == nil {
		fn = market.SearchSymbols
	}
	results, offline, err := fn(ctx, client, query)
	out := &searchOutcome{gen: gen, query: query, results: results, offline: offline, err: err}
	if onMain {
		mygo.RunOnMain(func() {
			a.applySearch(out)
			a.invalidatePanel()
		})
		return
	}
	a.searchMu.Lock()
	a.searchPending = out
	a.searchMu.Unlock()
}

// applySearch is main-thread only: stale generations are dropped so a slow
// live response can never overwrite a newer query.
func (a *App) applySearch(out *searchOutcome) {
	if out == nil || out.gen != a.searchGen || out.query != a.searchQuery {
		return
	}
	if len(out.results) > maxSearchRows {
		out.results = out.results[:maxSearchRows]
	}
	a.searchResults = out.results
	a.searchOffline = out.offline
	if out.err != nil {
		a.searchErr = shortError(out.err.Error())
	} else {
		a.searchErr = ""
	}
	if a.searchSel >= len(a.searchResults) {
		a.searchSel = -1
	}
}

// stopSearch cancels the pending debounce and its bounded request context.
func (a *App) stopSearch() {
	if a.searchTimer != nil {
		a.searchTimer.Stop()
		a.searchTimer = nil
	}
	if a.searchCancel != nil {
		a.searchCancel()
		a.searchCancel = nil
	}
}

func (a *App) clearSearch() {
	a.stopSearch()
	a.searchGen++
	a.searchQuery = ""
	a.searchResults = nil
	a.searchOffline = false
	a.searchErr = ""
	a.searchSel = -1
	a.searchDismissed = false
	a.searchMu.Lock()
	a.searchPending = nil
	a.searchMu.Unlock()
}

// searchChanged is the TextInput's OnChange action. The ~250ms debounce is
// a cancellable timer; the lookup itself always runs off the UI thread.
func (a *App) searchChanged() {
	query := strings.TrimSpace(a.symbolInput)
	a.stopSearch()
	a.searchGen++
	a.searchQuery = query
	a.searchResults = nil
	a.searchOffline = false
	a.searchErr = ""
	a.searchSel = -1
	a.searchDismissed = false
	if query == "" {
		return
	}

	fn := a.searchFn
	if fn == nil {
		fn = market.SearchSymbols
	}
	client := a.searchClient
	gen, onMain := a.searchGen, a.ready
	var ctx context.Context
	finish := func() {}
	if onMain {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
		a.searchCancel = cancel
		finish = cancel
	} else {
		// No run loop: a pre-cancelled context keeps the default live
		// lookup on its deterministic LocalSearch fallback (no network),
		// while an injected fake still sees the same call.
		headless, cancel := context.WithCancel(context.Background())
		cancel()
		ctx = headless
	}
	a.searchTimer = time.AfterFunc(searchDebounce, func() {
		defer finish()
		a.searchOnce(ctx, fn, client, query, gen, onMain)
	})
}

// dismissSearch closes just the dropdown. Focusable+Popover may still
// dismiss the whole flyout on Escape, which is fine.
func (a *App) dismissSearch() {
	a.searchDismissed = true
	a.searchSel = -1
}

func (a *App) moveSearchSel(delta int) {
	n := len(a.searchResults)
	if n == 0 || a.searchDismissed {
		return
	}
	switch {
	case a.searchSel < 0 && delta > 0:
		a.searchSel = 0
	case a.searchSel < 0:
		a.searchSel = n - 1
	default:
		a.searchSel = max(0, min(n-1, a.searchSel+delta))
	}
}

// chooseSearchResult teaches the catalog about the discovered instrument,
// adds it to the watchlist and asks the engine for a first quote.
func (a *App) chooseSearchResult(i int) {
	if i < 0 || i >= len(a.searchResults) {
		return
	}
	r := a.searchResults[i]
	sym := market.NormalizeSymbol(r.Symbol)
	if sym == "" {
		return
	}
	market.RegisterInstrument(sym, r.Name, "", r.Category)

	added := false
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { added = c.Add(sym) })
		if a.engine != nil {
			a.engine.SetSymbols(a.store.Config().Watchlist)
		}
	}
	if a.engine != nil {
		go a.engine.Refresh(context.Background())
	}

	a.symbolInput = ""
	if added || a.store == nil {
		a.symbolHint = "Added " + sym + " — fetching now"
	} else {
		a.symbolHint = sym + " is already on the watchlist"
	}
	a.selectSymbol(sym)
	a.clearSearch()
	a.updateTray()
}

// searchDropdown is an inline expanding list inside the flyout. MyGo's
// Autocomplete is too plain to show name, exchange and asset class, so the
// rows are hand-built and fully theme-aware.
func (a *App) searchDropdown(c *mui.Context, t *mui.Theme) {
	if a.searchDismissed || a.searchQuery == "" || len(a.searchResults) == 0 {
		return
	}
	n := min(len(a.searchResults), maxSearchRows)
	status := "live results · ↑↓ then Enter"
	if a.searchOffline {
		status = "offline suggestions · ↑↓ then Enter"
	}
	if a.searchErr != "" {
		status = a.searchErr
	}
	mui.Column(c.Key("searchDropdown")).Gap(1).Padding(3).
		Background(t.Surface).Border(1, t.Border).Radius(5).Children(func() {
		mui.Text(c, status).FontSize(8).TextColor(t.TextMuted).SingleLine()
		for i := 0; i < n; i++ {
			r := a.searchResults[i]
			i := i
			row := mui.Row(c.Key(fmt.Sprintf("search:%d:%s", i, r.Symbol))).
				Height(28).Gap(4).Padding(0, 4).AlignItems(mui.Center).Radius(4).
				Label("Pick " + r.Symbol).
				OnClick(func() { a.chooseSearchResult(i) })
			hovered := row.Hovered()
			switch {
			case i == a.searchSel:
				row.Background(t.Accent.Alpha(0.18))
			case hovered:
				row.Background(t.SurfaceHover)
			default:
				row.Background(mui.Transparent)
			}
			row.Children(func() {
				mui.Text(c, r.Symbol).Font("monospace").FontSize(10).Bold().
					Width(84).SingleLine()
				mui.Text(c, r.Name).FontSize(9).Grow(1).SingleLine().Ellipsis("…")
				exchange := r.ExchDisp
				if exchange == "" {
					exchange = r.Exchange
				}
				mui.Text(c, exchange).FontSize(8).TextColor(t.TextMuted).
					Width(64).SingleLine()
				mui.Badge(c, string(r.Category)).TextColor(t.TextMuted)
			})
		}
	})
}

func shortError(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 90 {
		return s[:90] + "…"
	}
	return s
}
