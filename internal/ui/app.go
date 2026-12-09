// Package ui owns the native menu bar tray and the anchored flyout. It
// reads immutable market.Snapshot values and writes preferences through
// config.Store; it never performs network I/O itself.
package ui

import (
	"context"
	"fmt"
	"runtime"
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
)

// refreshChoices are the footer's auto-refresh intervals, in seconds.
var refreshChoices = []int{30, 60, 300}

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
	}
	if store != nil {
		cfg := store.Config()
		a.selected = cfg.Pinned
		a.fromCurrency = cfg.FromCurrency
		a.toCurrency = cfg.ToCurrency
		a.refreshIdx = refreshIndex(cfg.RefreshSeconds)
	}
	a.recompute()
	return a
}

// Ready is the mygo.App.WhenReady callback. main.go owns OnWillQuit, so
// this only builds the tray and its click handlers.
func (a *App) Ready() {
	a.ready = true
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:              trayID,
		Title:           formatTrayPlaceholder("—"),
		MonospacedTitle: true,
		ToolTip:         "stocksF — market tracker",
	})
	if err != nil {
		return
	}
	a.tray = tray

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
	a.updateTray()
}

// OnQuotes accepts a snapshot from the engine goroutine. It never touches
// app state off the main thread.
func (a *App) OnQuotes(s market.Snapshot) {
	mygo.RunOnMain(func() {
		a.snap = s
		a.recompute()
		a.updateTray()
		if a.panel != nil {
			a.panel.Invalidate()
		}
	})
}

// Cleanup releases native resources. main.go already calls it from its
// own OnWillQuit handler, so Ready deliberately registers none.
func (a *App) Cleanup() {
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

// updateTray keeps the pinned ticker and its hover description current.
func (a *App) updateTray() {
	if a.tray == nil {
		return
	}
	pinned := a.pinned()
	title := formatTrayPlaceholder(pinned)
	tip := "stocksF — waiting for the first quotes"
	if q, ok := a.snap.Quote(pinned); ok {
		title = formatTrayTitle(q)
		tip = fmt.Sprintf("stocksF · %s (%s) · %s %s · change %s (%s) · updated %s",
			q.Symbol, market.DisplayName(q.Symbol),
			q.Currency, formatPrice(q.Price),
			formatPct(q.ChangePct), formatChange(q.Change), formatTime(q.Updated))
	}
	a.tray.SetTitle(title)
	a.tray.SetToolTip(tip)
}

func (a *App) pinned() string {
	if a.store == nil {
		return ""
	}
	return a.store.Config().Pinned
}

// ---- handled actions (never called unconditionally from the view) ----

func (a *App) setFilter(cat market.Category) { a.filter = cat }

func (a *App) selectSymbol(sym string) { a.selected = sym }

func (a *App) quit() { mygo.App.Quit() }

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

func (a *App) toggleSymbol() {
	sym := market.NormalizeSymbol(a.symbolInput)
	a.symbolInput = ""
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
	return "Add / remove with Enter · aliases: BTC, GOLD, SPX, USD/CNY"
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
func formatTrayTitle(q market.Quote) string {
	return pad(q.Symbol, traySymbolWidth) + " " +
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
