package ui

import (
	"fmt"
	"strings"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/config"
)

var settingsNavIconIDs = []IconID{
	IconGeneral, IconMenuBar, IconNetwork, IconData,
}

// iconActionButton renders a standardized Obsidian Liquid Glass capsule button
// with a leading SF Symbol / SVG icon.
func iconActionButton(c *mui.Context, ds DesignTokens, key string, icon IconID, label, accessibleLabel, tooltip string, onClick func()) mui.Element {
	rad := ds.HeightSM / 2
	btn := mui.Row(c.Key(key)).
		Height(ds.HeightSM).
		Radius(rad).
		Padding(0, 10).
		Gap(5).
		AlignItems(mui.Center).
		Justify(mui.Center).
		Shrink(0).
		OnClick(onClick)
	if accessibleLabel != "" {
		btn.Label(accessibleLabel)
	}
	if tooltip != "" {
		btn.Tooltip(tooltip)
	}
	hovered := btn.Hovered()
	ink := ds.TextPrimary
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
	}).Children(func() {
		RenderIcon(c, icon, 12, ink)
		mui.Text(c, label).FontSize(ds.FontBody).TextColor(ink).SingleLine().NoWrap()
	})
	return btn
}

// ---- grouped glass cards ----------------------------------------------------

// settingsCard is an inset grouped glass card: BgCard, 14px radius and a
// top specular rim, holding rows separated by hairline dividers.
func settingsCard(c *mui.Context, ds DesignTokens, key string, children func()) {
	col := mui.Column(c.Key("card:" + key)).Gap(0)
	styleGlassCard(col, ds, ds.RadiusCard).Children(children)
}

func settingsDivider(c *mui.Context, ds DesignTokens, key string) {
	mui.Box(c.Key("div:" + key)).Height(1).Background(ds.BorderSubtle)
}

// settingRow lays out a title and optional muted description on the left and
// the control built by control on the right.
func settingRow(c *mui.Context, ds DesignTokens, key, title, desc string, control func()) {
	mui.Row(c.Key("row:"+key)).Padding(11, 14).Gap(10).AlignItems(mui.Center).Children(func() {
		mui.Column(c.Key("rowText:" + key)).Grow(1).Gap(2).Children(func() {
			mui.Text(c, title).FontSize(12.5).TextColor(ds.TextPrimary).SingleLine()
			if desc != "" {
				mui.Text(c, desc).FontSize(10.5).TextColor(ds.TextSecondary).
					SingleLine().Ellipsis("…")
			}
		})
		control()
	})
}

// settingsSwitch is a native toggle bound to *on that reports changes.
func settingsSwitch(c *mui.Context, key, label string, on *bool, changed func()) {
	mui.Switch(c.Key(key), on).Label(label).OnChange(changed)
}

// ---- sidebar ---------------------------------------------------------------

func (a *App) proxyStatusLine() (string, bool) {
	mode := config.ProxySystem
	if a.store != nil {
		mode = a.store.Config().ProxyMode
	}
	label := strings.ToUpper(mode[:1]) + mode[1:]
	return "Proxy: " + label, !a.snap.Offline
}

func alertsArmedText(n int) string {
	if n == 1 {
		return "1 alert armed"
	}
	return fmt.Sprintf("%d alerts armed", n)
}

