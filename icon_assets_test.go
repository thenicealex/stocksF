package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func decodePNGAsset(t *testing.T, relPath string) image.Image {
	t.Helper()
	f, err := os.Open(filepath.FromSlash(relPath))
	if err != nil {
		t.Fatalf("open %s: %v", relPath, err)
	}
	defer f.Close()

	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode PNG %s: %v", relPath, err)
	}
	return img
}

func nrgbaAt(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func TestAppIconPNG(t *testing.T) {
	img := decodePNGAsset(t, "resources/icon.png")
	b := img.Bounds()
	if b.Dx() != 1024 || b.Dy() != 1024 {
		t.Fatalf("resources/icon.png dimensions = %dx%d, want 1024x1024", b.Dx(), b.Dy())
	}

	corners := []image.Point{
		{X: b.Min.X, Y: b.Min.Y},
		{X: b.Max.X - 1, Y: b.Min.Y},
		{X: b.Min.X, Y: b.Max.Y - 1},
		{X: b.Max.X - 1, Y: b.Max.Y - 1},
	}
	for _, pt := range corners {
		if c := nrgbaAt(img, pt.X, pt.Y); c.A != 0 {
			t.Errorf("corner (%d,%d) alpha = %d, want 0", pt.X, pt.Y, c.A)
		}
	}

	center := nrgbaAt(img, b.Min.X+512, b.Min.Y+512)
	if center.A != 255 {
		t.Errorf("center (512,512) alpha = %d, want 255", center.A)
	}
	if center.R == 0 && center.G == 0 && center.B == 0 {
		t.Errorf("center (512,512) RGB = (0,0,0), want non-zero color")
	}

	var minR, minG, minB uint8 = 255, 255, 255
	var maxR, maxG, maxB uint8
	distinct := make(map[uint32]struct{})
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := nrgbaAt(img, x, y)
			if c.A != 255 {
				continue
			}
			minR, maxR = min(minR, c.R), max(maxR, c.R)
			minG, maxG = min(minG, c.G), max(maxG, c.G)
			minB, maxB = min(minB, c.B), max(maxB, c.B)
			key := uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
			distinct[key] = struct{}{}
		}
	}
	spread := max(int(maxR-minR), max(int(maxG-minG), int(maxB-minB)))
	if len(distinct) < 1000 || spread < 64 {
		t.Errorf("resources/icon.png lacks rich color variance: distinct=%d, maxChannelSpread=%d",
			len(distinct), spread)
	}
}

func TestAppIconSourcePNG(t *testing.T) {
	img := decodePNGAsset(t, "resources/icon-source.png")
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 512 || h < 512 {
		t.Fatalf("resources/icon-source.png dimensions = %dx%d, want >= 512x512", w, h)
	}
	if w != h {
		t.Fatalf("resources/icon-source.png dimensions = %dx%d, want square aspect ratio", w, h)
	}
}

func TestAppIconICNS(t *testing.T) {
	data, err := os.ReadFile(filepath.FromSlash("resources/icon.icns"))
	if err != nil {
		t.Fatalf("read resources/icon.icns: %v", err)
	}
	if len(data) < 8 {
		t.Fatalf("resources/icon.icns too short: %d bytes", len(data))
	}
	if got := string(data[:4]); got != "icns" {
		t.Fatalf("resources/icon.icns magic = %q, want %q", got, "icns")
	}
	totalLen := binary.BigEndian.Uint32(data[4:8])
	if int(totalLen) != len(data) {
		t.Fatalf("resources/icon.icns header length = %d, file size = %d", totalLen, len(data))
	}

	required := map[string]int{
		"ic11": 32,
		"ic12": 64,
		"ic07": 128,
		"ic13": 256,
		"ic08": 256,
		"ic14": 512,
		"ic09": 512,
		"ic10": 1024,
	}
	seen := make(map[string]int, len(required))

	offset := 8
	for offset < len(data) {
		if offset+8 > len(data) {
			t.Fatalf("truncated chunk header at offset %d", offset)
		}
		kind := string(data[offset : offset+4])
		chunkLen := int(binary.BigEndian.Uint32(data[offset+4 : offset+8]))
		if chunkLen < 8 || offset+chunkLen > len(data) {
			t.Fatalf("invalid chunk %q length %d at offset %d (file size %d)", kind, chunkLen, offset, len(data))
		}
		payload := data[offset+8 : offset+chunkLen]
		if wantSize, ok := required[kind]; ok {
			seen[kind]++
			img, err := png.Decode(bytes.NewReader(payload))
			if err != nil {
				t.Fatalf("chunk %q PNG decode: %v", kind, err)
			}
			pb := img.Bounds()
			if pb.Dx() != wantSize || pb.Dy() != wantSize {
				t.Errorf("chunk %q PNG dimensions = %dx%d, want %dx%d",
					kind, pb.Dx(), pb.Dy(), wantSize, wantSize)
			}
		}
		offset += chunkLen
	}

	for kind := range required {
		if seen[kind] != 1 {
			t.Errorf("chunk %q count = %d, want 1", kind, seen[kind])
		}
	}
}

func TestMenuBarTemplateIcons(t *testing.T) {
	cases := []struct {
		path string
		size int
	}{
		{path: "resources/menubar-template.png", size: 16},
		{path: "resources/menubar-template@2x.png", size: 32},
	}

	for _, tc := range cases {
		t.Run(filepath.Base(tc.path), func(t *testing.T) {
			img := decodePNGAsset(t, tc.path)
			b := img.Bounds()
			if b.Dx() != tc.size || b.Dy() != tc.size {
				t.Fatalf("%s dimensions = %dx%d, want %dx%d", tc.path, b.Dx(), b.Dy(), tc.size, tc.size)
			}

			nonZeroAlpha := 0
			total := tc.size * tc.size
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					if nrgbaAt(img, x, y).A > 0 {
						nonZeroAlpha++
					}
				}
			}
			if nonZeroAlpha == 0 || nonZeroAlpha == total {
				t.Errorf("%s non-empty alpha coverage invalid: %d/%d pixels", tc.path, nonZeroAlpha, total)
			}
		})
	}
}
