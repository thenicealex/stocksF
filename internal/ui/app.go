// Package ui owns the native menu bar tray and the anchored flyout. It
// reads immutable market.Snapshot values and writes preferences through
// config.Store; it never performs network I/O itself.
package ui

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

const (
	trayID = "stocksf.ticker"

	// The tray title is padded to these widths so a monospaced ticker
	// keeps the same character count whatever the price and change do.
	traySymbolWidth = 8
	trayPriceWidth  = 10
	trayPctWidth    = 8

	// A definite scroll height keeps 15+ symbols from pushing the chart
	// and converter out of a FitContent flyout.
	watchlistHeight = 210

	maxSearchRows  = 6
	searchDebounce = 250 * time.Millisecond
	trayFlashTime  = 1500 * time.Millisecond
)

// refreshChoices are the footer's auto-refresh intervals, in seconds.
var refreshChoices = []int{30, 60, 300}

// searchOutcome is what a debounced lookup hands back to the main thread.
// It holds data only, never anything from a build pass.
type searchOutcome struct {
	gen     uint64
	query   string
	results []market.SearchResult
	offline bool
	err     error
}

// App is the native UI controller. All mutable state is touched on the
// main thread; OnQuotes marshals background updates onto it.
//
// Only app data and widget-bound values live here: never *mui.Context,
// mui.Element or chart parts, which expire with each build pass.
type App struct {
	store  *config.Store
	engine *market.Engine

	tray  *mygo.Tray
	panel *mygo.Window
	snap  market.Snapshot
	ready bool

	// Widget state, read and written by the view and its actions.
	filter     market.Category // "" means All
	selected   string
	rangeIdx   int
	refreshIdx int

	symbolInput string
	symbolHint  string

	fromCurrency string
	toCurrency   string
	fromText     string
	toText       string
	lastEdited   string // "from" or "to": which side the user typed in

	// Persistent crosshair choice for the detail chart. It survives
	// rebuilds and is reset by the actions that change symbol/range.
	hoverIdx int

	// Live search / autocomplete. searchFn is injectable (New defaults it
	// to market.SearchSymbols); searchMu guards only the mailbox that a
	// headless (run-loop-free) lookup publishes into.
	searchFn        func(context.Context, *http.Client, string) ([]market.SearchResult, bool, error)
	searchClient    *http.Client
	searchQuery     string
	searchResults   []market.SearchResult
	searchOffline   bool
	searchErr       string
	searchSel       int
	searchDismissed bool
	searchGen       uint64
	searchTimer     *time.Timer
	searchCancel    context.CancelFunc
	searchMu        sync.Mutex
	searchPending   *searchOutcome

	// Inline one-shot price alert editor.
	alertSymbol string
	alertDir    int // 0 = Above, 1 = Below
	alertTarget string
	alertHint   string

	// Tray rotation, login item and transient feedback.
	rotateTray    bool
	launchAtLogin bool
	footerStatus  string
	rotationStop  chan struct{}
	rotationIdx   int
	flashDir      int
	flashTimer    *time.Timer
	appearanceOff func()
	themeOff      func()
}

// New is a pure constructor: it must not touch mygo.App, so it is safe in
// tests and before the run loop starts. A nil engine (headless tests) is
// fine; the UI simply never asks it for a refresh.
func New(store *config.Store, engine *market.Engine) *App {
	a := &App{
		store:        store,
		engine:       engine,
		fromCurrency: "USD",
		toCurrency:   "CNY",
		fromText:     "100",
		lastEdited:   "from",
		hoverIdx:     -1,
		searchSel:    -1,
		searchFn:     market.SearchSymbols,
		searchClient: &http.Client{Timeout: 6 * time.Second},
	}
	if store != nil {
		cfg := store.Config()
		a.selected = cfg.Pinned
		a.fromCurrency = cfg.FromCurrency
		a.toCurrency = cfg.ToCurrency
		a.refreshIdx = refreshIndex(cfg.RefreshSeconds)
		a.rotateTray = cfg.RotateTray
		a.launchAtLogin = cfg.LaunchAtLogin
	}
	a.recompute()
	return a
}

