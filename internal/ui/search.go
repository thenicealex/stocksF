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
	a.searchResults = orderSearchResultsByGroup(out.results)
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
	a.clearCopiedHint()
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
	gen, onMain := a.searchGen, a.isReady()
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

	var added, full bool
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) {
			inList := c.Contains(sym)
			added = c.Add(sym)
			if !added && !inList && len(c.Watchlist) >= config.MaxWatchlistSymbols {
				full = true
			}
		})
		if a.engine != nil {
			a.engine.SetSymbols(a.store.Config().Watchlist)
		}
	}
	if a.engine != nil {
		a.refreshNow()
	}

	a.symbolInput = ""
	switch {
	case added || a.store == nil:
		a.symbolHint = "Added " + sym + " — fetching now"
	case full:
		a.symbolHint = fmt.Sprintf("Watchlist full (max %d symbols)", config.MaxWatchlistSymbols)
	default:
		a.symbolHint = sym + " is already on the watchlist"
	}
	a.selectSymbol(sym)
	a.clearSearch()
	a.updateTray()
}

type searchGroup struct {
	label string
	order int
	dot   mui.Color
	items []searchIndexedItem
}

type searchIndexedItem struct {
	idx    int
	result market.SearchResult
}

func searchGroupMeta(r market.SearchResult) (string, int, mui.Color) {
	if strings.EqualFold(strings.TrimSpace(r.QuoteType), "ETF") {
		return "ETFS", 1, mui.RGB(139, 92, 246) // #8B5CF6 purple
	}
	switch r.Category {
	case market.CategoryStocks:
		return "STOCKS", 0, mui.RGB(59, 130, 246) // #3B82F6 blue
	case market.CategoryIndices:
		return "INDICES", 2, mui.RGB(6, 182, 212) // #06B6D4 cyan
	case market.CategoryCommodities:
		return "COMMODITIES", 3, mui.RGB(245, 158, 11) // #F59E0B amber
	case market.CategoryForex:
		return "FOREX", 4, mui.RGB(16, 185, 129) // #10B981 emerald
	case market.CategoryCrypto:
		return "CRYPTO", 5, mui.RGB(249, 115, 22) // #F97316 orange
	default:
		return "OTHER", 6, mui.RGB(148, 163, 184)
	}
}

// orderSearchResultsByGroup stably orders results so keyboard navigation (↑↓)
// traverses groups in exact top-to-bottom visual order.
func orderSearchResultsByGroup(results []market.SearchResult) []market.SearchResult {
	if len(results) <= 1 {
		return results
	}
	groups := buildSearchGroups(results)
	ordered := make([]market.SearchResult, 0, len(results))
	for _, g := range groups {
		for _, it := range g.items {
			ordered = append(ordered, it.result)
		}
	}
	return ordered
}

func buildSearchGroups(results []market.SearchResult) []searchGroup {
	byLabel := make(map[string]*searchGroup, 4)
	groups := make([]*searchGroup, 0, 4)
	for i, r := range results {
		label, order, dot := searchGroupMeta(r)
		g, ok := byLabel[label]
		if !ok {
			g = &searchGroup{label: label, order: order, dot: dot}
			byLabel[label] = g
			groups = append(groups, g)
		}
		g.items = append(g.items, searchIndexedItem{idx: i, result: r})
	}
	// Stable insertion sort by group order (at most 7 groups).
	for i := 1; i < len(groups); i++ {
		for j := i; j > 0 && groups[j].order < groups[j-1].order; j-- {
			groups[j], groups[j-1] = groups[j-1], groups[j]
		}
	}
	out := make([]searchGroup, len(groups))
	for i, g := range groups {
		out[i] = *g
	}
	return out
}

