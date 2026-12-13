package ui

import (
	"fmt"
	"strings"
	"time"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

// exchangeLabel never presents an offline/demo fixture as a real venue.
// A sample quote is stale data, not a NASDAQ or CBOE feed.
func exchangeLabel(q market.Quote) string {
	exchange := strings.TrimSpace(q.Exchange)
	lower := strings.ToLower(exchange)
	if strings.Contains(lower, "sample") || strings.Contains(lower, "demo") {
		return "Sample data"
	}
	return exchange
}

// actionButton renders a standardized Obsidian Liquid Glass capsule button
// (full capsule Radius = Height/2, zero solid wireframe border, top-lit rim).
func actionButton(c *mui.Context, ds DesignTokens, key, label, accessibleLabel, tooltip string, onClick func()) mui.Element {
	rad := ds.HeightSM / 2
	btn := mui.Button(c.Key(key), label).
		Height(ds.HeightSM).
		Radius(rad).
		Padding(0, 10).
		FontSize(ds.FontBody).
		TextColor(ds.TextPrimary).
		Border(0, mui.Transparent).
		OnClick(onClick)
	if accessibleLabel != "" {
		btn.Label(accessibleLabel)
	}
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	hovered := btn.Hovered()
	if hovered {
		btn.Background(ds.BgControlHover).Shadow(0, 2, 6, 0, ds.ShadowSoft)
	} else {
		btn.Background(ds.BgControl)
	}
	btn.DrawOver(func(p *mui.Painter, r mui.Rect) {
		pt := tokens(p.Theme())
		top, bot := pt.RimTop.Alpha(0.75), pt.RimBottom
		if hovered {
			top = pt.RimTop
		}
		paintGlassRim(p, r, r.H/2, top, bot)
	})
	return btn
}

// glassSegmented renders a Scheme A segmented capsule: a visibly darker
// recessed track (BgWell) with a luminous blue-tinted active capsule thumb
// (BgPillActive + RimActiveTop highlight).
func glassSegmented(c *mui.Context, ds DesignTokens, key string, selected *int, labels []string, grow bool, onChange func()) mui.Element {
	parts := mui.SegmentedBase(c.Key(key), selected, len(labels))
	track := parts.Track.
		Height(ds.HeightSM).
		Radius(ds.HeightSM/2).
		Padding(2).
		Gap(2).
		AlignItems(mui.Stretch).
		Background(ds.BgWell).
		Border(0, mui.Transparent)
	if grow {
		track.Grow(1)
	}
	if onChange != nil {
		track.OnChange(onChange)
	}
	track.Children(func() {
		for i, label := range labels {
			active := i == *selected
			seg := parts.Segment(i).
				Radius((ds.HeightSM-4)/2).
				Padding(0, 7).
				AlignItems(mui.Center).
				Justify(mui.Center).
				Border(0, mui.Transparent)
			if grow {
				seg.Grow(1)
			}
			hovered := seg.Hovered()
			ink := ds.TextSecondary
			bgTarget := mui.Transparent
			switch {
			case active:
				ink = ds.TextPrimary
				bgTarget = ds.BgPillActive
				seg.Shadow(0, 1, 3, 0, ds.ShadowSoft).
					DrawOver(func(p *mui.Painter, r mui.Rect) {
						pt := tokens(p.Theme())
						paintGlassRim(p, r, r.H/2, pt.RimActiveTop, pt.RimBottom)
					})
			case hovered:
				ink = ds.TextPrimary
				bgTarget = ds.BgControl
			}
			seg.Background(seg.AnimateColor("segBg", bgTarget, MotionMicro))
			seg.Children(func() {
				txt := mui.Text(c, label).FontSize(ds.FontCaption).TextColor(ink).SingleLine().NoWrap()
				if active {
					txt.Bold()
				}
			})
		}
	})
	return track
}

// pctPill renders a full, non-truncating percentage change capsule with
// semantic emerald/rose fill and generous horizontal padding so "+4.68%" or
// "-12.34%" never clips into "...".
func pctPill(c *mui.Context, ds DesignTokens, key string, pct float64, ink mui.Color) {
	bg := ds.PillFlatFill
	switch {
	case pct > 0:
		bg = ds.UpFill
	case pct < 0:
		bg = ds.DownFill
	}
	mui.Box(c.Key(key)).
		Radius(ds.RadiusCapsule).
		Padding(1, 6).
		Background(bg).
		Shrink(0).
		AlignItems(mui.Center).
		Justify(mui.Center).
		Children(func() {
			mui.Text(c, formatPct(pct)).
				Font(FontMono).
				FontSize(ds.FontCaption).
				Bold().
				TextColor(ink).
				NoWrap()
		})
}

// view builds one frame of the flyout. It is pure with respect to app
// state: everything it does is read state or declare a widget/action.
// The single exception is drainSearch, which applies an already computed
// headless lookup on this (main) thread before anything reads the results.
func (a *App) view(c *mui.Context) {
	a.drainSearch()
	t := a.applyViewTheme(c)
	ds := tokens(t)
	svc := c.Services()

	// Keyboard-first workflow inside the open flyout.
	c.OnWindowShortcut(mui.Cmd, mui.KeyF, func() { a.symbolHandle.SelectAll(c) })
	c.OnWindowShortcut(0, mui.KeySlash, func() {
		if !a.anyTextInputFocused(c) {
			a.symbolHandle.SelectAll(c)
		}
	})
	c.OnWindowShortcut(mui.Cmd, mui.KeyC, func() { a.copySelectedQuote(svc) })
	c.OnWindowShortcut(mui.Cmd, mui.KeyR, func() { a.refreshNow() })
	c.OnWindowShortcut(mui.Cmd, mui.KeyComma, a.OpenSettings)
	c.OnWindowShortcut(0, mui.KeyDown, func() {
		if !a.anyTextInputFocused(c) {
			a.stepSelection(1)
		}
	})
	c.OnWindowShortcut(0, mui.KeyUp, func() {
		if !a.anyTextInputFocused(c) {
			a.stepSelection(-1)
		}
	})
	c.OnWindowShortcut(0, mui.KeyEscape, func() {
		switch {
		case a.alertSymbol != "":
			a.cancelAlertEditor()
		case a.diagnosticsOpen:
			a.diagnosticsOpen = false
		default:
			a.dismissFlyout()
		}
	})

	c.Root().Background(mui.Transparent)
	box := mui.Column(c).Fill().
		Background(ds.BgCanvas).
		Radius(ds.RadiusFlyout).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, pt.RadiusFlyout, pt.RimTop, pt.RimBottom)
		})
	box.Padding(SpaceMD, SpaceLG).Gap(SpaceSM).Children(func() {
		a.topBar(c, t, ds)
		a.diagnosticsView(c, t)
		a.watchlistView(c, t, ds)
		a.alertEditorView(c, t)
		a.detailView(c, t, ds)
		a.converterView(c, t, ds)
		a.searchDropdown(c, t)
	})
}

