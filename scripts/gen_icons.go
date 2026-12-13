//go:build ignore

// gen_icons generates stocksF's minimalist macOS app icon (resources/icon.png,
// resources/icon.icns) and monochrome menu bar template icons
// (resources/menubar-template.png, resources/menubar-template@2x.png) in pure Go.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	if err := os.MkdirAll("resources", 0o755); err != nil {
		fatal(err)
	}
	appImg := renderAppIcon(1024)
	pngBytes := encodePNG(appImg)
	if err := os.WriteFile(filepath.Join("resources", "icon.png"), pngBytes, 0o644); err != nil {
		fatal(err)
	}
	icnsBytes, err := buildICNS(appImg)
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(filepath.Join("resources", "icon.icns"), icnsBytes, 0o644); err != nil {
		fatal(err)
	}

	tmpl2x := renderTemplateIcon(32)
	if err := os.WriteFile(filepath.Join("resources", "menubar-template@2x.png"), encodePNG(tmpl2x), 0o644); err != nil {
		fatal(err)
	}
	tmpl1x := renderTemplateIcon(16)
	if err := os.WriteFile(filepath.Join("resources", "menubar-template.png"), encodePNG(tmpl1x), 0o644); err != nil {
		fatal(err)
	}
	fmt.Printf("Generated icons: icon.png (%d B), icon.icns (%d B), menubar-template@2x.png\n",
		len(pngBytes), len(icnsBytes))
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "gen_icons: %v\n", err)
	os.Exit(1)
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		fatal(err)
	}
	return buf.Bytes()
}

// renderAppIcon draws a minimalist macOS squircle icon with a subtle dark
// slate gradient, crisp hairline reference ticks, and a rising emerald pulse
// curve with soft area glow.
func renderAppIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	pad := s * 0.095
	w := s - 2*pad
	rad := w * 0.225

	// Normalized polyline vertices inside [0..1] x [0..1] of the icon tile.
	pts := [][2]float64{
		{0.18, 0.67},
		{0.34, 0.54},
		{0.47, 0.61},
		{0.64, 0.40},
		{0.82, 0.28},
	}
	absPts := make([][2]float64, len(pts))
	for i, p := range pts {
		absPts[i] = [2]float64{pad + p[0]*w, pad + p[1]*w}
	}
	strokeW := w * 0.044
	nodeR := w * 0.056

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			sdf := roundedRectSDF(px-s/2, py-s/2, w/2, w/2, rad)
			if sdf > 1.5 {
				continue
			}
			// Smooth anti-aliased tile edge.
			cov := clamp01(0.5 - sdf/1.5)
			if cov <= 0 {
				continue
			}

			// Vertical slate gradient background.
			ty := clamp01((py - pad) / w)
			r := lerp(26, 13, ty)
			g := lerp(33, 18, ty)
			b := lerp(46, 28, ty)

			// Subtle top-left rim sheen.
			if sdf > -w*0.012 && sdf < 0 {
				rim := clamp01((1 - ty) * 0.22)
				r = lerp(r, 255, rim)
				g = lerp(g, 255, rim)
				b = lerp(b, 255, rim)
			}

			// Subtle horizontal reference hairlines.
			for _, gy := range []float64{0.34, 0.52, 0.70} {
				hy := pad + gy*w
				if math.Abs(py-hy) < s*0.002 && px > pad+w*0.14 && px < pad+w*0.86 {
					r = lerp(r, 148, 0.14)
					g = lerp(g, 163, 0.14)
					b = lerp(b, 184, 0.14)
				}
			}

			// Soft emerald area fill beneath the rising trendline.
			if px >= absPts[0][0] && px <= absPts[len(absPts)-1][0] {
				cy := polylineY(absPts, px)
				baseY := pad + 0.78*w
				if py >= cy && py <= baseY {
					fade := 1 - clamp01((py-cy)/(baseY-cy))
					alpha := fade * fade * 0.34
					r = lerp(r, 16, alpha)
					g = lerp(g, 185, alpha)
					b = lerp(b, 129, alpha)
				}
			}

			// Rising pulse curve stroke + soft glow.
			dMin := math.Inf(1)
			for i := 0; i < len(absPts)-1; i++ {
				d := distSeg(px, py, absPts[i][0], absPts[i][1], absPts[i+1][0], absPts[i+1][1])
				if d < dMin {
					dMin = d
				}
			}
			if dMin < strokeW*2.2 {
				glow := clamp01(1-dMin/(strokeW*2.2)) * 0.28
				r = lerp(r, 52, glow)
				g = lerp(g, 211, glow)
				b = lerp(b, 153, glow)
			}
			if dMin < strokeW+1.2 {
				sc := clamp01((strokeW + 0.6 - dMin) / 1.4)
				tx := clamp01((px - absPts[0][0]) / (absPts[len(absPts)-1][0] - absPts[0][0]))
				lr := lerp(16, 110, tx)
				lg := lerp(185, 231, tx)
				lb := lerp(129, 183, tx)
				r = lerp(r, lr, sc)
				g = lerp(g, lg, sc)
				b = lerp(b, lb, sc)
			}

			// Bright terminal peak node.
			end := absPts[len(absPts)-1]
			dn := math.Hypot(px-end[0], py-end[1])
			if dn < nodeR*1.8 {
				glow := clamp01(1-dn/(nodeR*1.8)) * 0.45
				r = lerp(r, 110, glow)
				g = lerp(g, 231, glow)
				b = lerp(b, 183, glow)
			}
			if dn < nodeR+1.0 {
				nc := clamp01((nodeR + 0.5 - dn) / 1.2)
				r = lerp(r, 236, nc)
				g = lerp(g, 253, nc)
				b = lerp(b, 245, nc)
			}

			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(clamp01(r/255)*255 + 0.5),
				G: uint8(clamp01(g/255)*255 + 0.5),
				B: uint8(clamp01(b/255)*255 + 0.5),
				A: uint8(cov*255 + 0.5),
			})
		}
	}
	return img
}

func renderTemplateIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	scale := float64(size) / 32.0
	pts := [][2]float64{
		{4.5 * scale, 22.5 * scale},
		{11.5 * scale, 16.0 * scale},
		{16.5 * scale, 19.5 * scale},
		{26.5 * scale, 9.0 * scale},
	}
	inside := func(px, py float64) bool {
		for i := 0; i < len(pts)-1; i++ {
			if distSeg(px, py, pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1]) <= 1.9*scale {
				return true
			}
		}
		if distSeg(px, py, 26.5*scale, 9.0*scale, 21.0*scale, 9.2*scale) <= 1.7*scale ||
			distSeg(px, py, 26.5*scale, 9.0*scale, 26.2*scale, 14.5*scale) <= 1.7*scale {
			return true
		}
		return false
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			hits := 0
			for sy := 0; sy < 4; sy++ {
				py := float64(y) + (float64(sy)+0.5)/4.0
				for sx := 0; sx < 4; sx++ {
					px := float64(x) + (float64(sx)+0.5)/4.0
					if inside(px, py) {
						hits++
					}
				}
			}
			if hits > 0 {
				a := uint8((255*hits + 8) / 16)
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: a})
			}
		}
	}
	return img
}

func buildICNS(src *image.NRGBA) ([]byte, error) {
	entries := []struct {
		kind string
		size int
	}{
		{"ic11", 32}, {"ic12", 64}, {"ic07", 128}, {"ic13", 256}, {"ic08", 256},
		{"ic14", 512}, {"ic09", 512}, {"ic10", 1024},
	}
	var body bytes.Buffer
	for _, e := range entries {
		resized := resizeBox(src, e.size)
		p := encodePNG(resized)
		body.WriteString(e.kind)
		_ = binary.Write(&body, binary.BigEndian, uint32(len(p)+8))
		body.Write(p)
	}
	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(body.Len()+8))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func resizeBox(src *image.NRGBA, size int) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == size && h == size {
		return src
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	sx, sy := float64(w)/float64(size), float64(h)/float64(size)
	for y := 0; y < size; y++ {
		y0, y1 := int(float64(y)*sy), max(int(float64(y+1)*sy), int(float64(y)*sy)+1)
		for x := 0; x < size; x++ {
			x0, x1 := int(float64(x)*sx), max(int(float64(x+1)*sx), int(float64(x)*sx)+1)
			var r, g, bl, a, n float64
			for yy := y0; yy < y1 && yy < h; yy++ {
				for xx := x0; xx < x1 && xx < w; xx++ {
					c := src.NRGBAAt(xx, yy)
					ca := float64(c.A)
					r += float64(c.R) * ca
					g += float64(c.G) * ca
					bl += float64(c.B) * ca
					a += ca
					n++
				}
			}
			if a > 0 && n > 0 {
				dst.SetNRGBA(x, y, color.NRGBA{
					R: uint8(r/a + 0.5),
					G: uint8(g/a + 0.5),
					B: uint8(bl/a + 0.5),
					A: uint8(a/n + 0.5),
				})
			}
		}
	}
	return dst
}

func roundedRectSDF(x, y, hx, hy, r float64) float64 {
	qx := math.Abs(x) - (hx - r)
	qy := math.Abs(y) - (hy - r)
	return math.Hypot(max(qx, 0), max(qy, 0)) + min(max(qx, qy), 0) - r
}

func distSeg(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	l2 := vx*vx + vy*vy
	if l2 == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := clamp01(((px-ax)*vx + (py-ay)*vy) / l2)
	return math.Hypot(px-(ax+t*vx), py-(ay+t*vy))
}

func polylineY(pts [][2]float64, x float64) float64 {
	for i := 0; i < len(pts)-1; i++ {
		if x >= pts[i][0] && x <= pts[i+1][0] {
			t := (x - pts[i][0]) / (pts[i+1][0] - pts[i][0])
			return lerp(pts[i][1], pts[i+1][1], t)
		}
	}
	return pts[len(pts)-1][1]
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
func clamp01(v float64) float64    { return max(0, min(1, v)) }
