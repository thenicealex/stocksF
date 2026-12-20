package ui

import (
	"fmt"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
)

// ---- General ---------------------------------------------------------------

func (a *App) generalSection(c *mui.Context, ds DesignTokens) {
	settingsCard(c, ds, "startup", func() {
		settingRow(c, ds, "login", "Launch at Login", "Start stocksF automatically in menu bar", func() {
			settingsSwitch(c, "sw:login", "Launch at Login switch", &a.launchAtLogin, a.launchAtLoginChanged)
		})
		settingsDivider(c, ds, "startup")
		settingRow(c, ds, "hotkey", "Global Hotkey", "Toggle flyout from any workspace", func() {
			a.hotkeyRecorder(c, ds)
		})
		if a.sw.hotkeyErr != "" {
			mui.Row(c.Key("hotkeyErr")).Padding(0, 14).Children(func() {
				mui.Text(c, a.sw.hotkeyErr).FontSize(10.5).TextColor(ds.Negative).SingleLine().Ellipsis("…")
			})
			mui.Box(c.Key("hotkeyErrPad")).Height(8)
		}
	})
	settingsCard(c, ds, "polling", func() {
		settingRow(c, ds, "interval", "Refresh Interval", "REST polling cadence for quotes", func() {
			glassSegmented(c, ds, "seg:interval", &a.sw.intervalSeg,
				[]string{"30s", "60s", "5m"}, false, a.settingsIntervalChanged)
		})
		settingsDivider(c, ds, "polling")
		settingRow(c, ds, "power", "Smart Power", "Slow polling when markets close or Mac sleeps", func() {
			settingsSwitch(c, "sw:power", "Smart Power switch", &a.smartPower, a.smartPowerChanged)
		})
	})
	settingsCard(c, ds, "update", func() {
		settingRow(c, ds, "softwareUpdate", "Software Update", "Version "+a.displayVersion(), func() {
			btn := iconActionButton(c, ds, "updateAction", a.updateActionIcon(),
				a.updateActionLabel(), "Software update action",
				"Check GitHub Releases and install updates", a.triggerUpdateAction)
			if a.updateBusy() {
				btn.Disabled(true)
			}
		})
		if a.sw.updateText != "" {
			settingsDivider(c, ds, "update1")
			ink := ds.TextSecondary
			if a.sw.updateFailed {
				ink = ds.Negative
			} else if a.sw.updateState == updAvailable {
				ink = ds.Accent
			}
			mui.Row(c.Key("updateStatus")).Padding(9, 14).Children(func() {
				mui.Text(c, a.sw.updateText).Font(FontMono).FontSize(10.5).TextColor(ink).
					SingleLine().Ellipsis("…")
			})
		}
	})
}

// hotkeyRecorder is the interactive Global Hotkey Recorder: a capsule showing
// the current shortcut that, once clicked, listens for the next modifier+key
// press, plus a compact × to clear it.
func (a *App) hotkeyRecorder(c *mui.Context, ds DesignTokens) {
	mui.Row(c.Key("hkCtl")).Gap(6).AlignItems(mui.Center).Shrink(0).Children(func() {
		if a.sw.recording {
			mui.TextInput(c.Key("hkCapture"), &a.sw.captureText).
				Placeholder("Press shortcut…").Label("Recording hotkey").
				ReadOnly(true).AutoFocus().
				Width(124).Height(28).Padding(0, 10).Radius(14).
				Background(ds.BgWell).Border(1.5, ds.Accent).
				TextColor(ds.TextPrimary).FontSize(12).
				OnTextKey(func(k mui.TextKey) bool { return a.handleRecordKey(k.Mods, k.Key) })
		} else {
			label := "Not Set"
			ink := ds.TextMuted
			if a.hotkeyText != "" {
				label, ink = hotkeyGlyphs(a.hotkeyText), ds.TextPrimary
			}
			btn := mui.Row(c.Key("hkBtn")).Width(124).Height(28).Radius(14).
				Padding(0, 10).Gap(6).
				Justify(mui.Center).AlignItems(mui.Center).
				Focusable().Label("Record hotkey").Tooltip("Click, then press a shortcut").
				OnClick(a.beginRecording)
			if btn.Hovered() {
				btn.Background(ds.BgWell.Alpha(0.9))
			} else {
				btn.Background(ds.BgWell)
			}
			btn.DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, r.H/2, pt.RimTop.Alpha(0.5), pt.RimBottom)
			}).Children(func() {
				RenderIcon(c, IconKeyboard, 12.5, ds.TextSecondary)
				mui.Text(c, label).Font(FontMono).FontSize(12.5).TextColor(ink).SingleLine().NoWrap()
			})
		}
		clr := mui.Row(c.Key("hkClear")).Size(26, 26).Radius(13).Shrink(0).
			AlignItems(mui.Center).Justify(mui.Center).
			Label("Clear hotkey").Tooltip("Disable the global hotkey").
			Disabled(a.hotkeyText == "" && !a.sw.recording).
			OnClick(a.clearHotkey)
		clrHover := clr.Hovered()
		clrInk := ds.TextSecondary
		if clrHover {
			clr.Background(ds.BgControlHover)
			clrInk = ds.TextPrimary
		} else {
			clr.Background(ds.BgControl)
		}
		clr.Children(func() {
			RenderIcon(c, IconClose, 11.5, clrInk)
		})
	})
}