// ---- 1. top bar: emerald status capsule, recessed category bar & search well ----

func (a *App) topBar(c *mui.Context, t *mui.Theme, ds DesignTokens) {
	mui.Column(c.Key("topbar")).Gap(SpaceMD).Children(func() {
		mui.Row(c.Key("statusrow")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "stocksF").FontSize(16).Bold().TextColor(ds.TextPrimary).NoWrap()

			// Compact frameless status indicator directly beside the title:
			// glowing emerald/amber/muted dot + bare monospace timestamp ("22:19").
			statusLabel, statusKind := statusPillState(a.snap, time.Now())
			dotColor := ds.Positive
			statusInk := ds.TextSecondary
			switch statusKind {
			case "warning":
				dotColor = ds.Warning
				statusInk = ds.Warning
			case "muted":
				dotColor = ds.TextMuted
				statusInk = ds.TextMuted
			}
			pill := mui.Row(c.Key("statusPill")).
				Height(24).Radius(12).Padding(0, 6).Gap(4).
				AlignItems(mui.Center).
				Label("Status").Tooltip("Show provider diagnostics").
				OnClick(a.toggleDiagnostics)
			if pill.Hovered() {
				pill.Background(ds.BgControl.Alpha(0.55))
			} else {
				pill.Background(mui.Transparent)
			}
			pill.Children(func() {
				mui.Box(c.Key("statusDot")).Size(14, 14).Shrink(0).Draw(func(p *mui.Painter, r mui.Rect) {
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					fillDot := func(rad float32, col mui.Color) {
						p.Fill(mui.Rect{X: cx - rad, Y: cy - rad, W: 2 * rad, H: 2 * rad}, col, rad)
					}
					if statusKind != "muted" {
						fillDot(6.4, dotColor.Alpha(0.08))
						fillDot(5.0, dotColor.Alpha(0.16))
					}
					fillDot(3.2, dotColor)
				})
				mui.Text(c, statusLabel).Font(FontMono).FontSize(11).
					TextColor(statusInk).SingleLine().NoWrap()
			})

			mui.Spacer(c)

			// Red clickable diagnostics pill appears only when errors > 0.
			if a.snap.Errors > 0 {
				mui.Row(c.Key("errors")).
					Height(28).Radius(14).Padding(0, 9).Gap(4).
					AlignItems(mui.Center).Shrink(0).
					Background(ds.PillDownFill).
					Label(a.errorsText()).Tooltip("Show provider diagnostics").
					OnClick(a.toggleDiagnostics).
					Children(func() {
						RenderIcon(c, IconWarning, 11.5, ds.Negative)
						mui.Text(c, a.errorsText()).Font(FontMono).FontSize(ds.FontCaption).
							TextColor(ds.Negative).SingleLine().NoWrap()
					})
			}

			// Scheme 2: Mini Sliding Capsule theme switcher (Auto | Light | Dark).
			a.themeCapsuleView(c, ds)

			// Circular 28x28 Refresh icon button with smooth rotation while polling.
			refBtn := mui.Row(c.Key("refresh")).
				Size(28, 28).Radius(14).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).
				Label("Refresh").Tooltip("Refresh quotes (⌘R)").
				Focusable().OnClick(a.refreshNow)
			refHover := refBtn.Hovered()
			refInk := ds.TextSecondary
			if refHover {
				refBtn.Background(ds.BgControlHover).Shadow(0, 2, 6, 0, ds.ShadowSoft)
				refInk = ds.TextPrimary
			} else {
				refBtn.Background(ds.BgControl)
			}
			refBtn.DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, r.H/2, pt.RimTop, pt.RimBottom)
			}).Children(func() {
				icon := RenderIcon(c, IconRefresh, 13.5, refInk)
				if a.refreshing.Load() {
					icon.Rotate(icon.Loop("refreshSpin", 850*time.Millisecond, mui.Linear) * 360)
				}
			})
		})

		mui.Row(c.Key("tabsRow")).AlignItems(mui.Center).Children(func() {
			seg := glassSegmented(c, ds, "tabs", &a.filterIdx,
				[]string{"All", "Stocks", "Indices", "Commodities", "Forex", "Crypto"},
				true, a.filterChanged)
			seg.Height(30).Radius(15).DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, r.H/2, pt.RimTop.Alpha(0.6), pt.RimBottom)
			})
		})

		// Recessed search well with crisp magnifying glass icon on the left.
		mui.Row(c.Key("symbolrow")).Height(ds.HeightMD).Radius(ds.RadiusRow).
			Padding(0, 10).Gap(6).AlignItems(mui.Center).
			Background(ds.BgWell).
			DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, pt.RadiusRow, pt.RimTop.Alpha(0.55), pt.RimBottom)
			}).Children(func() {
			mui.Row(c.Key("searchIcon")).Size(16, 16).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).Children(func() {
				RenderIcon(c, IconSearch, 13, ds.TextMuted)
			})
			input := mui.TextInput(c.Key("symbol"), &a.symbolInput).
				Bind(&a.symbolHandle).
				Placeholder("Search symbol or alias (BTC, GOLD, USD/CNY)…").Label("Symbol").
				Grow(1).Height(26).
				Background(mui.Transparent).Border(0, mui.Transparent).
				TextColor(ds.TextPrimary).FontSize(ds.FontBody).
				OnChange(a.searchChanged).
				OnSubmit(a.submitSymbol)
			input.OnShortcut(0, mui.KeyDown, func() { a.moveSearchSel(1) })
			input.OnShortcut(0, mui.KeyUp, func() { a.moveSearchSel(-1) })
			if !a.searchDismissed && a.searchQuery != "" && len(a.searchResults) > 0 {
				input.OnShortcut(0, mui.KeyEscape, a.dismissSearch)
			}
			if a.symbolInput != "" {
				clrBtn := mui.Row(c.Key("clearSearch")).
					Size(20, 20).Radius(10).Shrink(0).
					AlignItems(mui.Center).Justify(mui.Center).
					Label("Clear search").Tooltip("Clear search").
					OnClick(func() {
						a.symbolInput = ""
						a.clearSearch()
						a.invalidatePanel()
					})
				clrInk := ds.TextMuted
				if clrBtn.Hovered() {
					clrInk = ds.TextPrimary
				}
				clrBtn.Children(func() {
					RenderIcon(c, IconClearCircle, 13.5, clrInk)
				})
			}
		})
		if hint := a.symbolHintText(); hint != "" {
			mui.Text(c, hint).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).
				SingleLine().Ellipsis("…")
		}
	})
}

