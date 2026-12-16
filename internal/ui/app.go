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
	"stocksf/internal/update"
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
	flashGen      uint64
	flashTimer    *time.Timer
	flashDelay    time.Duration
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
	sw                     settingsWindow
	appVersion             string
	appBundleID            string
	exportPathFn           func() (string, error)
	importPathFn           func() (string, error)
	newTrayFn              func(mygo.TrayOptions) (*mygo.Tray, error)
	probeFn                func(context.Context) market.NetworkProbeResult
	updateCheckFn          func(context.Context, string) (update.CheckResult, error)
	updateInstallFn        func(context.Context, update.Release, func(update.Progress)) (update.InstallOutcome, error)
	quitFn                 func()
	runOnMainFn            func(func())
	updateTrayFn           func()
	setOpenAtLoginFn       func(bool) error
	hotkeyRegisterFn       func(string, mygo.GlobalShortcutOptions, func()) error
	hotkeyUnregisterFn     func(string)
	saveDialogFn           func() (string, error)
	openDialogFn           func() ([]string, error)
	errorDialogFn          func(string, string)
	themeSourceFn          func(mygo.ThemeSource)
	onInvalidateSettingsFn func()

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

// SetAppMeta configures the running application's version and bundle ID
// (sourced from mygo.json) for the in-app Software Update flow.
func (a *App) SetAppMeta(version, bundleID string) {
	if version != "" {
		a.appVersion = version
	}
	if bundleID != "" {
		a.appBundleID = bundleID
	}
}

func (a *App) isReady() bool { return a.ready.Load() }

func (a *App) runOnMain(fn func()) {
	if a.runOnMainFn != nil {
		a.runOnMainFn(fn)
		return
	}
	mygo.RunOnMain(fn)
}

func (a *App) hasTray() bool {
	return a.tray != nil || a.updateTrayFn != nil
}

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
	a.flashGen++
	a.flashDir = 0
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
	src := themeSourceFor(mode)
	if a.themeSourceFn != nil {
		a.themeSourceFn(src)
		return
	}
	mygo.Theme.SetSource(src)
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
	if a.updateTrayFn != nil {
		a.updateTrayFn()
		return
	}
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