// ---- Menu Bar --------------------------------------------------------------

func (a *App) menuBarSection(c *mui.Context, ds DesignTokens) {
	settingsCard(c, ds, "preview", func() {
		mui.Column(c.Key("pvWrap")).Padding(12, 14).Gap(9).Children(func() {
			mui.Row(c.Key("pvTitle")).AlignItems(mui.Center).Children(func() {
				mui.Text(c, "Live Menu Bar Preview").FontSize(12.5).TextColor(ds.TextPrimary).SingleLine()
				mui.Spacer(c)
				mui.Text(c, "updates as you change options").FontSize(10).TextColor(ds.TextMuted).SingleLine()
			})
			a.menuBarPreview(c)
		})
	})
	settingsCard(c, ds, "display", func() {
		settingRow(c, ds, "trayFormat", "Tray Format", "How the ticker reads in the menu bar", func() {
			glassSegmented(c, ds, "seg:trayFormat", &a.trayFormatIdx,
				[]string{"Standard", "Compact", "Price Only"}, false, a.settingsTrayFormatChanged)
		})
		settingsDivider(c, ds, "display1")
		settingRow(c, ds, "rotate", "Rotate Pinned Tickers", "Cycle through your watchlist", func() {
			settingsSwitch(c, "sw:rotate", "Rotate Pinned Tickers switch", &a.rotateTray, a.rotationChanged)
		})
		if a.rotateTray {
			settingsDivider(c, ds, "display2")
			settingRow(c, ds, "rotation", "Rotation Interval", "Seconds each ticker stays", func() {
				glassSegmented(c, ds, "seg:rotation", &a.sw.rotationSeg,
					[]string{"5s", "10s", "30s"}, false, a.settingsRotationChanged)
			})
		}
		settingsDivider(c, ds, "display3")
		settingRow(c, ds, "color", "Color Convention", "Up and down colors across the app", func() {
			glassSegmented(c, ds, "seg:color", &a.colorIdx,
				[]string{"Green Up", "Red Up"}, false, a.colorChanged)
		})
	})
}

