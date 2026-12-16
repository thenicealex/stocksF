package ui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// ---- handled actions (never called unconditionally from the view) ----

func filterCategories() []market.Category {
	return append([]market.Category{""}, market.Categories()...)
}

func (a *App) setFilter(cat market.Category) {
	a.filter = cat
	a.filterIdx = 0
	for i, c := range filterCategories() {
		if c == cat {
			a.filterIdx = i
			break
		}
	}
}

func (a *App) filterChanged() {
	cats := filterCategories()
	if a.filterIdx < 0 || a.filterIdx >= len(cats) {
		a.filterIdx = 0
	}
	a.filter = cats[a.filterIdx]
}

func (a *App) selectSymbol(sym string) {
	a.selected = sym
	a.hoverIdx = -1
}

// stepSelection moves the selected watchlist row up (-1) or down (+1) and
// focuses that row so Enter opens its quote page.
func (a *App) stepSelection(delta int) {
	rows := a.visibleQuotes()
	if len(rows) == 0 {
		return
	}
	idx := -1
	for i, q := range rows {
		if q.Symbol == a.selected {
			idx = i
			break
		}
	}
	switch {
	case idx < 0 && delta >= 0:
		idx = 0
	case idx < 0:
		idx = len(rows) - 1
	default:
		idx = max(0, min(len(rows)-1, idx+delta))
	}
	a.selectSymbol(rows[idx].Symbol)
	a.focusedRow = rows[idx].Symbol
}

func (a *App) copySelectedQuote(svc mui.Services) {
	q, ok := a.snap.Quote(a.selected)
	if !ok {
		rows := a.visibleQuotes()
		if len(rows) == 0 {
			return
		}
		q = rows[0]
	}
	text := formatCopyQuote(q)
	svc.WriteClipboard(text)
	a.symbolHint = "Copied " + text
}

func (a *App) openAssetPage(svc mui.Services, sym string) {
	if u := assetQuoteURL(sym); u != "" {
		svc.OpenURL(u)
	}
}

func (a *App) dismissFlyout() {
	a.dismissCount++
	if a.panel != nil {
		a.panel.Close()
	}
}

func (a *App) anyTextInputFocused(c *mui.Context) bool {
	return a.symbolHandle.Focused(c) ||
		a.fromAmountHandle.Focused(c) ||
		a.toAmountHandle.Focused(c) ||
		a.alertTargetHandle.Focused(c)
}

func (a *App) rangeChanged() { a.hoverIdx = -1 }

func (a *App) quit() {
	if a.isReady() {
		mygo.App.Quit()
	}
}

// refreshNow is the manual Refresh button. The engine drops overlapping
// calls, so a click never piles up network work.
func (a *App) refreshNow() {
	if a.engine == nil {
		return
	}
	a.refreshing.Store(true)
	a.invalidatePanel()
	ctx := a.engine.Context()
	go func() {
		a.engine.Refresh(ctx)
		a.refreshing.Store(false)
		if a.isReady() {
			mygo.RunOnMain(func() {
				a.invalidatePanel()
			})
		}
	}()
}

func (a *App) pin(sym string) {
	if a.store == nil {
		return
	}
	_ = a.store.Update(func(c *config.Config) { c.Pinned = sym })
	a.updateTray()
}

func (a *App) watchlistPosition(sym string) (int, int) {
	if a.store == nil {
		return -1, 0
	}
	list := a.store.Config().Watchlist
	for i, s := range list {
		if s == sym {
			return i, len(list)
		}
	}
	return -1, len(list)
}

// syncSnapshotOrder immediately reorders/prunes a.snap.Quotes to match the
// persisted watchlist so Move Up, Move Down, and Remove take effect on the
// very next frame without waiting for the next network refresh.
func (a *App) syncSnapshotOrder() {
	if a.store == nil || len(a.snap.Quotes) == 0 {
		return
	}
	bySym := make(map[string]market.Quote, len(a.snap.BySymbol)+len(a.snap.Quotes))
	for sym, q := range a.snap.BySymbol {
		bySym[sym] = q
	}
	for _, q := range a.snap.Quotes {
		bySym[q.Symbol] = q
	}
	list := a.store.Config().Watchlist
	ordered := make([]market.Quote, 0, len(list))
	kept := make(map[string]market.Quote, len(list)+len(market.RateSymbols()))
	for _, sym := range list {
		if q, ok := bySym[sym]; ok {
			ordered = append(ordered, q)
			kept[sym] = q
		}
	}
	for _, sym := range market.RateSymbols() {
		if q, ok := bySym[sym]; ok {
			kept[sym] = q
		}
	}
	a.snap.Quotes = ordered
	a.snap.BySymbol = kept
}

// moveSymbol reorders one watchlist entry and keeps both the live view and
// engine fetch set in step with the persisted order.
func (a *App) moveSymbol(sym string, delta int) {
	if a.store == nil {
		return
	}
	moved := false
	if err := a.store.Update(func(c *config.Config) { moved = c.MoveSymbol(sym, delta) }); err != nil || !moved {
		return
	}
	a.syncSnapshotOrder()
	if a.engine != nil {
		a.engine.SetSymbols(a.store.Config().Watchlist)
	}
	a.updateTray()
	a.invalidatePanel()
}

// removeSymbol drops one entry (Config.Remove also drops its alerts).
func (a *App) removeSymbol(sym string) {
	if a.store == nil {
		return
	}
	removed := false
	if err := a.store.Update(func(c *config.Config) { removed = c.Remove(sym) }); err != nil || !removed {
		return
	}
	a.syncSnapshotOrder()
	a.ensureSelection()
	a.hoverIdx = -1
	if a.engine != nil {
		a.engine.SetSymbols(a.store.Config().Watchlist)
	}
	a.updateTray()
	a.invalidatePanel()
}

