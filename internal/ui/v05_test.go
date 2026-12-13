package ui

import (
	"bytes"
	"fmt"
	"image/png"
	"math"
	"testing"
	"time"

	mui "github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"stocksf/internal/config"
	"stocksf/internal/market"
)

func TestV05DesignTokensDarkAndLight(t *testing.T) {
	light := tokens(mui.LightTheme())
	dark := tokens(mui.DarkTheme())

	// Scheme A: Obsidian Slate (Dark) & Frosted Porcelain (Light) translucency.
	if dark.BgCanvas.A == 0 || dark.BgCanvas.A == 255 {
		t.Fatalf("dark BgCanvas should be translucent Obsidian Slate tint, got alpha=%d", dark.BgCanvas.A)
	}
	if light.BgCanvas.A == 0 || light.BgCanvas.A == 255 {
		t.Fatalf("light BgCanvas should be translucent Porcelain tint, got alpha=%d", light.BgCanvas.A)
	}
	if dark.BgCard.A == 0 || dark.BgCard.A == 255 {
		t.Fatalf("dark BgCard should be translucent glass card, got alpha=%d", dark.BgCard.A)
	}
	if dark.Positive != mui.RGB(52, 211, 153) || dark.Negative != mui.RGB(251, 113, 133) {
		t.Fatalf("unexpected Scheme A emerald/rose colors: up=%+v down=%+v", dark.Positive, dark.Negative)
	}
	if dark.PinDot != mui.RGB(59, 130, 246) {
		t.Fatalf("unexpected PinDot color: %+v", dark.PinDot)
	}
	if dark.BorderSubtle.A > 64 || light.BorderSubtle.A > 64 {
		t.Fatalf("harsh solid border leaked: dark=%d light=%d", dark.BorderSubtle.A, light.BorderSubtle.A)
	}
	if dark.RimTop.A <= dark.RimBottom.A || light.RimTop.A <= light.RimBottom.A {
		t.Fatalf("specular rim must fade top-to-bottom: dark=(%d->%d) light=(%d->%d)",
			dark.RimTop.A, dark.RimBottom.A, light.RimTop.A, light.RimBottom.A)
	}
	if dark.GridLine.A > 25 || light.GridLine.A > 25 {
		t.Fatalf("chart gridlines too bright: dark=%d light=%d", dark.GridLine.A, light.GridLine.A)
	}
	if dark.RefLine.A > 64 || light.RefLine.A > 64 {
		t.Fatalf("chart ref line too bright: dark=%d light=%d", dark.RefLine.A, light.RefLine.A)
	}

	// Strict concentric radii: flyout 22 -> card 14 -> row 10, plus capsule pills.
	if light.RadiusFlyout != 22 || light.RadiusCard != 14 || light.RadiusRow != 10 {
		t.Fatalf("unexpected concentric radii: flyout=%v card=%v row=%v",
			light.RadiusFlyout, light.RadiusCard, light.RadiusRow)
	}
	if light.HeightSM != 26 || light.HeightMD != 32 {
		t.Fatalf("unexpected heights: SM=%v MD=%v", light.HeightSM, light.HeightMD)
	}
	if !(light.FontTitle > light.FontSection && light.FontSection > light.FontBody && light.FontBody > light.FontCaption) {
		t.Fatalf("4-step type scale not strictly monotonic: %v %v %v %v",
			light.FontTitle, light.FontSection, light.FontBody, light.FontCaption)
	}
}

func TestV05AdaptiveWatchlistHeight(t *testing.T) {
	makeSnap := func(n int) market.Snapshot {
		base := testSnapshot()
		quotes := make([]market.Quote, 0, n)
		for i := 0; i < n; i++ {
			q := base.Quotes[i%len(base.Quotes)]
			if i >= len(base.Quotes) {
				q.Symbol = fmt.Sprintf("SYM%d", i)
				q.Name = fmt.Sprintf("Asset %d", i)
			}
			quotes = append(quotes, q)
		}
		base.Quotes = quotes
		return base
	}

	detailYFor := func(n int, dark bool) (float32, float32) {
		a := New(testStore(t), nil)
		a.snap = makeSnap(n)
		a.selected = a.snap.Quotes[0].Symbol
		tt := mui.NewTesterWith(a.view, 420, 720, mui.TesterOptions{Dark: dark})
		settle(tt)
		detail, okD := tt.Find("Price history")
		bottom, okB := tt.Find("To amount")
		if !okD || !okB {
			t.Fatalf("n=%d dark=%v missing layout elements: detail=%v bottom=%v texts=%v", n, dark, okD, okB, tt.Texts())
		}
		return detail.Y, bottom.Y + bottom.H
	}

	for _, dark := range []bool{false, true} {
		y3, q3 := detailYFor(3, dark)
		y5, q5 := detailYFor(5, dark)
		y6, q6 := detailYFor(6, dark)
		y12, q12 := detailYFor(12, dark)

		if !(y3 < y5 && y5 < y6) {
			t.Errorf("dark=%v adaptive watchlist did not hug content: detailY(3)=%v, detailY(5)=%v, detailY(6)=%v",
				dark, y3, y5, y6)
		}
		if math.Abs(float64(y12-y6)) > 1 {
			t.Errorf("dark=%v watchlist exceeded 6-row cap: detailY(6)=%v detailY(12)=%v", dark, y6, y12)
		}
		for _, qy := range []float32{q3, q5, q6, q12} {
			if qy >= 720 {
				t.Errorf("dark=%v Quit pushed off-screen at y=%v", dark, qy)
			}
		}
	}
}