// Ready is the mygo.App.WhenReady callback. main.go owns OnWillQuit, so
// this only builds the tray, its click handlers and the v0.2 timers.
func (a *App) Ready() {
	a.ready = true
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:              trayID,
		Title:           formatTrayPlaceholder("—"),
		MonospacedTitle: true,
		ToolTip:         "stocksF — market tracker",
	})
	if err != nil {
		a.ready = false
		return
	}
	a.tray = tray

	if a.store != nil {
		cfg := a.store.Config()
		a.rotateTray = cfg.RotateTray
		a.launchAtLogin = cfg.LaunchAtLogin
		// Reconcile only when the system disagrees with the saved
		// preference. SMAppService needs a real .app bundle; surface
		// failures in the footer instead of failing to launch the agent.
		if mygo.App.OpenAtLogin() != cfg.LaunchAtLogin {
			if err := mygo.App.SetOpenAtLogin(cfg.LaunchAtLogin); err != nil {
				a.footerStatus = "Login item unavailable"
			}
		}
	}

	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Open stocksF", Click: func(*mygo.MenuItem, *mygo.Window) { a.toggle() }},
		mygo.Separator(),
		{Role: mygo.RoleQuit},
	})
	if runtime.GOOS == "linux" {
		// AppIndicator reports no clicks: the menu is the only way in.
		tray.SetMenu(menu)
	} else {
		tray.OnClick(a.toggle)
		tray.OnRightClick(func() {
			if a.panel != nil {
				a.panel.Close()
			}
			// Only this popup has a menu, so primary clicks keep toggling.
			tray.SetMenu(menu)
			defer tray.SetMenu(nil)
			tray.PopUpMenu()
		})
	}

	a.appearanceOff = tray.OnAppearanceChange(func() {
		a.invalidatePanel()
		a.setTrayIcon(a.flashDir)
	})
	a.themeOff = mygo.Theme.OnUpdated(func() { a.invalidatePanel() })

	a.updateTray()
	a.startRotation()
}

// Reveal opens the flyout from a system notification click. It is a no-op
// when the panel is already open or the tray is not ready yet.
func (a *App) Reveal() {
	if !a.ready {
		return
	}
	mygo.RunOnMain(func() {
		if a.ready && a.tray != nil && a.panel == nil {
			a.toggle()
		}
	})
}

// OnQuotes accepts a snapshot from the engine goroutine. It never touches
// app state off the main thread.
func (a *App) OnQuotes(s market.Snapshot) {
	mygo.RunOnMain(func() { a.applyQuotes(s) })
}

// applyQuotes is the main-thread half of OnQuotes. Headless tests call it
// directly to feed a snapshot without a native run loop.
func (a *App) applyQuotes(s market.Snapshot) {
	previous := a.snap
	a.snap = s
	a.recompute()
	a.checkAlerts()
	a.updateTray()
	a.flashOnQuotes(previous)
	a.invalidatePanel()
}

// Cleanup releases native resources and stops every background ticker.
// main.go already calls it from its own OnWillQuit handler, so Ready
// deliberately registers none.
func (a *App) Cleanup() {
	a.stopRotation()
	a.stopSearch()
	if a.flashTimer != nil {
		a.flashTimer.Stop()
		a.flashTimer = nil
	}
	if a.appearanceOff != nil {
		a.appearanceOff()
		a.appearanceOff = nil
	}
	if a.themeOff != nil {
		a.themeOff()
		a.themeOff = nil
	}
	if a.panel != nil {
		a.panel.Close()
		a.panel = nil
	}
	if a.tray != nil {
		a.tray.Destroy()
		a.tray = nil
	}
	a.ready = false
}

// toggle opens the anchored flyout, or closes the open one. Focusable +
// Popover give us focus-loss and Escape dismissal for free.
func (a *App) toggle() {
	if a.panel != nil {
		a.panel.Close()
		return
	}
	if a.tray == nil {
		return
	}
	a.panel = mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:       a.tray,
		Placement:  mygo.PlacementBottom,
		Gap:        4,
		Width:      420,
		FitContent: true,
		MinWidth:   420,
		MaxWidth:   440,
		MinHeight:  420,
		MaxHeight:  760,
		Focusable:  true,
		Shadow:     true,
		Popover:    true,
		Content:    mui.View(a.view),
	})
	a.panel.OnClosed(func() { a.panel = nil })
}

func (a *App) invalidatePanel() {
	if a.panel != nil {
		a.panel.Invalidate()
	}
}

// updateTray keeps the shown ticker and its hover description current.
func (a *App) updateTray() {
	if a.tray == nil {
		return
	}
	shown := a.traySymbol()
	title := formatTrayPlaceholder(shown)
	tip := "stocksF — waiting for the first quotes"
	if q, ok := a.snap.Quote(shown); ok {
		title = formatTrayTitleFlash(q, a.flashDir)
		tip = fmt.Sprintf("stocksF · %s (%s) · %s %s · change %s (%s) · updated %s",
			q.Symbol, market.DisplayName(q.Symbol),
			q.Currency, formatPrice(q.Price),
			formatPct(q.ChangePct), formatChange(q.Change), formatTime(q.Updated))
		if q.Stale {
			tip += " · STALE / OFFLINE SAMPLE"
		}
	}
	a.tray.SetTitle(title)
	a.tray.SetToolTip(tip)
	a.setTrayIcon(a.flashDir)
}