// themeCapsuleView renders the Scheme 2 Mini Sliding Capsule (Auto | Light | Dark)
// in the main flyout header, 28px tall with a floating glass thumb behind the
// active vector icon.
func (a *App) themeCapsuleView(c *mui.Context, ds DesignTokens) {
	trackBg := mui.RGBA(15, 23, 42, 0.08)
	if ds.Dark {
		trackBg = mui.RGBA(10, 13, 20, 0.58)
	}
	track := mui.Row(c.Key("themeCapsule")).
		Height(28).Width(82).Radius(14).Padding(3).Gap(2).
		AlignItems(mui.Center).Shrink(0).
		Background(trackBg).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, r.H/2, pt.RimTop.Alpha(0.55), pt.RimBottom)
		})

	slots := []struct {
		mode    string
		label   string
		tooltip string
		icon    IconID
	}{
		{config.ThemeAuto, "Theme Auto", "Theme: Auto (follow system)", IconThemeAuto},
		{config.ThemeLight, "Theme Light", "Theme: Light", IconThemeLight},
		{config.ThemeDark, "Theme Dark", "Theme: Dark", IconThemeDark},
	}

	track.Children(func() {
		activeMode := config.NormalizeThemeMode(a.themeMode)
		activeIdx := 0
		for i, s := range slots {
			if s.mode == activeMode {
				activeIdx = i
				break
			}
		}

		// Dedicated paint-only sliding glass thumb driven by MotionSnappy spring.
		// Slot step = 24px slot width + 2px gap = 26px; zero layout thrashing.
		thumb := mui.Box(c.Key("themeThumb")).
			Absolute().Left(3).Top(3).Size(24, 22).Radius(11).PassThrough()
		thumbX := thumb.Spring("x", float32(activeIdx)*26, MotionSnappy)
		thumb.Translate(thumbX, 0)
		if ds.Dark {
			thumb.Background(mui.RGBA(56, 139, 253, 0.24)).
				DrawOver(func(p *mui.Painter, r mui.Rect) {
					paintGlassRim(p, r, r.H/2, mui.RGBA(147, 197, 253, 0.34), mui.RGBA(147, 197, 253, 0.06))
				})
		} else {
			thumb.Background(mui.RGBA(255, 255, 255, 0.88)).
				Shadow(0, 1, 3, 0, ds.ShadowSoft).
				DrawOver(func(p *mui.Painter, r mui.Rect) {
					pt := tokens(p.Theme())
					paintGlassRim(p, r, r.H/2, pt.RimTop, pt.RimBottom)
				})
		}

		for _, s := range slots {
			s := s
			active := activeMode == s.mode
			slot := mui.Row(c.Key("theme:"+s.mode)).
				Size(24, 22).Radius(11).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).
				Label(s.label).Tooltip(s.tooltip).
				OnClick(func() { a.setThemeMode(s.mode) })
			hovered := slot.Hovered()
			inkTarget := mui.RGB(100, 116, 139) // #64748B inactive
			if active {
				inkTarget = ds.TextPrimary
			} else if hovered {
				inkTarget = ds.TextPrimary.Alpha(0.82)
			}
			ink := slot.AnimateColor("ink", inkTarget, MotionMicro)
			slot.Children(func() {
				RenderIcon(c, s.icon, 12.5, ink)
			})
		}
	})
}