func TestV05SymmetricConverterGridAlignment(t *testing.T) {
	_, _, tt := newHeadless(t)
	settle(tt)

	fromSel, ok1 := tt.Find("From currency")
	swapBtn, ok2 := tt.Find("Swap")
	toSel, ok3 := tt.Find("To currency")
	fromIn, ok4 := tt.Find("From amount")
	toIn, ok5 := tt.Find("To amount")
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		t.Fatalf("converter elements missing: from=%v swap=%v to=%v amount=%v result=%v", ok1, ok2, ok3, ok4, ok5)
	}
	// Compact single-row converter: [From Select + Input] [30x30 Swap] [To Select + Input]
	if math.Abs(float64(fromSel.Y-fromIn.Y)) > 4 || math.Abs(float64(toSel.Y-toIn.Y)) > 4 || math.Abs(float64(fromSel.Y-toSel.Y)) > 4 {
		t.Errorf("single-row converter elements not on one horizontal row: from=%+v amount=%+v to=%+v result=%+v",
			fromSel, fromIn, toSel, toIn)
	}
	if math.Abs(float64(fromSel.W-toSel.W)) > 2 || math.Abs(float64(fromIn.W-toIn.W)) > 2 {
		t.Errorf("converter modules not symmetric: fromW=%v toW=%v amountW=%v resultW=%v",
			fromSel.W, toSel.W, fromIn.W, toIn.W)
	}
	if swapBtn.X <= fromIn.X || swapBtn.X >= toSel.X {
		t.Errorf("swap button not centered between modules: amount=%+v swap=%+v to=%+v", fromIn, swapBtn, toSel)
	}
	if swapBtn.W != 30 || swapBtn.H != 30 {
		t.Errorf("swap button not a 30x30 circle: %+v", swapBtn)
	}

	// Worst-case 4-letter pair + large/high-precision numbers:
	// USDT (100000) <-> BTC (0.002095) must render with zero overlap or clipping.
	a, _, tt2 := newHeadless(t)
	a.fromCurrency = "USDT"
	a.toCurrency = "BTC"
	a.fromText = "100000"
	a.toText = "0.002095"
	settle(tt2)

	uSel, okU := tt2.Find("From currency")
	bSel, okB := tt2.Find("To currency")
	uIn, okUI := tt2.Find("From amount")
	bIn, okBI := tt2.Find("To amount")
	if !okU || !okB || !okUI || !okBI {
		t.Fatalf("worst-case converter elements missing: %v %v %v %v", okU, okB, okUI, okBI)
	}
	if uSel.W < 62 || bSel.W < 62 {
		t.Errorf("currency selector too narrow for 4-letter code + chevron: from=%v to=%v", uSel.W, bSel.W)
	}
	if uIn.W < 90 || bIn.W < 90 {
		t.Errorf("numeric input too narrow for 100000 / 0.002095: from=%v to=%v", uIn.W, bIn.W)
	}
	if uSel.X+uSel.W > uIn.X || bSel.X+bSel.W > bIn.X {
		t.Errorf("currency selector overlaps numeric input: from=(%+v, %+v) to=(%+v, %+v)", uSel, uIn, bSel, bIn)
	}
	// Verify currency selector popup opens and switches currency cleanly.
	if err := tt2.Click("From currency"); err != nil {
		t.Fatalf("click From currency: %v", err)
	}
	settle(tt2)
	if !tt2.HasText("USD") || !tt2.HasText("USDT") {
		t.Fatalf("currency popup options missing: %v", tt2.Texts())
	}
}