// menuBarPreview simulates the macOS menu bar strip with the ticker exactly
// as the tray will show it. The strip is always dark, like a real menu bar
// over a dark wallpaper, so it uses the dark token set.
func (a *App) menuBarPreview(c *mui.Context) {
	dark := tokens(&mui.Theme{Dark: true})
	shown := a.traySymbol()
	q, hasQuote := a.snap.Quote(shown)
	sym, price, pct, dir, _ := a.trayPreviewParts()
	mode := trayFormatMode(a.trayFormatIdx)
	dot := dark.TextMuted
	pctInk := dark.TextSecondary
	switch {
	case dir > 0:
		pctInk = dark.Up
	case dir < 0:
		pctInk = dark.Down
	}
	switch trayStatusFor(q, hasQuote, a.snap, 0) {
	case trayStatusUp:
		dot = dark.Up
	case trayStatusDown:
		dot = dark.Down
	case trayStatusStale:
		dot = dark.Warning
	case trayStatusFlat:
		dot = dark.TextSecondary
	}
	mui.Row(c.Key("pvStrip")).Height(30).Padding(0, 12).Gap(7).AlignItems(mui.Center).
		Radius(8).Background(mui.RGBA(7, 10, 18, 0.86)).
		Label("Menu bar preview").
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			paintGlassRim(p, r, 8, mui.RGBA(255, 255, 255, 0.10), mui.RGBA(255, 255, 255, 0.03))
		}).Children(func() {
		mui.Box(c.Key("pvDot")).Size(7, 7).Radius(3.5).Shrink(0).Background(dot)
		mono := func(s string, ink mui.Color) {
			mui.Text(c, s).Font(FontMono).FontSize(12.5).TextColor(ink).SingleLine().NoWrap()
		}
		switch mode {
		case config.TrayPriceOnly:
			mono(price, dark.TextPrimary)
		case config.TrayCompact:
			mui.Text(c, sym).FontSize(12.5).Bold().TextColor(dark.TextPrimary).SingleLine().NoWrap()
			mono(price, dark.TextPrimary)
		default:
			mui.Text(c, sym).FontSize(12.5).Bold().TextColor(dark.TextPrimary).SingleLine().NoWrap()
			mono(price, dark.TextPrimary)
			mono(pct, pctInk)
		}
	})
}

// ---- Network ---------------------------------------------------------------

func (a *App) networkSection(c *mui.Context, ds DesignTokens) {
	custom := proxyMode(a.proxyIdx) == config.ProxyCustom
	settingsCard(c, ds, "proxy", func() {
		settingRow(c, ds, "proxyMode", "Proxy Mode", "How requests leave this Mac", func() {
			glassSegmented(c, ds, "seg:proxy", &a.proxyIdx,
				[]string{"System", "Custom", "Direct"}, false, a.proxyModeChanged)
		})
		settingsDivider(c, ds, "proxy1")
		mui.Row(c.Key("proxyStatus")).Padding(9, 14).Gap(10).AlignItems(mui.Center).Children(func() {
			mui.Text(c, a.proxyActiveLabel()).Font(FontMono).FontSize(10.5).
				TextColor(ds.TextSecondary).SingleLine().Ellipsis("…").Grow(1)
			iconActionButton(c, ds, "proxyTest", IconBolt, "Test", "Test connection",
				"Probe Yahoo Finance and Binance", a.runNetworkProbe)
		})
		settingsDivider(c, ds, "proxy2")
		settingRow(c, ds, "proxyURL", "Custom Proxy URL", "Press Enter to apply", func() {
			in := mui.TextInput(c.Key("proxyURL"), &a.proxyURLText).
				Placeholder("http://127.0.0.1:7890").Label("Custom proxy URL").
				Width(188).Height(28).Padding(0, 10).Radius(ds.RadiusRow).
				Background(ds.BgWell).Border(0, mui.Transparent).
				TextColor(ds.TextPrimary).FontSize(11).
				Disabled(!custom).
				OnSubmit(a.commitProxyURL)
			// Blur commits too: remember focus and queue the commit for the
			// next frame, where drainSettings applies it before any read.
			focused := in.Focused()
			if a.sw.proxyFocused && !focused {
				a.sw.pendingProxyCommit = true
				c.Invalidate()
			}
			a.sw.proxyFocused = focused && custom
		})
		if a.sw.proxyErr != "" {
			mui.Row(c.Key("proxyErr")).Padding(0, 14).Children(func() {
				mui.Text(c, a.sw.proxyErr).FontSize(10.5).TextColor(ds.Negative).SingleLine().Ellipsis("…")
			})
			mui.Box(c.Key("proxyErrPad")).Height(8)
		}
		if a.sw.probeText != "" {
			settingsDivider(c, ds, "proxy3")
			ink := ds.TextSecondary
			if a.sw.probeFailed {
				ink = ds.Negative
			}
			mui.Row(c.Key("probeResult")).Padding(9, 14).Children(func() {
				mui.Text(c, a.sw.probeText).Font(FontMono).FontSize(10.5).TextColor(ink).
					SingleLine().Ellipsis("…")
			})
		}
	})
	settingsCard(c, ds, "feeds", func() {
		settingRow(c, ds, "ws", "Crypto WebSocket Streaming", "Live Binance push; REST polling when off", func() {
			settingsSwitch(c, "sw:ws", "Crypto WebSocket Streaming switch", &a.wsEnabled, a.wsEnabledChanged)
		})
	})
}