// submitSymbol is Enter in the search box: a highlighted autocomplete hit
// is picked, otherwise the typed symbol is toggled as before.
func (a *App) submitSymbol() {
	if !a.searchDismissed && a.searchSel >= 0 && a.searchSel < len(a.searchResults) {
		a.chooseSearchResult(a.searchSel)
		return
	}
	a.toggleSymbol()
}

func (a *App) toggleSymbol() {
	sym := market.NormalizeSymbol(a.symbolInput)
	a.symbolInput = ""
	a.clearSearch()
	if sym == "" {
		a.symbolHint = "Enter a symbol to add or remove"
		return
	}
	if a.store == nil {
		a.symbolHint = "Preferences unavailable"
		return
	}
	added := false
	if err := a.store.Update(func(c *config.Config) { added = c.Toggle(sym) }); err != nil {
		a.symbolHint = "Could not save preferences"
		return
	}
	if added {
		a.symbolHint = "Added " + sym + " — fetching now"
		a.selectSymbol(sym)
	} else {
		a.symbolHint = "Removed " + sym
	}
	a.ensureSelection()
	if a.engine != nil {
		a.engine.SetSymbols(a.store.Config().Watchlist)
		a.refreshNow()
	}
	a.updateTray()
}

// ensureSelection keeps the detail chart on a symbol still on the list.
func (a *App) ensureSelection() {
	if a.store == nil {
		return
	}
	for _, s := range a.store.Config().Watchlist {
		if s == a.selected {
			return
		}
	}
	if list := a.store.Config().Watchlist; len(list) > 0 {
		a.selected = list[0]
		a.hoverIdx = -1
	}
}

func (a *App) swapCurrencies() {
	a.fromCurrency, a.toCurrency = a.toCurrency, a.fromCurrency
	a.persistCurrencies()
	a.recompute()
}

func (a *App) currencyChanged() {
	a.persistCurrencies()
	a.recompute()
}

func (a *App) persistCurrencies() {
	if a.store == nil {
		return
	}
	from, to := a.fromCurrency, a.toCurrency
	_ = a.store.Update(func(c *config.Config) {
		c.FromCurrency, c.ToCurrency = from, to
	})
}

// amountEdited and resultEdited keep the last edited side fixed and derive
// the other, so the two bound inputs never fight over a keystroke.
func (a *App) amountEdited() {
	a.lastEdited = "from"
	a.recompute()
}

func (a *App) resultEdited() {
	a.lastEdited = "to"
	a.recompute()
}

// recompute derives the untouched converter field from the edited one,
// using only quotes already in memory. It writes only the opposite field,
// so it never erases what the user is typing.
func (a *App) recompute() {
	if a.lastEdited == "to" {
		amount, ok := parseAmount(a.toText)
		if !ok {
			a.fromText = ""
			return
		}
		back, err := market.Convert(a.snap, amount, a.toCurrency, a.fromCurrency)
		if err != nil {
			a.fromText = ""
			return
		}
		a.fromText = formatConverted(back, a.toCurrency+"/"+a.fromCurrency)
		return
	}
	amount, ok := parseAmount(a.fromText)
	if !ok {
		a.toText = ""
		return
	}
	out, err := market.Convert(a.snap, amount, a.fromCurrency, a.toCurrency)
	if err != nil {
		a.toText = ""
		return
	}
	a.toText = formatConverted(out, a.fromCurrency+"/"+a.toCurrency)
}

func (a *App) intervalChanged() {
	secs := refreshSeconds(a.refreshIdx)
	if a.store != nil {
		_ = a.store.Update(func(c *config.Config) { c.RefreshSeconds = secs })
	}
	if a.engine != nil {
		a.engine.SetInterval(time.Duration(secs) * time.Second)
	}
}

func refreshSeconds(idx int) int {
	if idx < 0 || idx >= len(refreshChoices) {
		return 60
	}
	return refreshChoices[idx]
}

func refreshIndex(secs int) int {
	for i, v := range refreshChoices {
		if v == secs {
			return i
		}
	}
	return 3
}

func rangeKey(idx int) string {
	switch idx {
	case 1:
		return market.Range1W
	case 2:
		return market.Range1M
	case 3:
		return market.Range3M
	case 4:
		return market.Range1Y
	case 5:
		return market.RangeYTD
	default:
		return market.Range1D
	}
}

// statusText is deliberately factual: an offline or disk-cached snapshot
// gets its own Stale badge instead of being described as a live sample.
func (a *App) statusText() string {
	if len(a.snap.Quotes) == 0 {
		return "no quotes yet"
	}
	return ago(a.snap.Updated, time.Now()) + " · " + formatTime(a.snap.Updated)
}

// errorsText is the compact, clickable diagnostics affordance in the top bar.
func (a *App) errorsText() string {
	return fmt.Sprintf("%d errors", a.snap.Errors)
}

func (a *App) symbolHintText() string {
	return a.symbolHint
}

// watchlistViewportHeight returns the shrink-to-fit viewport height for n
// rows, capped at watchVisibleRows (6 rows) so fewer symbols hug tightly
// without leaving an empty void above Detail.
func watchlistViewportHeight(n int) float32 {
	if n <= 0 {
		return 0
	}
	visible := min(n, watchVisibleRows)
	return float32(visible*watchRowHeight + (visible-1)*watchRowGap)
}

func (a *App) visibleQuotes() []market.Quote {
	out := make([]market.Quote, 0, len(a.snap.Quotes))
	for _, q := range a.snap.Quotes {
		cat := q.Category
		if cat == "" {
			cat = market.Classify(q.Symbol)
		}
		if a.filter == "" || cat == a.filter {
			out = append(out, q)
		}
	}
	return out
}
