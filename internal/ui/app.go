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
	"sync/atomic"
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

	// Adaptive watchlist geometry: shrink-to-fit up to 6 two-line 3-zone rows,
	// then scroll smoothly with a subtle card-matched bottom fade.
	watchRowHeight   = 40
	watchRowGap      = 2
	watchVisibleRows = 6
	watchlistHeight  = watchVisibleRows*watchRowHeight + (watchVisibleRows-1)*watchRowGap

	maxSearchRows  = 6
	searchDebounce = 250 * time.Millisecond
	trayFlashTime  = 1500 * time.Millisecond
)

// refreshChoices are the auto-refresh intervals (in seconds) exposed in
// Settings ▸ Refresh Interval ▸.
var refreshChoices = []int{5, 15, 30, 60, 300}

// searchOutcome is what a debounced lookup hands back to the main thread.
// It holds data only, never anything from a build pass.
type searchOutcome struct {
	gen     uint64
	query   string
	results []market.SearchResult
	offline bool
	err     error
}

// searchState groups symbol input and live autocomplete state.
type searchState struct {
	symbolInput     string
	symbolHint      string
	symbolHandle    mui.Handle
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
}

// alertState groups inline price alert editing and startup notification queuing.
type alertState struct {
	alertSymbol       string
	alertDir          int // 0 = Above, 1 = Below
	alertTarget       string
	alertHint         string
	alertTargetHandle mui.Handle
	notifyFn          func(id, title, subtitle, body string)
	pendingAlerts     []pendingAlert
}

// converterState groups the two-way currency converter widget bindings.
type converterState struct {
	fromCurrency     string
	toCurrency       string
	fromText         string
	toText           string
	lastEdited       string // "from" or "to": which side the user typed in
	fromAmountHandle mui.Handle
	toAmountHandle   mui.Handle
}

// prefsState holds widget-bound mirrors of config.Config synchronized through
// the single syncFromConfig entry point so New and reloadFromStore never drift.
type prefsState struct {
	refreshIdx       int
	rotateTray       bool
	launchAtLogin    bool
	proxyIdx         int
	proxyURLText     string
	trayFormatIdx    int
	hotkeyText       string
	lastHotkey       string
	registeredHotkey string
	smartPower       bool
	wsEnabled        bool
	colorIdx         int
	themeMode        string
	settingsStatus   string
}

// trayState groups menu bar tray timers, cache key, and appearance listeners.
type trayState struct {
	trayMenu      *mygo.Menu
	trayCacheKey  string
	footerStatus  string
	rotationStop  chan struct{}
	rotationIdx   int
	flashDir      int
	flashTimer    *time.Timer
	appearanceOff func()
	themeOff      func()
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
	ready atomic.Bool

	// Main flyout view state.
	filter          market.Category // "" means All
	filterIdx       int
	selected        string
	rangeIdx        int
	diagnosticsOpen bool
	focusedRow      string
	dismissCount    int
	refreshing      atomic.Bool

	// Persistent crosshair choice & cached chart geometry.
	hoverIdx   int
	sparkCache map[string]*sparkCacheEntry
	chartCache detailChartCache

	// Domain-grouped sub-states.
	searchState
	alertState
	converterState
	prefsState
	trayState

	// Standalone Settings window state & injectable hooks.
	sw           settingsWindow
	exportPathFn func() (string, error)
	importPathFn func() (string, error)
	newTrayFn    func(mygo.TrayOptions) (*mygo.Tray, error)
	probeFn      func(context.Context) market.NetworkProbeResult

	// Latest-wins mailbox for OnQuotes so bursts of snapshots never pile up
	// redundant work on the UI run loop or apply out of sequence.
	quoteMu        sync.Mutex
	pendingSnap    *market.Snapshot
	quoteScheduled bool
	lastAppliedSeq uint64
}