func (a *App) pinned() string {
	if a.store == nil {
		return ""
	}
	return a.store.Config().Pinned
}

// ---- handled actions (never called unconditionally from the view) ----

func (a *App) setFilter(cat market.Category) { a.filter = cat }

func (a *App) selectSymbol(sym string) {
	a.selected = sym
	a.hoverIdx = -1
}

func (a *App) rangeChanged() { a.hoverIdx = -1 }

func (a *App) quit() {
	if a.ready {
		mygo.App.Quit()
	}
}

// refreshNow is the manual Refresh button. The engine drops overlapping
// calls, so a click never piles up network work.
func (a *App) refreshNow() {
	if a.engine == nil {
		return
	}
	go a.engine.Refresh(context.Background())
}

func (a *App) pin(sym string) {
	if a.store == nil {
		return
	}
	_ = a.store.Update(func(c *config.Config) { c.Pinned = sym })
	a.updateTray()
}

// moveSymbol reorders one watchlist entry and keeps the engine's fetch set
// in step with the persisted order.
func (a *App) moveSymbol(sym string, delta int) {
	if a.store == nil {
		return
	}
	moved := false
	if err := a.store.Update(func(c *config.Config) { moved = c.MoveSymbol(sym, delta) }); err != nil || !moved {
		return
	}
	if a.engine != nil {
		a.engine.SetSymbols(a.store.Config().Watchlist)
	}
	a.updateTray()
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
	a.ensureSelection()
	a.hoverIdx = -1
	if a.engine != nil {
		a.engine.SetSymbols(a.store.Config().Watchlist)
	}
	a.updateTray()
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
		a.fromText = formatAmount(back)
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
	a.toText = formatAmount(out)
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
	return 1
}

func rangeKey(idx int) string {
	switch idx {
	case 1:
		return market.Range1W
	case 2:
		return market.Range1M
	default:
		return market.Range1D
	}
}

func (a *App) statusText() string {
	if a.snap.Offline {
		return "OFFLINE · SAMPLE · " + ago(a.snap.Updated, time.Now())
	}
	if len(a.snap.Quotes) == 0 {
		return "no quotes yet"
	}
	s := ago(a.snap.Updated, time.Now()) + " · " + formatTime(a.snap.Updated)
	if a.snap.Errors > 0 {
		s += fmt.Sprintf(" · %d errors", a.snap.Errors)
	}
	return s
}

func (a *App) symbolHintText() string {
	if a.symbolHint != "" {
		return a.symbolHint
	}
	return "Add / remove with Enter · live search · aliases: BTC, GOLD, SPX, USD/CNY"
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

// formatTrayTitle keeps a fixed character count so monospaced ticks never
// jitter the menu bar horizontally.
func formatTrayTitle(q market.Quote) string { return formatTrayTitleFlash(q, 0) }

// formatTrayTitleFlash replaces the first separator with a one-rune
// ▲/▼ marker on a price move, or ~ for a stale/offline-sample quote, so
// the rune count never changes and a sample price is never mistaken for a
// live tick.
func formatTrayTitleFlash(q market.Quote, dir int) string {
	sep := " "
	switch {
	case dir > 0:
		sep = "▲"
	case dir < 0:
		sep = "▼"
	case q.Stale:
		sep = "~"
	}
	return pad(q.Symbol, traySymbolWidth) + sep +
		pad(formatPrice(q.Price), trayPriceWidth) + " " +
		pad(formatPct(q.ChangePct), trayPctWidth)
}

// formatTrayPlaceholder is the same width as a real tick, for the moments
// before the pinned quote arrives.
func formatTrayPlaceholder(sym string) string {
	return pad(sym, traySymbolWidth) + " " +
		pad("—", trayPriceWidth) + " " + pad("—", trayPctWidth)
}

func trayTitleWidth() int { return traySymbolWidth + 1 + trayPriceWidth + 1 + trayPctWidth }

func pad(s string, n int) string {
	r := []rune(s)
	if len(r) >= n {
		return string(r[:n])
	}
	return s + repeat(" ", n-len(r))
}

func repeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}