func (a *App) isInWatchlist(sym string) bool {
	if a.store == nil {
		return false
	}
	target := market.NormalizeSymbol(sym)
	for _, s := range a.store.Config().Watchlist {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}

// splitHighlight finds the first case-insensitive occurrence of query in text.
func splitHighlight(text, query string) (before, match, after string, found bool) {
	q := strings.TrimSpace(query)
	if q == "" || text == "" {
		return text, "", "", false
	}
	lowerText := strings.ToLower(text)
	lowerQ := strings.ToLower(q)
	pos := strings.Index(lowerText, lowerQ)
	if pos < 0 {
		return text, "", "", false
	}
	end := pos + len(lowerQ)
	if end > len(text) {
		return text, "", "", false
	}
	return text[:pos], text[pos:end], text[end:], true
}

func renderHighlightedText(
	c *mui.Context,
	ds DesignTokens,
	key, text, query, font string,
	size float32,
	bold bool,
	ink mui.Color,
	ellipsis bool,
) {
	pillBg := mui.RGBA(59, 130, 246, 0.16)
	pillInk := mui.RGB(37, 99, 235)
	if ds.Dark {
		pillBg = mui.RGBA(56, 189, 248, 0.24)
		pillInk = mui.RGB(125, 211, 252)
	}
	before, match, after, found := splitHighlight(text, query)
	if !found {
		t := mui.Text(c, text).FontSize(size).TextColor(ink).SingleLine()
		if font != "" {
			t.Font(font)
		}
		if bold {
			t.Bold()
		}
		if ellipsis {
			t.Ellipsis("…")
		}
		return
	}
	mui.Row(c.Key(key)).Gap(0).AlignItems(mui.Center).Children(func() {
		if before != "" {
			t := mui.Text(c, before).FontSize(size).TextColor(ink).SingleLine().NoWrap()
			if font != "" {
				t.Font(font)
			}
			if bold {
				t.Bold()
			}
		}
		mui.Box(c.Key(key+":hl")).
			Radius(4).Padding(1, 3).Shrink(0).
			Background(pillBg).
			Children(func() {
				t := mui.Text(c, match).FontSize(size).TextColor(pillInk).SingleLine().NoWrap()
				if font != "" {
					t.Font(font)
				}
				if bold {
					t.Bold()
				}
			})
		if after != "" {
			t := mui.Text(c, after).FontSize(size).TextColor(ink).SingleLine()
			if font != "" {
				t.Font(font)
			}
			if bold {
				t.Bold()
			}
			if ellipsis {
				t.Ellipsis("…")
			}
		}
	})
}

// searchDropdownTop returns the Y offset directly below the top bar.
// It uses the committed Bounds of topBarHandle when available so it never
// drifts if the hint or header heights change, and falls back to the shared
// top-bar height constants on the initial frame before layout commits.
func (a *App) searchDropdownTop(c *mui.Context, ds DesignTokens) float32 {
	if r := a.topBarHandle.Bounds(c); r.H > 0 {
		return r.Y + r.H + searchDropdownGap
	}
	top := SpaceMD + topBarStatusHeight + SpaceMD + topBarTabsHeight + SpaceMD + ds.HeightMD + searchDropdownGap
	if a.symbolHintText() != "" {
		top += SpaceMD + topBarHintHeight
	}
	return top
}

// searchDropdown renders the grouped glass autocomplete card with colored
// category dots, inline query highlight pills, right-aligned exchange codes,
// and circular + / ✓ watchlist action buttons.
func (a *App) searchDropdown(c *mui.Context, t *mui.Theme) {
	if a.searchDismissed || a.searchQuery == "" || len(a.searchResults) == 0 {
		return
	}
	ds := tokens(t)
	n := min(len(a.searchResults), maxSearchRows)
	groups := buildSearchGroups(a.searchResults[:n])

	scrimBg := mui.RGBA(244, 247, 252, 0.56)
	cardBg := mui.RGBA(255, 255, 255, 0.96)
	nameInk := ds.TextSecondary
	selBg := mui.RGBA(59, 130, 246, 0.09)
	selRim := mui.RGBA(59, 130, 246, 0.36)
	hoverBg := mui.RGBA(15, 23, 42, 0.04)
	plusBg := mui.RGBA(15, 23, 42, 0.06)
	plusBgHover := mui.RGBA(15, 23, 42, 0.12)
	checkBg := mui.RGBA(16, 185, 129, 0.14)
	if ds.Dark {
		scrimBg = mui.RGBA(9, 13, 22, 0.54)
		cardBg = mui.RGBA(14, 20, 33, 0.96)
		nameInk = mui.RGB(186, 198, 214)
		selBg = mui.RGBA(37, 74, 132, 0.46)
		selRim = mui.RGBA(96, 165, 250, 0.45)
		hoverBg = mui.RGBA(148, 163, 184, 0.08)
		plusBg = mui.RGBA(148, 163, 184, 0.14)
		plusBgHover = mui.RGBA(148, 163, 184, 0.24)
		checkBg = mui.RGBA(16, 185, 129, 0.20)
	}

	dropdownTop := a.searchDropdownTop(c, ds)

	// Subtle translucent veil over the underlying Watchlist/Detail cards;
	// clicking outside the floating panel dismisses the dropdown.
	mui.Box(c.Key("searchBackdrop")).
		Absolute().Left(0).Right(0).Top(dropdownTop - 4).Bottom(0).
		Radius(ds.RadiusFlyout).
		Background(scrimBg).
		OnClick(a.dismissSearch)

	drop := mui.Column(c.Key("searchDropdown")).
		Absolute().Left(SpaceLG).Right(SpaceLG).Top(dropdownTop).
		Gap(4).Padding(10, 12).
		Background(cardBg).Radius(ds.RadiusCard).
		Shadow(0, 14, 32, 0, ds.ShadowSoft).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, pt.RadiusCard, pt.RimTop, pt.RimBottom)
		})
	drop.Transition(mui.ElementTransition{
		Animation:    &MotionPanel,
		ExitDuration: 120 * time.Millisecond,
		Enter:        &mui.Motion{Opacity: 0, Y: -6},
		Exit:         &mui.Motion{Opacity: 0, Y: -4},
	})
	drop.Children(func() {
		if a.searchErr != "" {
			mui.Text(c, a.searchErr).FontSize(ds.FontCaption).TextColor(ds.Warning).SingleLine()
		}
		for gi, g := range groups {
			if gi > 0 {
				mui.Box(c.Key("searchDiv:" + g.label)).Height(1).Background(ds.BorderSubtle)
			}
			mui.Row(c.Key("searchHdr:"+g.label)).Padding(3, 6).AlignItems(mui.Center).Children(func() {
				mui.Text(c, g.label).FontSize(9.5).TextColor(ds.TextMuted).SingleLine()
				mui.Spacer(c)
				mui.Textf(c, "%d", len(g.items)).Font(FontMono).FontSize(9.5).TextColor(ds.TextMuted).SingleLine()
			})
			for _, item := range g.items {
				idx := item.idx
				r := item.result
				inList := a.isInWatchlist(r.Symbol)
				row := mui.Row(c.Key(fmt.Sprintf("search:%d:%s", idx, r.Symbol))).
					Height(38).Gap(8).Padding(0, 8).AlignItems(mui.Center).Radius(ds.RadiusRow).
					Label("Pick " + r.Symbol).
					OnClick(func() { a.chooseSearchResult(idx) })
				hovered := row.Hovered()
				switch {
				case idx == a.searchSel:
					row.Background(selBg).DrawOver(func(p *mui.Painter, rect mui.Rect) {
						paintGlassRim(p, rect, ds.RadiusRow, selRim, selRim.Alpha(0.65))
					})
				case hovered:
					row.Background(hoverBg)
				default:
					row.Background(mui.Transparent)
				}
				row.Children(func() {
					// Colored category dot
					mui.Box(c.Key(fmt.Sprintf("sdot:%d:%s", idx, r.Symbol))).
						Size(6, 6).Radius(3).Shrink(0).Background(g.dot)

					// Symbol with inline query highlight pill
					mui.Row(c.Key(fmt.Sprintf("ssym:%d:%s", idx, r.Symbol))).
						Width(86).Shrink(0).AlignItems(mui.Center).Children(func() {
						renderHighlightedText(c, ds, fmt.Sprintf("ssymt:%d:%s", idx, r.Symbol),
							r.Symbol, a.searchQuery, FontMono, 11.5, true, ds.TextPrimary, false)
					})
					if market.IsCryptoFutures(r.Symbol) {
						perpMicroBadge(c, ds, fmt.Sprintf("sperp:%d:%s", idx, r.Symbol))
					}

					// Instrument name with inline query highlight pill
					mui.Row(c.Key(fmt.Sprintf("sname:%d:%s", idx, r.Symbol))).
						Grow(1).AlignItems(mui.Center).Children(func() {
						renderHighlightedText(c, ds, fmt.Sprintf("snamet:%d:%s", idx, r.Symbol),
							symbolSubtitle(r.Symbol, r.Name), a.searchQuery, "", 11, false, nameInk, true)
					})

					// Right-aligned exchange label
					exchange := strings.ToUpper(strings.TrimSpace(r.ExchDisp))
					if exchange == "" {
						exchange = strings.ToUpper(strings.TrimSpace(r.Exchange))
					}
					mui.Column(c.Key(fmt.Sprintf("sexch:%d:%s", idx, r.Symbol))).
						Width(48).Shrink(0).AlignItems(mui.End).Justify(mui.Center).Children(func() {
						mui.Text(c, exchange).FontSize(9.5).TextColor(ds.TextMuted).SingleLine()
					})

					// Circular + / ✓ watchlist action button
					btn := mui.Row(c.Key(fmt.Sprintf("sact:%d:%s", idx, r.Symbol))).
						Size(24, 24).Radius(12).Shrink(0).
						AlignItems(mui.Center).Justify(mui.Center).
						OnClick(func() { a.chooseSearchResult(idx) })
					if inList {
						btn.Label("Added " + r.Symbol).Background(checkBg).
							Children(func() {
								RenderIcon(c, IconCheck, 11.5, ds.Positive)
							})
					} else {
						btnHover := btn.Hovered()
						ink := ds.TextSecondary
						if btnHover {
							btn.Background(plusBgHover)
							ink = ds.TextPrimary
						} else {
							btn.Background(plusBg)
						}
						btn.Label("Add " + r.Symbol).
							Children(func() {
								RenderIcon(c, IconPlus, 11.5, ink)
							})
					}
				})
			}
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