// syncFromConfig is the single source of truth for projecting persisted
// config.Config values into App's widget-bound fields.
func (a *App) syncFromConfig(cfg config.Config) {
	a.fromCurrency = cfg.FromCurrency
	a.toCurrency = cfg.ToCurrency
	a.refreshIdx = refreshIndex(cfg.RefreshSeconds)
	a.rotateTray = cfg.RotateTray
	a.launchAtLogin = cfg.LaunchAtLogin
	a.proxyIdx = proxyIndex(cfg.ProxyMode)
	a.proxyURLText = cfg.ProxyURL
	a.trayFormatIdx = trayFormatIndex(cfg.TrayFormat)
	a.hotkeyText = cfg.GlobalHotkey
	if cfg.GlobalHotkey != "" {
		a.lastHotkey = cfg.GlobalHotkey
	}
	a.themeMode = config.NormalizeThemeMode(cfg.ThemeMode)
	setRedUp(cfg.RedUp())
	a.syncSettingsFields()
}

// New is a pure constructor: it must not touch mygo.App, so it is safe in
// tests and before the run loop starts. A nil engine (headless tests) is
// fine; the UI simply never asks it for a refresh.
func New(store *config.Store, engine *market.Engine) *App {
	a := &App{
		store:    store,
		engine:   engine,
		hoverIdx: -1,
		converterState: converterState{
			fromCurrency: "USD",
			toCurrency:   "CNY",
			fromText:     "100",
			lastEdited:   "from",
		},
		searchState: searchState{
			searchSel:    -1,
			searchFn:     market.SearchSymbols,
			searchClient: &http.Client{Timeout: 6 * time.Second},
		},
		prefsState: prefsState{
			themeMode: config.ThemeAuto,
		},
	}
	if engine != nil {
		// Share the engine's proxy-aware client so live symbol search uses
		// exactly the same route as quotes and follows SetProxy changes.
		a.searchClient = engine.HTTPClient()
	}
	if store != nil {
		cfg := store.Config()
		a.selected = cfg.Pinned
		a.syncFromConfig(cfg)
	} else {
		setRedUp(false)
	}
	a.recompute()
	return a
}

func (a *App) isReady() bool { return a.ready.Load() }

// Ready is the mygo.App.WhenReady callback. main.go owns OnWillQuit, so
// this only builds the tray, its click handlers and the v0.2 timers.
func (a *App) Ready() {
	a.ready.Store(true)
	initialTitle := formatTrayPlaceholder("—")
	if runtime.GOOS == "darwin" {
		initialTitle = ""
	}
	newTray := a.newTrayFn
	if newTray == nil {
		newTray = mygo.NewTray
	}
	tray, err := newTray(mygo.TrayOptions{
		ID:              trayID,
		Title:           initialTitle,
		MonospacedTitle: true,
		ToolTip:         "stocksF — market tracker",
	})
	if err != nil {
		// The native run loop is active even when the status item fails, so
		// keep a.ready = true and flush queued alerts instead of dropping them.
		a.footerStatus = "Menu bar tray unavailable: " + shortError(err.Error())
		a.flushPendingAlerts()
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
		if cfg.GlobalHotkey != "" {
			if err := a.applyGlobalHotkey(cfg.GlobalHotkey); err != nil {
				a.footerStatus = "Hotkey unavailable: " + shortError(err.Error())
			}
		}
	}

	a.trayMenu = a.buildTrayMenu()
	if runtime.GOOS == "linux" {
		// AppIndicator reports no clicks: the menu is the only way in.
		tray.SetMenu(a.trayMenu)
	} else {
		tray.OnClick(a.toggle)
		tray.OnRightClick(func() {
			if a.panel != nil {
				a.panel.Close()
			}
			// Rebuild on each popup so checkmarks reflect the latest state,
			// and keep a reference on App so menu item callbacks stay alive.
			a.trayMenu = a.buildTrayMenu()
			// Only this popup has a menu, so primary clicks keep toggling.
			tray.SetMenu(a.trayMenu)
			defer tray.SetMenu(nil)
			tray.PopUpMenu()
		})
	}

	a.appearanceOff = tray.OnAppearanceChange(func() {
		a.invalidatePanel()
		a.trayCacheKey = ""
		a.updateTray()
	})
	a.themeOff = mygo.Theme.OnUpdated(func() {
		a.invalidatePanel()
		a.invalidateSettings()
	})
	a.applyNativeTheme(a.themeMode)

	a.updateTray()
	a.startRotation()
	a.flushPendingAlerts()
}

