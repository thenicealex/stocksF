//go:build ignore

// gen_icons generates stocksF's macOS app icon (resources/icon.png,
// resources/icon.icns) from resources/icon-source.png and monochrome menu bar
// template icons (resources/menubar-template.png, resources/menubar-template@2x.png)
// in pure Go.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	if err := os.MkdirAll("resources", 0o755); err != nil {
		fatal(err)
	}
	srcImg, err := loadImage(filepath.Join("resources", "icon-source.png"))
	if err != nil {
		fatal(err)
	}
	appImg := renderAppIconFromSource(srcImg, 1024)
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

func loadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return img, nil
}

// renderAppIconFromSource center-crops src to a square, resamples it into the
// macOS standard padded icon tile with a continuous superellipse (n=5.0)
// squircle mask, adds a subtle top glass rim highlight, and composites a soft
// downward drop shadow.
func renderAppIconFromSource(src image.Image, size int) *image.NRGBA {
	square := centerCropSquareNRGBA(src)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	s := float64(size)
	pad := s * 0.095
	w := s - 2*pad
	halfW := w / 2.0
	cx, cy := s/2.0, s/2.0
	const squircleN = 5.0
	const aaWidth = 1.25

	shadowOffY := s * 0.012
	shadowBlur := s * 0.028
	const shadowMaxAlpha = 0.28

	rimThinW := w * 0.0045
	rimSoftW := w * 0.016

	for y := 0; y < size; y++ {
		py := float64(y) + 0.5
		ty := clamp01((py - pad) / w)
		topFade := math.Pow(clamp01(1.0-ty/0.62), 1.6)

		for x := 0; x < size; x++ {
			px := float64(x) + 0.5

			sdf := squircleSDF(px-cx, py-cy, halfW, squircleN)
			cov := clamp01(0.5 - sdf/aaWidth)

			shSDF := squircleSDF(px-cx, py-(cy+shadowOffY), halfW, squircleN)
			var shA float64
			if shSDF <= 0 {
				shA = shadowMaxAlpha
			} else {
				ratio := shSDF / shadowBlur
				if ratio < 3.5 {
					shA = shadowMaxAlpha * math.Exp(-ratio*ratio)
				}
			}

			if cov <= 0 && shA < 1.0/510.0 {
				continue
			}

			var fgR, fgG, fgB float64
			if cov > 0 {
				u := (px - pad) / w
				v := (py - pad) / w
				fgR, fgG, fgB = sampleBicubic(square, u, v)

				// Subtle glass inner rim highlight along top-to-upper-sides bevel.
				if sdf < 0 && topFade > 0 {
					inDist := -sdf
					var rim float64
					if inDist < rimThinW {
						// Crisp specular edge highlight.
						edge := 1.0 - inDist/rimThinW
						rim += edge * edge * 0.24 * topFade
					}
					if inDist < rimSoftW {
						// Soft inner glass bevel sheen.
						bevel := 1.0 - inDist/rimSoftW
						rim += bevel * bevel * 0.06 * topFade
					}
					if rim > 0 {
						rim = clamp01(rim)
						fgR = lerp(fgR, 240, rim)
						fgG = lerp(fgG, 248, rim)
						fgB = lerp(fgB, 255, rim)
					}
				}
			}

			// Porter-Duff source-over: foreground squircle over black drop shadow.
			outA := cov + shA*(1.0-cov)
			if outA < 1.0/510.0 {
				continue
			}
			outR := (fgR * cov) / outA
			outG := (fgG * cov) / outA
			outB := (fgB * cov) / outA

			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(clamp01(outR/255.0)*255.0 + 0.5),
				G: uint8(clamp01(outG/255.0)*255.0 + 0.5),
				B: uint8(clamp01(outB/255.0)*255.0 + 0.5),
				A: uint8(clamp01(outA)*255.0 + 0.5),
			})
		}
	}
	return img
}

func centerCropSquareNRGBA(src image.Image) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	side := min(w, h)
	x0 := b.Min.X + (w-side)/2
	y0 := b.Min.Y + (h-side)/2

	dst := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			c := color.NRGBAModel.Convert(src.At(x0+x, y0+y)).(color.NRGBA)
			dst.SetNRGBA(x, y, c)
		}
	}
	return dst
}

// sampleBicubic samples an RGB color from a square NRGBA image at normalized
// coordinates (u, v) in [0, 1] using Catmull-Rom bicubic interpolation.
func sampleBicubic(src *image.NRGBA, u, v float64) (float64, float64, float64) {
	side := src.Bounds().Dx()
	fx := u*float64(side) - 0.5
	fy := v*float64(side) - 0.5
	ix := int(math.Floor(fx))
	iy := int(math.Floor(fy))
	tx := fx - float64(ix)
	ty := fy - float64(iy)

	var wx, wy [4]float64
	for i := 0; i < 4; i++ {
		wx[i] = catmullRom(tx - float64(i-1))
		wy[i] = catmullRom(ty - float64(i-1))
	}

	var r, g, b float64
	for j := 0; j < 4; j++ {
		sy := clampInt(iy+j-1, 0, side-1)
		wyj := wy[j]
		for i := 0; i < 4; i++ {
			sx := clampInt(ix+i-1, 0, side-1)
			weight := wx[i] * wyj
			c := src.NRGBAAt(sx, sy)
			r += float64(c.R) * weight
			g += float64(c.G) * weight
			b += float64(c.B) * weight
		}
	}
	return clamp255(r), clamp255(g), clamp255(b)
}

func catmullRom(t float64) float64 {
	t = math.Abs(t)
	if t < 1.0 {
		return (1.5*t-2.5)*t*t + 1.0
	}
	if t < 2.0 {
		return ((-0.5*t+2.5)*t-4.0)*t + 2.0
	}
	return 0
}

// squircleSDF returns the gradient-normalized pixel-space signed distance to a
// continuous superellipse |x/r|^n + |y/r|^n = 1 centered at the origin.
func squircleSDF(x, y, r, n float64) float64 {
	ux := math.Abs(x) / r
	uy := math.Abs(y) / r
	sum := math.Pow(ux, n) + math.Pow(uy, n)
	if sum == 0 {
		return -r
	}
	m := math.Pow(sum, 1.0/n)
	if m < 1e-9 {
		return -r
	}
	gx := math.Pow(ux/m, n-1.0)
	gy := math.Pow(uy/m, n-1.0)
	grad := math.Hypot(gx, gy)
	if grad < 1e-9 {
		return r * (m - 1.0)
	}
	return r * (m - 1.0) / grad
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

func distSeg(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	l2 := vx*vx + vy*vy
	if l2 == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := clamp01(((px-ax)*vx + (py-ay)*vy) / l2)
	return math.Hypot(px-(ax+t*vx), py-(ay+t*vy))
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
func clamp01(v float64) float64    { return max(0, min(1, v)) }
func clamp255(v float64) float64   { return max(0, min(255, v)) }
func clampInt(v, lo, hi int) int   { return max(lo, min(hi, v)) }
