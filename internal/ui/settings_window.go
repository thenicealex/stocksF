package ui

import (
	"fmt"

	"github.com/egoist/mygo"
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/update"
)

const (
	settingsWinW = 660
	settingsWinH = 470
	sidebarW     = 200
)

// settingsWindow is the data-only state of the standalone Settings window.
// Like the rest of App it never holds a *mui.Context or Element.
type settingsWindow struct {
	win         *mygo.Window
	quitting    bool
	opens       int // OpenSettings calls (headless tests count them)
	hides       int // hideSettings calls
	invalidates int // invalidateSettings calls (headless tests count them)

	section      int
	filter       string
	filterHandle mui.Handle
	focusFilter  bool

	intervalSeg int
	rotationSeg int

	recording   bool
	captureText string
	hotkeyErr   string

	proxyErr           string
	proxyFocused       bool
	pendingProxyCommit bool

	probing     bool
	probeText   string
	probeFailed bool
	cacheNote   string

	updateState    int
	updateRelease  *update.Release
	updateProgress int
	updateText     string
	updateFailed   bool
}

// OpenSettingsTab opens the Settings window directly to the given section tab
// (secGeneral..secData), clamping out-of-range values to valid bounds.
func (a *App) OpenSettingsTab(tab int) {
	if tab < 0 {
		tab = 0
	} else if tab >= len(settingsSectionNames) {
		tab = len(settingsSectionNames) - 1
	}
	a.selectSection(tab)
	a.sw.filter = ""
	a.OpenSettings()
	a.invalidateSettings()
}

// OpenSettings opens the single Settings window, or unhides and focuses it.
// It always activates the accessory-policy app first: without that, a
// menu bar agent's window shows but never becomes key, so text fields and
// shortcuts would not receive keyboard input.
func (a *App) OpenSettings() {
	a.sw.opens++
	if !a.isReady() {
		return // the window needs a run loop; headless runs only count the call
	}
	if a.panel != nil {
		a.panel.Close()
	}
	if a.sw.win == nil {
		a.createSettingsWindow()
	}
	a.syncSettingsFields()
	a.sw.focusFilter = true
	mygo.App.Focus()
	a.sw.win.Show()
	a.sw.win.Focus()
	a.sw.win.Invalidate()
}

func (a *App) createSettingsWindow() {
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:             "stocksF Settings",
		Width:             settingsWinW,
		Height:            settingsWinH,
		UseContentSize:    true,
		MinWidth:          settingsWinW,
		MinHeight:         settingsWinH,
		MaxWidth:          settingsWinW,
		MaxHeight:         settingsWinH,
		DisableResize:     true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		TitleBarStyle:     mygo.TitleBarHiddenInset,
		Transparent:       true,
		Vibrancy:          mygo.VibrancyGlass,
		Content:           mui.View(a.settingsView),
	})
	a.sw.win = w
	// Closing hides instead of quitting the agent. Unlike the flyout popover,
	// the window deliberately ignores focus loss so users can switch apps to
	// copy a proxy URL.
	w.OnClose(func(e *mygo.CloseEvent) {
		if a.sw.quitting {
			return
		}
		e.PreventDefault()
		a.hideSettings()
	})
	w.OnClosed(func() {
		if a.sw.win == w {
			a.sw.win = nil
		}
	})
}

// hideSettings hides the window without destroying it.
func (a *App) hideSettings() {
	a.sw.hides++
	a.sw.proxyFocused = false
	a.cancelRecording()
	if a.sw.win != nil {
		a.sw.win.Hide()
	}
}

// invalidateSettings repaints the window when it exists.
func (a *App) invalidateSettings() {
	a.sw.invalidates++
	if a.onInvalidateSettingsFn != nil {
		a.onInvalidateSettingsFn()
	}
	if a.sw.win != nil {
		a.sw.win.Invalidate()
	}
}

// destroySettings releases the window on quit.
func (a *App) destroySettings() {
	a.sw.quitting = true
	if a.sw.win != nil {
		a.sw.win.Destroy()
		a.sw.win = nil
	}
}

// dialogParent is the window native file panels attach to.
func (a *App) dialogParent() *mygo.Window {
	if a.sw.win != nil && a.sw.win.IsVisible() {
		return a.sw.win
	}
	return a.panel
}

// drainSettings applies work queued by the previous frame, such as a Custom
// Proxy URL commit triggered by the input losing focus. Like drainSearch it
// runs at the top of the view, before anything reads the state.
func (a *App) drainSettings() {
	if a.sw.pendingProxyCommit {
		a.sw.pendingProxyCommit = false
		a.commitProxyURL()
	}
}