// settingsSidebar is the floating glass sidebar: traffic-light clearance, a
// header, the settings filter, four capsule tabs and a live status card.
func (a *App) settingsSidebar(c *mui.Context, ds DesignTokens) {
	// Traffic lights sit inside the top-left of the floating sidebar card
	// (TitleBarHiddenInset). Leave exact vertical clearance below them.
	topClearance := c.TitleBar().Bottom - 10
	if topClearance < 26 {
		topClearance = 26
	}

	col := mui.Column(c.Key("settingsSidebar")).Width(sidebarW).Shrink(0).Padding(10).Gap(8)
	styleGlassCard(col, ds, ds.RadiusCard).Children(func() {
		mui.Box(c.Key("sbHead")).Height(topClearance).DragWindow()

		a.sidebarFilter(c, ds)

		matches := a.settingsMatches()
		mui.Column(c.Key("sbNavList")).Gap(8).Children(func() {
			// Dedicated paint-only active highlight capsule sliding via Translate.
			// Row height 34 + Gap 8 = 42px stride.
			navThumb := mui.Box(c.Key("sbNavThumb")).
				Absolute().Left(0).Right(0).Top(0).Height(34).Radius(ds.RadiusRow + 2).
				PassThrough().
				Background(ds.BgControlActive).
				DrawOver(func(p *mui.Painter, r mui.Rect) {
					pt := tokens(p.Theme())
					paintGlassRim(p, r, pt.RadiusRow+2, pt.RimActiveTop, pt.RimBottom)
				})
			navY := navThumb.Spring("y", float32(a.sw.section)*42, MotionSnappy)
			thumbOp := float32(1)
			if a.sw.filter != "" {
				thumbOp = 0
			}
			navThumb.Translate(0, navY).Opacity(navThumb.AnimateTo("op", thumbOp, MotionMicro))

			for i, name := range settingsSectionNames {
				i, name := i, name
				active := a.sw.filter == "" && a.sw.section == i
				count := 0
				for _, m := range matches {
					if m.section == i {
						count++
					}
				}
				row := mui.Row(c.Key("nav:"+name)).Height(34).Padding(0, 10).Gap(9).
					AlignItems(mui.Center).Radius(ds.RadiusRow + 2).
					Label(name + " section").
					OnClick(func() {
						a.sw.filter = ""
						a.selectSection(i)
					})
				hoverBg := mui.Transparent
				if !active && row.Hovered() {
					hoverBg = ds.BgControl.Alpha(0.55)
				}
				row.Background(row.AnimateColor("bg", hoverBg, MotionMicro))
				row.Children(func() {
					inkTarget := ds.TextSecondary
					if active {
						inkTarget = ds.TextPrimary
					}
					ink := row.AnimateColor("ink", inkTarget, MotionMicro)
					mui.Row(c.Key("navIcon:"+name)).Size(18, 18).Shrink(0).
						AlignItems(mui.Center).Justify(mui.Center).Children(func() {
						RenderIcon(c, settingsNavIconIDs[i], 14.5, ink)
					})
					txt := mui.Text(c, name).FontSize(12.5).TextColor(ink).SingleLine().Grow(1)
					if active {
						txt.Bold()
					}
					if count > 0 {
						mui.Textf(c, "%d", count).Font(FontMono).FontSize(ds.FontCaption).
							TextColor(ds.Accent).SingleLine()
					}
				})
			}
		})

		mui.Spacer(c)
		a.sidebarStatusCard(c, ds)
	})
}

func (a *App) sidebarFilter(c *mui.Context, ds DesignTokens) {
	mui.Row(c.Key("sbFilter")).Height(30).Padding(0, 10).Gap(6).AlignItems(mui.Center).
		Radius(ds.RadiusRow).Background(ds.BgWell).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, pt.RadiusRow, pt.RimTop.Alpha(0.5), pt.RimBottom)
		}).Children(func() {
		mui.Row(c.Key("sbSearchIcon")).Size(16, 16).Shrink(0).
			AlignItems(mui.Center).Justify(mui.Center).Children(func() {
			RenderIcon(c, IconSearch, 13, ds.TextMuted)
		})
		in := mui.TextInput(c.Key("sbFilterInput"), &a.sw.filter).
			Bind(&a.sw.filterHandle).
			Placeholder("Filter settings…").Label("Filter settings").
			Grow(1).Height(24).
			Background(mui.Transparent).Border(0, mui.Transparent).
			TextColor(ds.TextPrimary).FontSize(11.5).
			OnChange(func() { a.cancelRecording() })
		if a.sw.focusFilter {
			a.sw.focusFilter = false
			in.Focus()
		}
		if a.sw.filter != "" {
			clr := mui.Row(c.Key("sbFilterClear")).Size(18, 18).Radius(9).Shrink(0).
				AlignItems(mui.Center).Justify(mui.Center).
				Label("Clear filter").OnClick(func() { a.sw.filter = "" })
			clrInk := ds.TextMuted
			if clr.Hovered() {
				clrInk = ds.TextPrimary
			}
			clr.Children(func() {
				RenderIcon(c, IconClearCircle, 13, clrInk)
			})
		}
	})
}

func (a *App) sidebarStatusCard(c *mui.Context, ds DesignTokens) {
	line, healthy := a.proxyStatusLine()
	dot := ds.Positive
	if !healthy {
		dot = ds.Warning
	}
	mui.Column(c.Key("sbStatus")).Padding(10).Gap(6).Radius(ds.RadiusRow).Background(ds.BgWell).
		DrawOver(func(p *mui.Painter, r mui.Rect) {
			pt := tokens(p.Theme())
			paintGlassRim(p, r, pt.RadiusRow, pt.RimTop.Alpha(0.45), pt.RimBottom)
		}).Children(func() {
		mui.Row(c.Key("sbProxy")).Gap(6).AlignItems(mui.Center).Children(func() {
			mui.Box(c.Key("sbProxyDot")).Size(6, 6).Radius(3).Shrink(0).Background(dot)
			mui.Text(c, line).Font(FontMono).FontSize(10.5).TextColor(ds.TextSecondary).SingleLine()
		})
		mui.Text(c, alertsArmedText(a.armedAlertCount())).Font(FontMono).FontSize(10.5).
			TextColor(ds.TextMuted).SingleLine()
	})
}
