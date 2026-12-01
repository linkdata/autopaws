package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"
)

func keyboardRegionTestImage(bounds image.Rectangle, probe bool) image.Image {
	img := image.NewRGBA(bounds)
	draw.Draw(img, bounds, image.NewUniform(color.RGBA{24, 26, 28, 255}), image.Point{}, draw.Src)
	keyboardRegionTestGlyphs(img, image.Rect(bounds.Min.X+8, bounds.Min.Y+30, bounds.Min.X+32, bounds.Min.Y+54))
	if probe {
		keyboardRegionTestGlyphs(img, image.Rect(bounds.Min.X+40, bounds.Min.Y+30, bounds.Min.X+220, bounds.Min.Y+54))
	}
	return img
}

func keyboardRegionTestGlyphs(img draw.Image, area image.Rectangle) {
	ink := image.NewUniform(color.RGBA{220, 222, 224, 255})
	for x := area.Min.X; x < area.Max.X; x += 12 {
		for _, bar := range []image.Rectangle{
			image.Rect(x+1, area.Min.Y, x+3, area.Max.Y),
			image.Rect(x+9, area.Min.Y, x+11, area.Max.Y),
			image.Rect(x, area.Min.Y, x+12, area.Min.Y+2),
			image.Rect(x, area.Min.Y+area.Dy()/2, x+12, area.Min.Y+area.Dy()/2+2),
			image.Rect(x, area.Max.Y-2, x+12, area.Max.Y),
		} {
			draw.Draw(img, bar.Intersect(area), ink, image.Point{}, draw.Src)
		}
	}
}

func keyboardRegionTestCopy(source image.Image) *image.RGBA {
	img := image.NewRGBA(source.Bounds())
	draw.Draw(img, img.Bounds(), source, source.Bounds().Min, draw.Src)
	return img
}

func keyboardRegionTestJPEG(t *testing.T, source image.Image) image.Image {
	t.Helper()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, source, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(encoded.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestKeyboardProbeRegionIgnoresNonProbeChanges(t *testing.T) {
	bounds := image.Rect(0, 0, 320, 160)
	before := keyboardRegionTestImage(bounds, false)
	cursor := keyboardRegionTestCopy(before)
	draw.Draw(cursor, image.Rect(40, 30, 42, 54), image.NewUniform(color.White), image.Point{}, draw.Src)
	clock := keyboardRegionTestCopy(before)
	keyboardRegionTestGlyphs(clock, image.Rect(268, 8, 308, 18))
	lower := keyboardRegionTestCopy(before)
	keyboardRegionTestGlyphs(lower, image.Rect(40, 110, 220, 134))
	tall := keyboardRegionTestCopy(before)
	keyboardRegionTestGlyphs(tall, image.Rect(40, 10, 220, 60))
	noise := keyboardRegionTestCopy(before)
	for y := range bounds.Max.Y {
		for x := range bounds.Max.X {
			pixel := noise.RGBAAt(x, y)
			delta := (x*5+y*11)%7 - 3
			pixel.R, pixel.G, pixel.B = uint8(int(pixel.R)+delta), uint8(int(pixel.G)-delta), uint8(int(pixel.B)+delta)
			noise.SetRGBA(x, y, pixel)
		}
	}
	for name, frames := range map[string][2]image.Image{
		"unchanged":  {before, before},
		"cursor":     {before, cursor},
		"clock":      {before, clock},
		"lower row":  {before, lower},
		"tall band":  {before, tall},
		"JPEG noise": {keyboardRegionTestJPEG(t, before), keyboardRegionTestJPEG(t, noise)},
	} {
		t.Run(name, func(t *testing.T) {
			region, err := keyboardProbeRegion(frames[0], frames[1])
			if region != nil || err != nil {
				t.Fatalf("non-probe change produced region=%+v err=%v", region, err)
			}
		})
	}
}

func TestKeyboardProbeRegionKeepsInputStartAndSuffixRoom(t *testing.T) {
	for _, width := range []int{320, 224} {
		bounds := image.Rect(0, 0, width, 160)
		region, err := keyboardProbeRegion(keyboardRegionTestImage(bounds, false), keyboardRegionTestImage(bounds, true))
		if err != nil || region == nil {
			t.Fatalf("probe not located at width %d: %+v, %v", width, region, err)
		}
		actual := image.Rect(region.X, region.Y, region.X+region.Width, region.Y+region.Height)
		want := image.Rect(36, 26, width, 58)
		if !actual.In(bounds) || !want.In(actual) || actual.Max.X != bounds.Max.X {
			t.Errorf("width %d region %v omits probe margins/suffix room %v", width, actual, want)
		}
	}
}

func TestKeyboardProbeRegionIgnoresSmallClockAlongsideProbe(t *testing.T) {
	bounds := image.Rect(0, 0, 320, 160)
	before := keyboardRegionTestJPEG(t, keyboardRegionTestImage(bounds, false))
	after := keyboardRegionTestCopy(keyboardRegionTestImage(bounds, true))
	keyboardRegionTestGlyphs(after, image.Rect(268, 8, 308, 18))
	region, err := keyboardProbeRegion(before, keyboardRegionTestJPEG(t, after))
	if err != nil || region == nil {
		t.Fatalf("probe plus clock not located: %+v, %v", region, err)
	}
	actual := image.Rect(region.X, region.Y, region.X+region.Width, region.Y+region.Height)
	if !image.Rect(40, 30, 220, 54).In(actual) || actual.Min.Y <= 18 || !actual.In(bounds) {
		t.Errorf("probe region included clock or omitted input: %v", actual)
	}
}

func TestKeyboardProbeRegionRejectsAmbiguityAndSizeChanges(t *testing.T) {
	bounds := image.Rect(0, 0, 320, 240)
	before := keyboardRegionTestImage(bounds, false)
	after := keyboardRegionTestCopy(before)
	keyboardRegionTestGlyphs(after, image.Rect(40, 20, 220, 44))
	keyboardRegionTestGlyphs(after, image.Rect(40, 70, 220, 94))
	if region, err := keyboardProbeRegion(before, after); region != nil || err != nil {
		t.Fatalf("ambiguous input bands produced region=%+v err=%v", region, err)
	}
	if region, err := keyboardProbeRegion(before, image.NewRGBA(image.Rect(0, 0, 321, 240))); region != nil || err == nil {
		t.Fatalf("changed capture dimensions accepted: region=%+v err=%v", region, err)
	}
}