func TestV05ClutterRemovedAndChartYDomainPadded(t *testing.T) {
	_, _, tt := newHeadless(t)
	settle(tt)

	for _, removed := range []string{
		"Add / remove with Enter",
		"hover for actions",
		"Edit either side · 2dp fiat / 4–6dp crypto",
		"0 errors",
	} {
		if tt.HasText(removed) {
			t.Errorf("persistent clutter %q still rendered: %v", removed, tt.Texts())
		}
	}

	// Verify Y-axis padding keeps extrema and reference line strictly inside plot.
	lo, hi := chartYDomain(117.0, 122.0, 117.0)
	y := chart.NewLinear(lo, hi).Nice(4)
	for _, tc := range []struct {
		name string
		val  float64
	}{
		{"min", 117.0},
		{"max", 122.0},
		{"ref", 117.0},
	} {
		at := y.At(tc.val)
		if at <= 0.04 || at >= 0.96 {
			t.Errorf("%s (%v) collided with axis edge: normalized y=%v (domain [%v, %v])",
				tc.name, tc.val, at, lo, hi)
		}
	}

	// Verify statusPillState produces compact labels.
	now := time.Now()
	if lbl, kind := statusPillState(market.Snapshot{Cached: true, Updated: now.Add(-2 * time.Minute)}, now); lbl != "Cached · 2m" || kind != "warning" {
		t.Errorf("cached pill = (%q, %q)", lbl, kind)
	}
	if lbl, kind := statusPillState(market.Snapshot{Quotes: testSnapshot().Quotes, Updated: now}, now); kind != "live" || lbl == "" {
		t.Errorf("live pill = (%q, %q)", lbl, kind)
	}
}

func TestV05MacOSTrayTickerRenderer(t *testing.T) {
	upQ := market.Quote{Symbol: "ANT", Price: 121.64, ChangePct: 4.68, Category: market.CategoryStocks}
	downQ := market.Quote{Symbol: "ANT", Price: 116.20, ChangePct: -1.92, Category: market.CategoryStocks}
	snap := market.Snapshot{}

	upDarkSpec := trayTickerSpecFor("ANT", upQ, true, snap, 0, config.TrayStandard, true)
	upLightSpec := trayTickerSpecFor("ANT", upQ, true, snap, 0, config.TrayStandard, false)
	downDarkSpec := trayTickerSpecFor("ANT", downQ, true, snap, 0, config.TrayStandard, true)
	compactSpec := trayTickerSpecFor("ANT", upQ, true, snap, 0, config.TrayCompact, true)
	priceOnlySpec := trayTickerSpecFor("ANT", upQ, true, snap, 0, config.TrayPriceOnly, true)

	upDarkPNG := renderTrayTickerPNG(upDarkSpec)
	upLightPNG := renderTrayTickerPNG(upLightSpec)
	downDarkPNG := renderTrayTickerPNG(downDarkSpec)
	compactPNG := renderTrayTickerPNG(compactSpec)
	priceOnlyPNG := renderTrayTickerPNG(priceOnlySpec)

	decode := func(name string, b []byte) (int, int) {
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s invalid PNG: %v", name, err)
		}
		bounds := img.Bounds()
		if bounds.Dy() != 36 {
			t.Fatalf("%s height = %d, want 36 (@2x 18pt)", name, bounds.Dy())
		}
		if bounds.Dx() <= 36 || bounds.Dx() >= 640 {
			t.Fatalf("%s cropped width = %d, expected tightly cropped ticker", name, bounds.Dx())
		}
		// Top-left corner must remain transparent so it blends natively with macOS menu bar.
		_, _, _, a := img.At(0, 0).RGBA()
		if a != 0 {
			t.Fatalf("%s corner (0,0) alpha = %d, want 0 (transparent background)", name, a)
		}
		return bounds.Dx(), bounds.Dy()
	}

	stdW, _ := decode("upDark", upDarkPNG)
	decode("upLight", upLightPNG)
	decode("downDark", downDarkPNG)
	compactW, _ := decode("compact", compactPNG)
	priceW, _ := decode("priceOnly", priceOnlyPNG)

	if !(priceW < compactW && compactW < stdW) {
		t.Fatalf("expected priceOnly (%d) < compact (%d) < standard (%d)", priceW, compactW, stdW)
	}
	if bytes.Equal(upDarkPNG, upLightPNG) {
		t.Fatal("dark and light menu bar ticker PNGs must differ")
	}
	if bytes.Equal(upDarkPNG, downDarkPNG) {
		t.Fatal("positive and negative menu bar ticker PNGs must differ")
	}
}
