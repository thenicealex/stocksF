package ui

import (
	"fmt"

	mui "github.com/egoist/mygo/ui"

	"stocksf/internal/market"
)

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
