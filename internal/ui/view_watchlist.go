package ui

import (
	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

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
			if a.snap.Errors > 0 {
				mui.Column(c.Key("proxyOnboarding")).Gap(SpaceXS).Padding(SpaceXS, 0).Children(func() {
					mui.Text(c, "Unable to reach market feeds").
						FontSize(ds.FontBody).Bold().TextColor(ds.TextPrimary).SingleLine()
					mui.Text(c, "Proxy: "+proxyStateLabel(a.snap.ProxyState)+" · Configure a proxy in Network Settings or retry.").
						FontSize(ds.FontCaption).TextColor(ds.TextSecondary)
					mui.Row(c.Key("proxyOnboardingActions")).Gap(SpaceSM).AlignItems(mui.Center).Children(func() {
						actionButton(c, ds, "onboardingNetwork", "Network Settings",
							"", "Configure proxy in Network Settings",
							func() { a.OpenSettingsTab(secNetwork) })
						actionButton(c, ds, "onboardingRetry", "Retry Now",
							"", "Retry fetching market quotes now",
							a.refreshNow)
					})
				})
				return
			}
			mui.Column(c.Key("watchlistEmpty")).Gap(2).Padding(SpaceXS, 0).Children(func() {
				mui.Text(c, "No quotes yet — check Proxy in Network Settings").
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
					// Zone 1 (~34% width): Symbol + PERP badge + #3B82F6 pin dot + alert bell / muted Name.
					isPerp := market.IsCryptoFutures(sym)
					sub := watchlistSubtitle(sym, q.Name)
					mui.Column(c.Key("id:" + sym)).Gap(1).Width(128).Justify(mui.Center).Children(func() {
						mui.Row(c.Key("symRow:" + sym)).Gap(4).AlignItems(mui.Center).Children(func() {
							mui.Text(c, sym).Font(FontMono).FontSize(ds.FontBody).Bold().
								TextColor(ds.TextPrimary).SingleLine()
							if isPerp {
								perpMicroBadge(c, ds, "perp:"+sym)
							}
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

								upDisabled := wlIdx <= 0
								upBtn := mui.Row(c.Key("up:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Move " + sym + " up").Tooltip("Move up").
									Disabled(upDisabled).DimDisabled(false).
									OnClick(func() { a.moveSymbol(sym, -1) })
								upHover := upBtn.Hovered()
								upInk := ds.TextSecondary
								if upDisabled {
									upInk = ds.TextMuted.Alpha(0.45)
								} else if upHover {
									upBtn.Background(ds.BgControlHover)
									upInk = ds.TextPrimary
								}
								upBtn.Children(func() {
									RenderIcon(c, IconChevronUp, 12, upInk)
								})

								downDisabled := wlIdx < 0 || wlIdx >= wlLen-1
								downBtn := mui.Row(c.Key("down:"+sym)).Size(22, 22).Radius(11).
									AlignItems(mui.Center).Justify(mui.Center).
									Label("Move " + sym + " down").Tooltip("Move down").
									Disabled(downDisabled).DimDisabled(false).
									OnClick(func() { a.moveSymbol(sym, 1) })
								downHover := downBtn.Hovered()
								downInk := ds.TextSecondary
								if downDisabled {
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