// Reveal opens the flyout from a system notification click. It is a no-op
// when the panel is already open or the tray is not ready yet.
func (a *App) Reveal() {
	if !a.isReady() {
		return
	}
	mygo.RunOnMain(func() {
		if a.isReady() && a.tray != nil && a.panel == nil {
			a.toggle()
		}
	})
}

// OnQuotes accepts a snapshot from the engine goroutine. It coalesces bursts
// (latest-wins) so main-thread stalls never build a backlog of obsolete
// renders, and it never touches app state off the main thread.
func (a *App) OnQuotes(s market.Snapshot) {
	a.quoteMu.Lock()
	if a.pendingSnap != nil && s.Seq != 0 && a.pendingSnap.Seq > s.Seq {
		a.quoteMu.Unlock()
		return
	}
	snapCopy := s
	a.pendingSnap = &snapCopy
	if a.quoteScheduled {
		a.quoteMu.Unlock()
		return
	}
	a.quoteScheduled = true
	a.quoteMu.Unlock()

	mygo.RunOnMain(func() {
		a.quoteMu.Lock()
		next := a.pendingSnap
		a.pendingSnap = nil
		a.quoteScheduled = false
		a.quoteMu.Unlock()
		if next != nil {
			a.applyQuotes(*next)
		}
	})
}

// applyQuotes is the main-thread half of OnQuotes. Headless tests call it
// directly to feed a snapshot without a native run loop.
func (a *App) applyQuotes(s market.Snapshot) {
	if s.Seq != 0 {
		if s.Seq < a.lastAppliedSeq {
			return
		}
		a.lastAppliedSeq = s.Seq
	}
	previous := a.snap
	a.snap = s
	a.syncSnapshotOrder()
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
	a.quoteMu.Lock()
	a.pendingSnap = nil
	a.quoteScheduled = false
	a.quoteMu.Unlock()
	a.clearGlobalHotkey()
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
	a.destroySettings()
	a.sw.probing = false
	if a.store != nil {
		_ = a.store.Flush()
	}
	if a.panel != nil {
		a.panel.Close()
		a.panel = nil
	}
	if a.engine != nil {
		a.engine.SetForeground(false)
	}
	if a.tray != nil {
		a.tray.Destroy()
		a.tray = nil
	}
	a.trayMenu = nil
	a.ready.Store(false)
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
		Tray:         a.tray,
		Placement:    mygo.PlacementBottom,
		Gap:          6,
		Width:        420,
		FitContent:   true,
		MinWidth:     420,
		MaxWidth:     440,
		MinHeight:    300,
		MaxHeight:    760,
		Focusable:    true,
		Shadow:       true,
		Vibrancy:     mygo.VibrancyGlass,
		CornerRadius: int(RadiusFlyout),
		Content:      mui.View(a.view),
	})
	a.panel.OnClosed(func() {
		a.panel = nil
		if a.engine != nil {
			a.engine.SetForeground(false)
		}
	})
	if a.engine != nil {
		a.engine.SetForeground(true)
	}
}

func (a *App) invalidatePanel() {
	if a.panel != nil {
		a.panel.Invalidate()
	}
}

func themeSourceFor(mode string) mygo.ThemeSource {
	switch config.NormalizeThemeMode(mode) {
	case config.ThemeLight:
		return mygo.ThemeLight
	case config.ThemeDark:
		return mygo.ThemeDark
	default:
		return mygo.ThemeSystem
	}
}

func (a *App) applyNativeTheme(mode string) {
	if !a.isReady() {
		return
	}
	mygo.Theme.SetSource(themeSourceFor(mode))
}

