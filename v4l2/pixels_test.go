package v4l2

import (
	"errors"
	"image/color"
	"math"
	"testing"
)

func TestRawRGBStrideAndOwnership(t *testing.T) {
	for _, fourcc := range []uint32{PixFmtRGB24, PixFmtBGR24} {
		data := []byte{255, 0, 0, 0, 255, 0, 97, 98, 0, 0, 255, 255, 255, 255}
		if fourcc == PixFmtBGR24 {
			for _, i := range []int{0, 3, 8, 11} {
				data[i], data[i+2] = data[i+2], data[i]
			}
		}
		d, err := newPixelDecoder(Format{2, 2, fourcc, 8, 16}, pixelColor{space: colorSRGB}, fieldNone)
		if err != nil {
			t.Fatal(err)
		}
		img, err := d.pixels(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []struct {
			x, y int
			want color.RGBA
		}{{0, 0, color.RGBA{255, 0, 0, 255}}, {1, 0, color.RGBA{0, 255, 0, 255}}, {0, 1, color.RGBA{0, 0, 255, 255}}, {1, 1, color.RGBA{255, 255, 255, 255}}} {
			if got := img.RGBAAt(q.x, q.y); got != q.want {
				t.Fatalf("%#x (%d,%d)=%v want%v", fourcc, q.x, q.y, got, q.want)
			}
		}
		for i := range data {
			data[i] = 0
		}
		if got := img.RGBAAt(0, 0); got != (color.RGBA{255, 0, 0, 255}) {
			t.Fatalf("image retained source bytes: %v", got)
		}
	}
}

func TestRawYUVLayoutsPreserveLuma(t *testing.T) {
	for _, q := range []struct {
		fourcc uint32
		format Format
		data   []byte
	}{
		{PixFmtYUYV, Format{2, 1, PixFmtYUYV, 6, 6}, []byte{16, 128, 235, 128}},
		{PixFmtUYVY, Format{2, 1, PixFmtUYVY, 6, 6}, []byte{128, 16, 128, 235}},
		{PixFmtNV12, Format{2, 2, PixFmtNV12, 4, 12}, []byte{16, 235, 99, 99, 16, 235, 99, 99, 128, 128}},
	} {
		d, err := newPixelDecoder(q.format, pixelColor{space: color709}, fieldNone)
		if err != nil {
			t.Fatal(err)
		}
		img, err := d.pixels(q.data)
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; y < img.Bounds().Dy(); y++ {
			if a, b := img.RGBAAt(0, y), img.RGBAAt(1, y); a != (color.RGBA{0, 0, 0, 255}) || b != (color.RGBA{255, 255, 255, 255}) {
				t.Fatalf("format%#x row%d=%v,%v", q.fourcc, y, a, b)
			}
		}
	}
}

func TestRawMatrixAndRange(t *testing.T) {
	for _, q := range []struct {
		name    string
		c       pixelColor
		y, u, v byte
		want    color.RGBA
	}{
		{"601limited", pixelColor{encoding: encoding601, quantization: quantLimited}, 81, 90, 240, color.RGBA{254, 0, 0, 255}},
		{"709default", pixelColor{space: color709}, 63, 102, 240, color.RGBA{255, 1, 0, 255}},
		{"601full", pixelColor{space: colorJPEG}, 76, 85, 255, color.RGBA{254, 0, 0, 255}},
		{"709full", pixelColor{space: color709, quantization: quantFull}, 54, 99, 255, color.RGBA{254, 0, 0, 255}},
	} {
		t.Run(q.name, func(t *testing.T) {
			d, err := newPixelDecoder(Format{2, 1, PixFmtYUYV, 4, 4}, q.c, fieldNone)
			if err != nil {
				t.Fatal(err)
			}
			img, err := d.pixels([]byte{q.y, q.u, q.y, q.v})
			if err != nil {
				t.Fatal(err)
			}
			got := img.RGBAAt(0, 0)
			for _, v := range [][2]byte{{got.R, q.want.R}, {got.G, q.want.G}, {got.B, q.want.B}} {
				if math.Abs(float64(v[0])-float64(v[1])) > 1 {
					t.Fatalf("got%v want%v", got, q.want)
				}
			}
		})
	}
	d, err := newPixelDecoder(Format{2, 1, PixFmtRGB24, 6, 6}, pixelColor{quantization: quantLimited}, fieldNone)
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.pixels([]byte{16, 16, 16, 235, 235, 235})
	if err != nil {
		t.Fatal(err)
	}
	if img.RGBAAt(0, 0) != (color.RGBA{0, 0, 0, 255}) || img.RGBAAt(1, 0) != (color.RGBA{255, 255, 255, 255}) {
		t.Fatal("limited RGB range ignored")
	}
}

func TestRawPixelValidation(t *testing.T) {
	good := Format{2, 2, PixFmtYUYV, 4, 8}
	for _, q := range []struct {
		name  string
		f     Format
		c     pixelColor
		field uint32
	}{
		{"shortstride", Format{2, 2, PixFmtYUYV, 3, 8}, pixelColor{}, fieldNone},
		{"shortimage", Format{2, 2, PixFmtYUYV, 4, 7}, pixelColor{}, fieldNone},
		{"oddYUYV", Format{3, 2, PixFmtYUYV, 6, 12}, pixelColor{}, fieldNone},
		{"oddNV12", Format{2, 3, PixFmtNV12, 2, 10}, pixelColor{}, fieldNone},
		{"huge", Format{math.MaxUint32, math.MaxUint32, PixFmtNV12, math.MaxUint32, math.MaxUint32}, pixelColor{}, fieldNone},
		{"pixelbudget", Format{16384, 8192, PixFmtRGB24, 49152, 402653184}, pixelColor{space: colorSRGB}, fieldNone},
		{"unknownYUVdefault", good, pixelColor{}, fieldNone},
		{"interlaced", good, pixelColor{}, 4},
		{"unsupportedmatrix", good, pixelColor{encoding: 6}, fieldNone},
		{"unsupportedHDR", good, pixelColor{transfer: 7}, fieldNone},
		{"unsupportedgamut", good, pixelColor{space: 10}, fieldNone},
		{"badrange", good, pixelColor{quantization: 99}, fieldNone},
	} {
		t.Run(q.name, func(t *testing.T) {
			if _, err := newPixelDecoder(q.f, q.c, q.field); err == nil {
				t.Fatal("invalid raw format accepted")
			}
		})
	}
	d, err := newPixelDecoder(good, pixelColor{space: colorSRGB}, fieldNone)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.pixels(make([]byte, 7)); !errors.Is(err, ErrInvalidBuffer) {
		t.Fatalf("short buffer=%v", err)
	}
}

func TestRawChromaOrder(t *testing.T) {
	for _, q := range []struct {
		f    Format
		data []byte
	}{
		{Format{2, 1, PixFmtYUYV, 4, 4}, []byte{81, 90, 81, 240}},
		{Format{2, 1, PixFmtUYVY, 4, 4}, []byte{90, 81, 240, 81}},
		{Format{2, 2, PixFmtNV12, 2, 6}, []byte{81, 81, 81, 81, 90, 240}},
	} {
		d, err := newPixelDecoder(q.f, pixelColor{encoding: encoding601, quantization: quantLimited}, fieldNone)
		if err != nil {
			t.Fatal(err)
		}
		img, err := d.pixels(q.data)
		if err != nil {
			t.Fatal(err)
		}
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				got := img.RGBAAt(x, y)
				if got.R < 253 || got.G > 1 || got.B > 1 {
					t.Fatalf("chroma swapped for%#x:(%d,%d)=%v", q.f.FourCC, x, y, got)
				}
			}
		}
	}
}