// ---- Data ------------------------------------------------------------------

func (a *App) dataSection(c *mui.Context, ds DesignTokens) {
	var alerts []config.Alert
	if a.store != nil {
		alerts = a.store.Config().Alerts
	}
	settingsCard(c, ds, "alerts", func() {
		mui.Row(c.Key("alertsHead")).Padding(11, 14).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Price Alerts").FontSize(12.5).TextColor(ds.TextPrimary).SingleLine()
			mui.Spacer(c)
			mui.Text(c, alertsArmedText(a.armedAlertCount())).Font(FontMono).FontSize(10.5).
				TextColor(ds.TextMuted).SingleLine()
		})
		if len(alerts) == 0 {
			settingsDivider(c, ds, "alerts0")
			mui.Column(c.Key("alertsEmpty")).Padding(16, 14).Gap(3).Children(func() {
				mui.Text(c, "No price alerts yet").FontSize(12).TextColor(ds.TextSecondary).SingleLine()
				mui.Text(c, "Hover a watchlist row and tap the bell to add one.").
					FontSize(10.5).TextColor(ds.TextMuted).SingleLine().Ellipsis("…")
			})
		}
		for _, al := range alerts {
			a.alertRow(c, ds, al)
		}
	})
	settingsCard(c, ds, "cache", func() {
		settingRow(c, ds, "cache", "Disk Cache", a.cacheSummary(), func() {
			iconActionButton(c, ds, "clearCache", IconTrash, "Clear Cache", "Clear cache",
				"Delete the saved quote cache", func() {
					a.clearCache()
					a.settingsStatus = a.sw.cacheNote
				})
		})
		settingsDivider(c, ds, "cache1")
		settingRow(c, ds, "backup", "Configuration Backup", "Watchlist, alerts & preferences", func() {
			mui.Row(c.Key("backupBtns")).Gap(6).Shrink(0).Children(func() {
				iconActionButton(c, ds, "exportCfg", IconExport, "Export…", "Export config",
					"Save a JSON backup", a.exportConfigAction)
				iconActionButton(c, ds, "importCfg", IconImport, "Import…", "Import config",
					"Restore from a JSON backup", a.importConfigAction)
			})
		})
	})
}

func (a *App) alertRow(c *mui.Context, ds DesignTokens, al config.Alert) {
	sym := al.Symbol
	armed := al.Armed
	settingsDivider(c, ds, "alert:"+sym)
	mui.Row(c.Key("alert:"+sym)).Padding(8, 14).Gap(10).AlignItems(mui.Center).Children(func() {
		mui.Text(c, sym).Font(FontMono).FontSize(12).Bold().TextColor(ds.TextPrimary).
			Width(106).SingleLine().Ellipsis("…")
		cond, ink := "Above", ds.Up
		if al.Direction == config.AlertBelow {
			cond, ink = "Below", ds.Down
		}
		mui.Text(c, cond).FontSize(11).TextColor(ink).Width(46).SingleLine()
		mui.Text(c, formatAmount(al.Target)).Font(FontMono).FontSize(12).
			TextColor(ds.TextSecondary).Grow(1).SingleLine().Ellipsis("…")
		settingsSwitch(c, "alertSw:"+sym, fmt.Sprintf("Alert %s switch", sym), &armed,
			func() { a.setAlertArmed(sym, !al.Armed) })
		del := mui.Row(c.Key("alertDel:"+sym)).Size(22, 22).Radius(11).Shrink(0).
			AlignItems(mui.Center).Justify(mui.Center).
			Label("Delete alert " + sym).Tooltip("Delete this alert").
			OnClick(func() { a.removeAlert(sym) })
		delHover := del.Hovered()
		delInk := ds.TextSecondary
		if delHover {
			del.Background(ds.PillDownFill)
			delInk = ds.Negative
		}
		del.Children(func() {
			RenderIcon(c, IconTrash, 12, delInk)
		})
	})
}