// applyViewTheme enforces the effective light/dark mui.Theme on c so both the
// flyout and Settings window repaint immediately in live and headless runs.
func (a *App) applyViewTheme(c *mui.Context) *mui.Theme {
	t := c.Theme()
	wantDark := resolveDarkMode(a.themeMode, t != nil && t.Dark)
	if t == nil || t.Dark != wantDark {
		if wantDark {
			c.SetTheme(mui.DarkTheme())
		} else {
			c.SetTheme(mui.LightTheme())
		}
		t = c.Theme()
	}
	return t
}

// setThemeMode persists "auto" | "light" | "dark", updates native macOS
// window appearance via mygo.Theme.SetSource, and repaints all open windows.
func (a *App) setThemeMode(mode string) {
	norm := config.NormalizeThemeMode(mode)
	if a.themeMode == norm {
		return
	}
	a.themeMode = norm
	if a.store != nil {
		a.store.UpdateAsync(func(c *config.Config) { c.ThemeMode = norm })
	}
	a.applyNativeTheme(norm)
	a.invalidatePanel()
	a.invalidateSettings()
}

// updateTray keeps the shown ticker and its hover description current.
func (a *App) updateTray() {
	if a.tray == nil {
		return
	}
	shown := a.traySymbol()
	mode := trayFormatMode(a.trayFormatIdx)
	title := formatTrayPlaceholderMode(shown, mode)
	tip := "stocksF — waiting for the first quotes"
	q, hasQuote := a.snap.Quote(shown)
	if hasQuote {
		title = formatTrayTitleMode(q, a.flashDir, mode)
		label := q.Symbol
		if sub := symbolSubtitle(q.Symbol, q.Name); sub != "" {
			label = fmt.Sprintf("%s (%s)", q.Symbol, sub)
		}
		tip = fmt.Sprintf("stocksF · %s · %s %s · change %s (%s) · updated %s",
			label,
			q.Currency, formatPrice(q.Price),
			formatPct(q.ChangePct), formatChange(q.Change), formatTime(q.Updated))
		if q.Stale {
			if a.snap.Cached {
				tip += " · STALE / DISK CACHE"
			} else {
				tip += " · STALE / OFFLINE"
			}
		}
	}
	a.tray.SetToolTip(tip)
	if runtime.GOOS == "darwin" {
		// macOS renders the full multi-color Retina ticker (glowing status dot
		// + crisp symbol + tabular price + emerald/rose change %) as an 18pt
		// @2x transparent PNG so it matches the Liquid Glass design 1:1.
		spec := trayTickerSpecFor(shown, q, hasQuote, a.snap, a.flashDir, mode, a.tray.Dark())
		if key := spec.cacheKey(); key != a.trayCacheKey {
			a.trayCacheKey = key
			a.tray.SetTitle("")
			_ = a.tray.SetIcon(renderTrayTickerPNG(spec), false)
		}
		return
	}
	a.tray.SetTitle(title)
	a.setTrayIconFor(q, hasQuote, a.flashDir)
}

func (a *App) pinned() string {
	if a.store == nil {
		return ""
	}
	return a.store.Config().Pinned
}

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

// formatTrayTitleMode formats the menu bar ticker according to the user's
// chosen display format: Standard ("ANT 116.20 -1.92%"), Compact ("ANT 116.20"),
// or Price Only ("116.20").
func formatTrayTitleMode(q market.Quote, dir int, mode string) string {
	sep := " "
	prefix := ""
	switch {
	case dir > 0:
		sep, prefix = "▲", "▲"
	case dir < 0:
		sep, prefix = "▼", "▼"
	case q.Stale:
		sep, prefix = "~", "~"
	}
	switch mode {
	case config.TrayCompact:
		return q.Symbol + sep + formatPrice(q.Price)
	case config.TrayPriceOnly:
		return prefix + formatPrice(q.Price)
	default:
		return formatTrayTitleFlash(q, dir)
	}
}

func formatTrayPlaceholderMode(sym, mode string) string {
	switch mode {
	case config.TrayCompact:
		return sym + " —"
	case config.TrayPriceOnly:
		return "—"
	default:
		return formatTrayPlaceholder(sym)
	}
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