// ---- 2. watchlist: 3-column layout (symbol/name | widened sparkline | stacked price+pct) ----

func (a *App) watchlistView(c *mui.Context, t *mui.Theme, ds DesignTokens) {
	rows := a.visibleQuotes()
	pinned := a.pinned()
	styleGlassCard(
		mui.Column(c.Key("watchlistSection")).Gap(SpaceXS).Padding(SpaceSM, SpaceMD),
		ds, ds.RadiusCard,
	).Children(func() {
		mui.Row(c.Key("watchlistHeader")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Watchlist").FontSize(ds.FontSection).Bold().TextColor(ds.TextPrimary)
			mui.Spacer(c)
			mui.Textf(c, "%d shown", len(rows)).Font(FontMono).
				FontSize(ds.FontCaption).TextColor(ds.TextSecondary)
		})
		if len(a.snap.Quotes) == 0 {
			mui.Column(c.Key("watchlistEmpty")).Gap(2).Padding(SpaceXS, 0).Children(func() {
				mui.Text(c, "No quotes yet — check Proxy in tray menu").
					FontSize(ds.FontBody).TextColor(ds.TextSecondary).SingleLine()
			})
			return
		}
		if len(rows) == 0 {
			mui.Column(c.Key("watchlistEmpty")).Padding(SpaceXS, 0).Children(func() {
				mui.Text(c, "Nothing in this category — add a symbol above.").
					FontSize(ds.FontBody).TextColor(ds.TextSecondary)
			})
			return
		}

		viewH := watchlistViewportHeight(len(rows))
		scroll := mui.Scroll(c.Key("watchlist")).
			Height(viewH).MaxHeight(watchlistHeight).Gap(watchRowGap).
			ScrollbarAxes(false, true).
			ScrollbarStyle(mui.ScrollbarStyle{
				ThumbWidth: 5,
				Track:      mui.Transparent,
				Thumb:      ds.TextSecondary.Alpha(0.38),
				Hover:      ds.TextPrimary.Alpha(0.58),
			})
		if len(rows) > watchVisibleRows {
			scroll.DrawOver(func(p *mui.Painter, r mui.Rect) {
				surface := fadeSurface(p.Theme())
				from, to := surface.Alpha(0), surface.Alpha(0.78)
				fade := mui.LinearGradient{
					Angle: 180,
					From:  from,
					To:    to,
					Stops: []mui.GradientStop{{Color: from, At: 0}, {Color: to, At: 1}},
				}
				bottom := mui.Rect{X: r.X, Y: r.Y + r.H - 12, W: r.W, H: 12}
				p.FillGradient(bottom, fade, 0)
			})
		}
		scroll.Children(func() {
			svc := c.Services()
			for _, q := range rows {
				q := q
				sym := q.Symbol
				col := trendColor(t, q.ChangePct)
				selected := sym == a.selected
				al, hasAlert := a.alertRule(sym)
				wlIdx, wlLen := a.watchlistPosition(sym)

				// Native macOS right-click context menu on the row.
				rowMenu := func(m *mui.Menu) {
					if m.Item("Pin to Menu Bar").Checked(sym == pinned).Chosen() {
						a.pin(sym)
					}
					alertLabel := "Set Price Alert…"
					if hasAlert {
						alertLabel = "Edit Price Alert…"
					}
					if m.Item(alertLabel).Chosen() {
						a.openAlertEditor(sym)
					}
					if hasAlert {
						if m.Item("Remove Price Alert").Chosen() {
							a.removeAlert(sym)
						}
					}
					m.Separator()
					if m.Item("Move Up").Disabled(wlIdx <= 0).Chosen() {
						a.moveSymbol(sym, -1)
					}
					if m.Item("Move Down").Disabled(wlIdx < 0 || wlIdx >= wlLen-1).Chosen() {
						a.moveSymbol(sym, 1)
					}
					m.Separator()
					if m.Item("Copy Quote").Chosen() {
						text := formatCopyQuote(q)
						svc.WriteClipboard(text)
						a.symbolHint = "Copied " + text
					}
					if m.Item("Open Quote Page").Chosen() {
						a.openAssetPage(svc, sym)
					}
					m.Separator()
					if m.Item("Remove from Watchlist").Chosen() {
						a.removeSymbol(sym)
					}
				}

				row := mui.Row(c.Key(sym)).Height(watchRowHeight).Gap(SpaceSM).Padding(0, SpaceMD).
					AlignItems(mui.Center).Radius(ds.RadiusRow).
					Focusable().FocusBind(&a.focusedRow, sym).FocusRingOffset(-1).
					ContextMenu(rowMenu).
					OnClick(func() {
						a.selectSymbol(sym)
						a.focusedRow = sym
					}).
					OnShortcut(0, mui.KeyEnter, func() { a.openAssetPage(svc, sym) })
				hovered := row.Hovered()
				switch {
				case selected:
					row.Background(ds.RowSelectedTint).DrawOver(func(p *mui.Painter, r mui.Rect) {
						pt := tokens(p.Theme())
						paintGlassRim(p, r, pt.RadiusRow, pt.RimActiveTop, pt.RimBottom)
					})
				case hovered:
					row.Background(ds.BgControl.Alpha(0.35))
				default:
					row.Background(mui.Transparent)
				}
				row.Children(func() {
					// Zone 1 (~34% width): Symbol + #3B82F6 pin dot + alert bell / muted Name.
					sub := symbolSubtitle(sym, q.Name)
					mui.Column(c.Key("id:" + sym)).Gap(1).Width(122).Justify(mui.Center).Children(func() {
						mui.Row(c.Key("symRow:" + sym)).Gap(5).AlignItems(mui.Center).Children(func() {
							mui.Text(c, sym).Font(FontMono).FontSize(ds.FontBody).Bold().
								TextColor(ds.TextPrimary).SingleLine()
							if sym == pinned {
								mui.Box(c.Key("pinned:"+sym)).Size(6, 6).Radius(ds.RadiusPill).
									Background(ds.PinDot).Label("Pinned " + sym).
									Tooltip("Pinned to the menu bar")
							}
							if hasAlert && al.Armed {
								alertBellBadge(c, t, sym, al)
							}
						})
						if sub != "" {
							mui.Text(c, sub).FontSize(ds.FontCaption).
								TextColor(ds.TextSecondary).SingleLine().Ellipsis("…")
						}
					})

					// Zone 2 (~38% width): Widened inline sparkline centered cleanly.
					mui.Row(c.Key("sparkWrap:" + sym)).Grow(1).Justify(mui.Center).AlignItems(mui.Center).Children(func() {
						a.sparkline(c, "spark:"+sym, q.Sparkline, q.ChangePct)
					})

					// Zone 3 (~28% width): Right-aligned stacked bold Price + full Pct capsule.
					mui.Column(c.Key("priceCol:" + sym)).Gap(2).Width(98).
						AlignItems(mui.End).Justify(mui.Center).Children(func() {
						mui.Text(c, formatPrice(q.Price)).
							Font(FontMono).FontSize(12.5).Bold().
							TextColor(ds.TextPrimary).NoWrap()
						pctPill(c, ds, "pct:"+sym, q.ChangePct, col)
					})

					// Frosted obsidian overlay pill bar on hover (Pin, ↑, ↓, Alert, ×)
					// floating cleanly over the right zone so columns never shift.
					if hovered {
						mui.Row(c.Key("actions:"+sym)).Absolute().Right(4).Top(5).Bottom(5).
							Gap(2).Padding(0, 4).AlignItems(mui.Center).
							Background(ds.BgOverlay).Radius(ds.RadiusCapsule).
							Shadow(0, 4, 12, 0, ds.ShadowSoft).
							DrawOver(func(p *mui.Painter, r mui.Rect) {
								pt := tokens(p.Theme())
								paintGlassRim(p, r, r.H/2, pt.RimTop, pt.RimBottom)
							}).
							Children(func() {
								isPinned := sym == pinned
								pinBtn := mui.Row(c.Key("pin:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Pin " + sym).Tooltip("Pin to menu bar").
									OnClick(func() { a.pin(sym) })
								pinHover := pinBtn.Hovered()
								pinInk := ds.TextSecondary
								pinIcon := IconPin
								if isPinned {
									pinInk = ds.PinDot
									pinIcon = IconPinFill
								} else if pinHover {
									pinInk = ds.TextPrimary
								}
								if pinHover {
									pinBtn.Background(ds.BgControlHover)
								}
								pinBtn.Children(func() {
									RenderIcon(c, pinIcon, 12, pinInk)
								})

								upBtn := mui.Row(c.Key("up:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Move " + sym + " up").Tooltip("Move up").
									OnClick(func() { a.moveSymbol(sym, -1) })
								upHover := upBtn.Hovered()
								upInk := ds.TextSecondary
								if wlIdx <= 0 {
									upInk = ds.TextMuted.Alpha(0.45)
								} else if upHover {
									upBtn.Background(ds.BgControlHover)
									upInk = ds.TextPrimary
								}
								upBtn.Children(func() {
									RenderIcon(c, IconChevronUp, 12, upInk)
								})

								downBtn := mui.Row(c.Key("down:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Move " + sym + " down").Tooltip("Move down").
									OnClick(func() { a.moveSymbol(sym, 1) })
								downHover := downBtn.Hovered()
								downInk := ds.TextSecondary
								if wlIdx < 0 || wlIdx >= wlLen-1 {
									downInk = ds.TextMuted.Alpha(0.45)
								} else if downHover {
									downBtn.Background(ds.BgControlHover)
									downInk = ds.TextPrimary
								}
								downBtn.Children(func() {
									RenderIcon(c, IconChevronDown, 12, downInk)
								})

								alertBtn := mui.Row(c.Key("setalert:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Alert " + sym).Tooltip("Set price alert").
									OnClick(func() { a.openAlertEditor(sym) })
								alertHover := alertBtn.Hovered()
								alertInk := ds.TextSecondary
								alertIcon := IconBell
								if hasAlert && al.Armed {
									alertIcon = IconBellFill
									alertInk = ds.Up
									if al.Direction == config.AlertBelow {
										alertInk = ds.Down
									}
								} else if alertHover {
									alertInk = ds.TextPrimary
								}
								if alertHover {
									alertBtn.Background(ds.BgControlHover)
								}
								alertBtn.Children(func() {
									RenderIcon(c, alertIcon, 12, alertInk)
								})

								remBtn := mui.Row(c.Key("remove:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Remove " + sym).Tooltip("Remove from watchlist").
									OnClick(func() { a.removeSymbol(sym) })
								remHover := remBtn.Hovered()
								remInk := ds.TextSecondary
								if remHover {
									remBtn.Background(ds.PillDownFill)
									remInk = ds.Negative
								}
								remBtn.Children(func() {
									RenderIcon(c, IconClose, 12, remInk)
								})
							})
					}
				})
			}
			if len(rows) > watchVisibleRows {
				mui.Box(c.Key("watchlistTail")).Height(10)
			}
		})
	})
}

// ---- 3. selected asset: deduplicated Detail hero + quiet emerald/rose chart ----

func (a *App) sessionBadgeView(c *mui.Context, t *mui.Theme, s market.Session) {
	ds := tokens(t)
	fg := ds.TextSecondary
	if s.SessionColorKind() == "positive" {
		fg = ds.Positive
	} else if s.SessionColorKind() == "warning" {
		fg = ds.Warning
	}
	mui.Box(c.Key("sessionBadge")).Label("Session " + sessionLabel(s)).Children(func() {
		mui.Text(c, sessionLabel(s)).FontSize(10).TextColor(fg).NoWrap()
	})
}

func (a *App) detailView(c *mui.Context, t *mui.Theme, ds DesignTokens) {
	q, ok := a.snap.Quote(a.selected)
	if !ok && len(a.snap.Quotes) > 0 {
		q, ok = a.snap.Quotes[0], true
	}
	kind := rangeKey(a.rangeIdx)
	styleGlassCard(
		mui.Column(c.Key("detailSection")).Gap(SpaceSM).Padding(SpaceMD, SpaceLG),
		ds, ds.RadiusCard,
	).Children(func() {
		headerRow := mui.Row(c.Key("detailHeader")).Gap(SpaceSM).AlignItems(mui.Center)
		if ok {
			headerRow.Label("Detail: " + q.Symbol)
		}
		headerRow.Children(func() {
			heading := "Chart — select a watchlist row"
			if ok {
				heading = q.Symbol
			}
			mui.Text(c, heading).FontSize(13).Bold().TextColor(ds.TextPrimary).NoWrap()
			if ok {
				a.sessionBadgeView(c, t, q.Session)
			}
			mui.Spacer(c)
			glassSegmented(c, ds, "range", &a.rangeIdx,
				[]string{"1D", "1W", "1M", "3M", "1Y", "YTD"},
				false, a.rangeChanged)
		})
		if !ok {
			if len(a.snap.Quotes) == 0 {
				mui.Text(c, "No quotes yet — check Proxy in tray menu").
					FontSize(ds.FontBody).TextColor(ds.TextSecondary).SingleLine()
			} else {
				mui.Text(c, "Waiting for quotes…").FontSize(ds.FontBody).TextColor(ds.TextSecondary)
			}
			return
		}
		series, has := q.History[kind]
		if !has || !chartableHistory(series) {
			note := "No history for this range."
			if len(series.Points) > 0 && !series.Points[len(series.Points)-1].Time.IsZero() {
				note = "No history for this range · " +
					historyTime(series.Points[len(series.Points)-1].Time, 0)
			}
			mui.Text(c, note).FontSize(ds.FontBody).TextColor(ds.TextSecondary).SingleLine()
			return
		}

		// Single-line hero price bar matching mockup:
		// USD  121.64  +5.440 (+4.68%)   H 121.72 · L 117.74
		deltaCol := trendColor(t, q.ChangePct)
		mui.Column(c.Key("detailMetaBlock")).Gap(2).Children(func() {
			mui.Row(c.Key("detailPriceRow")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
				mui.Text(c, q.Currency).FontSize(10).TextColor(ds.TextSecondary).NoWrap()
				mui.Text(c, formatPrice(q.Price)).
					Font(FontMono).FontSize(19).Bold().TextColor(ds.TextPrimary).NoWrap()
				mui.Text(c, fmt.Sprintf("%s (%s)", formatChange(q.Change), formatPct(q.ChangePct))).
					Font(FontMono).FontSize(10.5).Bold().TextColor(deltaCol).NoWrap()
				mui.Spacer(c)
				mui.Text(c, fmt.Sprintf("H %s · L %s", formatPrice(series.Max), formatPrice(series.Min))).
					Font(FontMono).FontSize(ds.FontCaption).TextColor(ds.TextSecondary).NoWrap()
			})
			if note := flatContext(q, series); note != "" {
				mui.Text(c, note).FontSize(ds.FontCaption).TextColor(ds.TextMuted).SingleLine()
			}
		})
		a.detailChart(c, "chart:"+kind, t, q, series)
	})
}

// ---- 4. compact single-row converter card ----

// currencySelect builds a compact, borderless Liquid Glass currency dropdown
// backed by mui.SelectBase so we reclaim the default Select widget's 28px
// horizontal button padding and guarantee 4-letter codes (USDT, USDC) plus the
// chevron render cleanly with zero ellipsis.
func currencySelect(c *mui.Context, ds DesignTokens, key, label string, selected *string, codes []string, onChange func()) mui.Element {
	sel := mui.SelectBase(c.Key(key), selected)
	trig := sel.Trigger.
		Label(label).Tooltip("Choose currency").
		Width(64).Height(34).Shrink(0).
		Radius(10).Padding(0, 7).Gap(4).
		AlignItems(mui.Center).Justify(mui.SpaceBetween).
		OnChange(onChange)
	hovered := trig.Hovered()
	focused := trig.Focused()
	if hovered || focused {
		trig.Background(ds.BgControl)
	} else {
		trig.Background(mui.Transparent)
	}
	trig.Children(func() {
		mui.Text(c, *selected).
			FontSize(11.5).Bold().
			TextColor(ds.TextPrimary).
			SingleLine().NoWrap()
		mui.Box(c.Key(key+":chev")).Size(8, 8).Shrink(0).Draw(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			ink := pt.TextMuted
			if hovered || focused {
				ink = pt.TextSecondary
			}
			chev := (&mui.Path{}).
				MoveTo(r.X+1.0, r.Y+2.4).
				LineTo(r.X+r.W/2, r.Y+5.8).
				LineTo(r.X+r.W-1.0, r.Y+2.4)
			p.StrokePath(chev.Cap(mui.RoundCap).Join(mui.RoundJoin), 1.35, ink)
		})
	})
	sel.Popup(func(panel mui.Element) {
		panel.
			Padding(4).Radius(10).
			Background(ds.BgOverlay).
			Shadow(0, 8, 22, 0, ds.ShadowSoft).
			DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				paintGlassRim(p, r, 10, pt.RimTop, pt.RimBottom)
			})
		mui.Scroll(c.Key(key + ":scroll")).MaxHeight(200).Children(func() {
			for _, code := range codes {
				item := sel.Item(code).
					Padding(4, 10).Radius(6).
					AlignItems(mui.Center)
				active := code == *selected
				switch {
				case item.Highlighted():
					item.Background(ds.BgPillActive)
				case active:
					item.Background(ds.BgControl)
				}
				item.Children(func() {
					txt := mui.Text(c, code).
						FontSize(ds.FontBody).
						TextColor(ds.TextPrimary).
						SingleLine().NoWrap()
					if active {
						txt.Bold()
					}
				})
			}
		})
	})
	return trig
}