// settingsView builds one frame of the floating-sidebar dual-pane window.
func (a *App) settingsView(c *mui.Context) {
	a.drainSettings()
	a.syncSettingsFields()
	t := a.applyViewTheme(c)
	ds := tokens(t)

	if !a.sw.recording {
		c.OnWindowShortcut(mui.Cmd, mui.KeyW, a.hideSettings)
		c.OnWindowShortcut(mui.Cmd, mui.KeyComma, a.OpenSettings)
	}
	// Esc closes the window, except while a hotkey is being recorded, where
	// it cancels the recording instead.
	c.OnWindowShortcut(0, mui.KeyEscape, func() {
		if a.sw.recording {
			a.cancelRecording()
			return
		}
		a.hideSettings()
	})

	c.Root().Background(mui.Transparent)
	canvasBg := ds.BgCanvas
	if !ds.Dark {
		canvasBg = mui.RGBA(236, 242, 250, 0.48)
	}
	mui.Row(c).Fill().AlignItems(mui.Stretch).Padding(10).Gap(0).Background(canvasBg).Children(func() {
		a.settingsSidebar(c, ds)
		a.settingsContent(c, ds)
	})
}

// settingsContent is the right pane: a scrollable column of inset grouped
// glass cards under a section title and one-line subtitle.
func (a *App) settingsContent(c *mui.Context, ds DesignTokens) {
	mui.Column(c.Key("settingsPane")).Grow(1).Padding(14, 18).Gap(SpaceMD).Children(func() {
		title, subtitle := a.settingsHeading()
		mui.Column(c.Key("settingsHead")).Gap(3).DragWindow().Children(func() {
			mui.Text(c, title).FontSize(17).Bold().TextColor(ds.TextPrimary).SingleLine()
			mui.Text(c, subtitle).FontSize(11.5).TextColor(ds.TextSecondary).SingleLine().Ellipsis("…")
		})
		mui.Scroll(c.Key("settingsScroll")).Grow(1).Gap(SpaceMD).
			ScrollbarAxes(false, true).
			ScrollbarStyle(mui.ScrollbarStyle{
				ThumbWidth: 4,
				Track:      mui.Transparent,
				Thumb:      ds.TextSecondary.Alpha(0.34),
				Hover:      ds.TextPrimary.Alpha(0.5),
			}).Children(func() {
			if a.sw.filter != "" {
				a.sw.proxyFocused = false
				a.settingsResults(c, ds)
			} else {
				if a.sw.section != secNetwork {
					a.sw.proxyFocused = false
				}
				switch a.sw.section {
				case secMenuBar:
					a.menuBarSection(c, ds)
				case secNetwork:
					a.networkSection(c, ds)
				case secData:
					a.dataSection(c, ds)
				default:
					a.generalSection(c, ds)
				}
			}
			if a.settingsStatus != "" {
				mui.Text(c, a.settingsStatus).FontSize(ds.FontCaption).
					TextColor(ds.TextMuted).SingleLine().Ellipsis("…")
			}
		})
	})
}

func (a *App) settingsHeading() (string, string) {
	if a.sw.filter != "" {
		n := len(a.settingsMatches())
		word := "settings match"
		if n == 1 {
			word = "setting matches"
		}
		return "Search Results", fmt.Sprintf("%d %s “%s”", n, word, a.sw.filter)
	}
	switch a.sw.section {
	case secMenuBar:
		return "Menu Bar", "Ticker format, rotation & color convention"
	case secNetwork:
		return "Network", "Proxy routing & real-time feeds"
	case secData:
		return "Data", "Price alerts, cache & backups"
	}
	return "General", "Startup, global shortcut & polling cadence"
}

// settingsResults lists the filtered settings; choosing one jumps straight
// to its section.
func (a *App) settingsResults(c *mui.Context, ds DesignTokens) {
	matches := a.settingsMatches()
	if len(matches) == 0 {
		settingsCard(c, ds, "results", func() {
			mui.Row(c.Key("noResults")).Padding(18, 14).Children(func() {
				mui.Text(c, "No matching settings").FontSize(ds.FontBody).TextColor(ds.TextSecondary)
			})
		})
		return
	}
	settingsCard(c, ds, "results", func() {
		for i, e := range matches {
			e := e
			if i > 0 {
				settingsDivider(c, ds, fmt.Sprintf("rd:%d", i))
			}
			row := mui.Row(c.Key(fmt.Sprintf("result:%d", i))).
				Padding(10, 14).Gap(8).AlignItems(mui.Center).
				Label("Open " + e.title).
				OnClick(func() { a.jumpToSetting(e.section) })
			if row.Hovered() {
				row.Background(ds.BgControl.Alpha(0.5))
			}
			row.Children(func() {
				mui.Text(c, e.title).FontSize(12.5).TextColor(ds.TextPrimary).SingleLine().Grow(1)
				mui.Text(c, settingsSectionNames[e.section]).FontSize(10.5).
					TextColor(ds.TextMuted).SingleLine()
				mui.Row(c.Key(fmt.Sprintf("chev:%d", i))).Size(12, 14).Shrink(0).
					AlignItems(mui.Center).Justify(mui.Center).Children(func() {
					RenderIcon(c, IconChevronRight, 11, ds.TextMuted)
				})
			})
		}
	})
}
