package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func keyboardCursorTestBase() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 400, 120))
	for y := range 120 {
		for x := range 400 {
			img.SetRGBA(x, y, color.RGBA{uint8(20 + x%13), uint8(24 + y%11), uint8(28 + (x+y)%7), 255})
		}
	}
	return img
}

func keyboardCursorTestX(img draw.Image, area image.Rectangle) {
	ink := color.RGBA{230, 232, 234, 255}
	for y := range area.Dy() {
		x := y * (area.Dx() - 2) / (area.Dy() - 1)
		for offset := range 2 {
			img.Set(area.Min.X+x+offset, area.Min.Y+y, ink)
			img.Set(area.Max.X-1-x-offset, area.Min.Y+y, ink)
		}
	}
}

func keyboardCursorTestProbe(before image.Image) *image.RGBA {
	after := keyboardRegionTestCopy(before)
	keyboardRegionTestGlyphs(after, image.Rect(20, 30, 140, 54))
	keyboardCursorTestX(after, image.Rect(220, 30, 236, 54))
	return after
}

func keyboardCursorTestEqual(t *testing.T, got, want image.Image) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("image bounds changed: got %v want %v", got.Bounds(), want.Bounds())
	}
	for y := want.Bounds().Min.Y; y < want.Bounds().Max.Y; y++ {
		for x := want.Bounds().Min.X; x < want.Bounds().Max.X; x++ {
			gr, gg, gb, ga := got.At(x, y).RGBA()
			wr, wg, wb, wa := want.At(x, y).RGBA()
			if gr != wr || gg != wg || gb != wb || ga != wa {
				t.Fatalf("pixel (%d,%d) changed: got %#v want %#v", x, y, got.At(x, y), want.At(x, y))
			}
		}
	}
}

func TestKeyboardCursorMaskRestoresOnlyIsolatedCursor(t *testing.T) {
	region := &screenRegion{X: 10, Y: 20, Width: 380, Height: 48}
	row := image.Rect(region.X, region.Y, region.X+region.Width, region.Y+region.Height)
	for name, cursor := range map[string]image.Rectangle{
		"constant block":     image.Rect(320, 30, 336, 54),
		"constant bar":       image.Rect(320, 30, 322, 54),
		"constant underline": image.Rect(320, 52, 336, 54),
		"one blank column":   image.Rect(320, 30, 336, 54),
	} {
		t.Run(name, func(t *testing.T) {
			before := keyboardCursorTestBase()
			after := keyboardCursorTestProbe(before)
			draw.Draw(after, cursor, image.NewUniform(color.White), image.Point{}, draw.Src)
			if name == "one blank column" {
				gap := image.Rect(327, cursor.Min.Y, 328, cursor.Max.Y)
				draw.Draw(after, gap, before, gap.Min, draw.Src)
			}
			original := bytes.Clone(after.Pix)
			want := keyboardRegionTestCopy(after)
			padded := cursor.Inset(-2).Intersect(before.Bounds())
			draw.Draw(want, padded, before, padded.Min, draw.Src)
			keyboardCursorTestEqual(t, keyboardProbeWithoutCursor(before, after, region), want.SubImage(row))
			if !bytes.Equal(original, after.Pix) {
				t.Fatal("cursor masking mutated the input image")
			}
		})
	}
}

func TestKeyboardCursorMaskKeepsUncertainCandidates(t *testing.T) {
	region := &screenRegion{X: 10, Y: 20, Width: 380, Height: 48}
	row := image.Rect(region.X, region.Y, region.X+region.Width, region.Y+region.Height)
	for _, mode := range []string{"cursor off sparse x", "short gap", "no preceding run", "sparse last glyph", "tiny solid noise"} {
		t.Run(mode, func(t *testing.T) {
			before := keyboardCursorTestBase()
			after := keyboardCursorTestProbe(before)
			switch mode {
			case "short gap":
				draw.Draw(after, image.Rect(260, 30, 276, 54), image.NewUniform(color.White), image.Point{}, draw.Src)
			case "no preceding run":
				after = keyboardRegionTestCopy(before)
				draw.Draw(after, image.Rect(320, 30, 336, 54), image.NewUniform(color.White), image.Point{}, draw.Src)
			case "sparse last glyph":
				keyboardCursorTestX(after, image.Rect(320, 30, 336, 54))
			case "tiny solid noise":
				draw.Draw(after, image.Rect(320, 30, 322, 32), image.NewUniform(color.White), image.Point{}, draw.Src)
			}
			want := keyboardRegionTestCopy(after)
			keyboardCursorTestEqual(t, keyboardProbeWithoutCursor(before, after, region), want.SubImage(row))
			keyboardCursorTestEqual(t, after, want)
		})
	}
}

func TestKeyboardCursorMaskPreservesWrongGlyphsAndStalePrefix(t *testing.T) {
	before := keyboardCursorTestBase()
	after := keyboardCursorTestProbe(before)
	// Wrong glyphs and a stale prefix must stay available to exact OCR comparison.
	keyboardCursorTestX(after, image.Rect(30, 30, 46, 54))
	keyboardRegionTestGlyphs(after, image.Rect(170, 30, 186, 54))
	keyboardRegionTestGlyphs(after, image.Rect(220, 30, 236, 54))
	cursor := image.Rect(320, 30, 336, 54)
	draw.Draw(after, cursor, image.NewUniform(color.White), image.Point{}, draw.Src)
	want := keyboardRegionTestCopy(after)
	padded := cursor.Inset(-2)
	draw.Draw(want, padded, before, padded.Min, draw.Src)
	original := bytes.Clone(after.Pix)
	region := &screenRegion{X: 10, Y: 20, Width: 380, Height: 48}
	row := image.Rect(region.X, region.Y, region.X+region.Width, region.Y+region.Height)
	keyboardCursorTestEqual(t, keyboardProbeWithoutCursor(before, after, region), want.SubImage(row))
	if !bytes.Equal(original, after.Pix) {
		t.Fatal("cursor masking mutated the input image")
	}
}