func (a *App) converterView(c *mui.Context, t *mui.Theme, ds DesignTokens) {
	codes := market.ConvertibleCurrencies()
	rate, rateErr := market.Rate(a.snap, a.fromCurrency, a.toCurrency)
	pair := a.fromCurrency + "/" + a.toCurrency
	rateLine := "rate unavailable"
	if rateErr == nil && rate > 0 {
		rateLine = fmt.Sprintf("1 %s = %s %s",
			a.fromCurrency, formatUnitRate(rate, pair), a.toCurrency)
	}
	styleGlassCard(
		mui.Column(c.Key("converterSection")).Gap(SpaceMD).Padding(SpaceMD, SpaceLG),
		ds, ds.RadiusCard,
	).Children(func() {
		mui.Row(c.Key("converterHeader")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
			mui.Text(c, "Converter").FontSize(ds.FontSection).Bold().TextColor(ds.TextPrimary)
			mui.Spacer(c)
			mui.Text(c, rateLine).Font(FontMono).FontSize(ds.FontCaption).
				TextColor(ds.TextSecondary).SingleLine().Ellipsis("…")
		})
		// Rebalanced single-row Obsidian recessed wells:
		// [USD ∨ |     100]  ( ⇄ )  [CNY ∨ |  668.06]
		mui.Row(c.Key("converterBar")).Gap(6).AlignItems(mui.Center).Children(func() {
			fromWell := mui.Row(c.Key("fromModule")).Grow(1).MinWidth(0).Height(34).Radius(10).
				Padding(0, 0).Gap(0).AlignItems(mui.Center).
				Background(ds.BgWell)
			var fromInputFocused bool
			fromWell.Children(func() {
				currencySelect(c, ds, "from", "From currency", &a.fromCurrency, codes, a.currencyChanged)
				mui.Box(c.Key("fromSep")).Size(1, 20).Shrink(0).Background(ds.WellDivider)
				inp := mui.TextInput(c.Key("amount"), &a.fromText).
					Bind(&a.fromAmountHandle).
					Placeholder("0.00").Label("From amount").
					Grow(1).MinWidth(0).Height(32).Padding(0, 8).
					Background(mui.Transparent).Border(0, mui.Transparent).
					TextColor(ds.TextPrimary).Font(FontMono).FontSize(11.5).
					TextAlign(mui.End).OnChange(a.amountEdited)
				fromInputFocused = inp.Focused()
			})
			fromWell.DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				top := pt.RimTop.Alpha(0.5)
				if fromInputFocused {
					top = pt.RimActiveTop
				}
				paintGlassRim(p, r, 10, top, pt.RimBottom)
			})

			swapBtn := mui.Row(c.Key("swap")).
				Size(30, 30).Radius(15).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).
				Label("Swap").Tooltip("Swap currencies").
				Focusable().OnClick(a.swapCurrencies)
			swapHovered := swapBtn.Hovered()
			swapInk := ds.TextSecondary
			if swapHovered {
				swapBtn.Background(ds.BgControlHover).Shadow(0, 2, 6, 0, ds.ShadowSoft)
				swapInk = ds.TextPrimary
			} else {
				swapBtn.Background(ds.BgControl)
			}
			swapBtn.DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				top := pt.RimTop.Alpha(0.75)
				if swapHovered {
					top = pt.RimTop
				}
				paintGlassRim(p, r, r.H/2, top, pt.RimBottom)
			}).Children(func() {
				RenderIcon(c, IconSwap, 13.5, swapInk)
			})

			toWell := mui.Row(c.Key("toModule")).Grow(1).MinWidth(0).Height(34).Radius(10).
				Padding(0, 0).Gap(0).AlignItems(mui.Center).
				Background(ds.BgWell)
			var toInputFocused bool
			toWell.Children(func() {
				currencySelect(c, ds, "to", "To currency", &a.toCurrency, codes, a.currencyChanged)
				mui.Box(c.Key("toSep")).Size(1, 20).Shrink(0).Background(ds.WellDivider)
				result := mui.TextInput(c.Key("result"), &a.toText).
					Bind(&a.toAmountHandle).
					Placeholder("0.00").Label("To amount").
					Grow(1).MinWidth(0).Height(32).Padding(0, 8).
					Background(mui.Transparent).Border(0, mui.Transparent).
					TextColor(ds.TextPrimary).Font(FontMono).FontSize(11.5).
					TextAlign(mui.End).OnChange(a.resultEdited)
				if rateErr != nil {
					result.Placeholder("—")
				}
				toInputFocused = result.Focused()
			})
			toWell.DrawOver(func(p *mui.Painter, r mui.Rect) {
				pt := tokens(p.Theme())
				top := pt.RimTop.Alpha(0.5)
				if toInputFocused {
					top = pt.RimActiveTop
				}
				paintGlassRim(p, r, 10, top, pt.RimBottom)
			})
		})
	})
}
