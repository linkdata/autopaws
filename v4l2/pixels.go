package v4l2

import (
	"fmt"
	"image"
	"math"
)

// Linux UAPI values used by the raw-pixel decoder. Matrix/range defaults follow
// videodev2.h; unsupported HDR/gamut encodings are rejected, not guessed.
const (
	colorDefault    = 0
	color170M       = 1
	color709        = 3
	color470M       = 5
	color470BG      = 6
	colorJPEG       = 7
	colorSRGB       = 8
	encodingDefault = 0
	encoding601     = 1
	encoding709     = 2
	quantDefault    = 0
	quantFull       = 1
	quantLimited    = 2
	transferDefault = 0
	transfer709     = 1
	transferSRGB    = 2
	fieldNone       = 1
)

type (
	pixelColor   struct{ space, encoding, quantization, transfer uint32 }
	pixelDecoder struct {
		format          Format
		required        int
		y, r, gu, gv, b [256]int32
		rgb             [256]uint8
	}
)

func pixelQuality(fourcc uint32) int {
	switch fourcc {
	case PixFmtRGB24, PixFmtBGR24:
		return 0
	case PixFmtYUYV, PixFmtUYVY:
		return 1
	case PixFmtNV12:
		return 2
	case PixFmtMJPEG:
		return 3
	default:
		return -1
	}
}

func newPixelDecoder(f Format, c pixelColor, field uint32) (*pixelDecoder, error) {
	if f.FourCC == PixFmtMJPEG {
		return nil, nil
	}
	if pixelQuality(f.FourCC) < 0 {
		return nil, ErrUnsupportedFormat
	}
	if f.Width == 0 || f.Height == 0 || field != fieldNone {
		return nil, fmt.Errorf("raw dimensions/field: %w", ErrUnsupportedFormat)
	}
	w, h, stride := uint64(f.Width), uint64(f.Height), uint64(f.BytesPerLine)
	row, rows := w*2, h
	switch f.FourCC {
	case PixFmtRGB24, PixFmtBGR24:
		row = w * 3
	case PixFmtYUYV, PixFmtUYVY:
		if w%2 != 0 {
			return nil, fmt.Errorf("odd packed-YUV width: %w", ErrUnsupportedFormat)
		}
	case PixFmtNV12:
		if w%2 != 0 || h%2 != 0 {
			return nil, fmt.Errorf("odd NV12 dimensions: %w", ErrUnsupportedFormat)
		}
		row, rows = w, h+h/2
	}
	maxInt := uint64(^uint(0) >> 1)
	if stride < row || rows > math.MaxUint64/max(stride, 1) || w*h > MaxImagePixels || w*h > maxInt/4 {
		return nil, fmt.Errorf("raw stride/dimensions: %w", ErrInvalidBuffer)
	}
	required := stride*(rows-1) + row
	if required > maxInt || required > uint64(f.SizeImage) {
		return nil, fmt.Errorf("raw sizeimage: %w", ErrInvalidBuffer)
	}
	switch c.space {
	case colorDefault, color170M, color709, color470M, color470BG, colorJPEG, colorSRGB:
	default:
		return nil, fmt.Errorf("raw colorspace %d: %w", c.space, ErrUnsupportedFormat)
	}
	if c.transfer != transferDefault && c.transfer != transfer709 && c.transfer != transferSRGB {
		return nil, fmt.Errorf("raw transfer %d: %w", c.transfer, ErrUnsupportedFormat)
	}
	rgb := f.FourCC == PixFmtRGB24 || f.FourCC == PixFmtBGR24
	if !rgb && c.space == colorDefault && c.encoding == encodingDefault {
		return nil, fmt.Errorf("raw YCbCr matrix is unspecified: %w", ErrUnsupportedFormat)
	}
	if c.quantization == quantDefault {
		c.quantization = quantLimited
		if rgb || c.space == colorJPEG {
			c.quantization = quantFull
		}
	}
	if c.quantization != quantFull && c.quantization != quantLimited {
		return nil, fmt.Errorf("raw quantization %d: %w", c.quantization, ErrUnsupportedFormat)
	}
	d := &pixelDecoder{format: f, required: int(required)}
	yOffset, yRange, chromaRange := 0.0, 255.0, 255.0
	if c.quantization == quantLimited {
		yOffset, yRange, chromaRange = 16, 219, 224
	}
	if rgb {
		for i := range d.rgb {
			d.rgb[i] = clipPixel(int32(math.Round((float64(i) - yOffset) * 255 / yRange * 65536)))
		}
		return d, nil
	}
	if c.encoding == encodingDefault {
		c.encoding = encoding601
		if c.space == color709 {
			c.encoding = encoding709
		}
	}
	kr, kb := 0.299, 0.114
	switch c.encoding {
	case encoding601:
	case encoding709:
		kr, kb = 0.2126, 0.0722
	default:
		return nil, fmt.Errorf("raw YCbCr encoding %d: %w", c.encoding, ErrUnsupportedFormat)
	}
	kg := 1 - kr - kb
	for i := range d.y {
		d.y[i] = int32(math.Round((float64(i) - yOffset) * 255 / yRange * 65536))
		v := (float64(i) - 128) * 255 / chromaRange * 65536
		d.r[i] = int32(math.Round(2 * (1 - kr) * v))
		d.b[i] = int32(math.Round(2 * (1 - kb) * v))
		d.gu[i] = int32(math.Round(-2 * kb * (1 - kb) / kg * v))
		d.gv[i] = int32(math.Round(-2 * kr * (1 - kr) / kg * v))
	}
	return d, nil
}

func clipPixel(value int32) uint8 { return uint8(max(0, min(255, (value+32768)>>16))) }

// pixels converts while the MMAP buffer is owned. The returned RGBA has no
// references into the driver buffer, including its stride padding.
func (d *pixelDecoder) pixels(data []byte) (*image.RGBA, error) {
	if len(data) < d.required {
		return nil, fmt.Errorf("short raw frame: %w", ErrInvalidBuffer)
	}
	w, h, stride := int(d.format.Width), int(d.format.Height), int(d.format.BytesPerLine)
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			target := y*out.Stride + x*4
			var r, g, b uint8
			switch d.format.FourCC {
			case PixFmtRGB24, PixFmtBGR24:
				source := y*stride + x*3
				r, g, b = d.rgb[data[source]], d.rgb[data[source+1]], d.rgb[data[source+2]]
				if d.format.FourCC == PixFmtBGR24 {
					r, b = b, r
				}
			default:
				var yy, u, v uint8
				if d.format.FourCC == PixFmtNV12 {
					yy = data[y*stride+x]
					uv := stride*h + (y/2)*stride + (x &^ 1)
					u, v = data[uv], data[uv+1]
				} else {
					pair := y*stride + (x&^1)*2
					if d.format.FourCC == PixFmtYUYV {
						yy, u, v = data[pair+(x%2)*2], data[pair+1], data[pair+3]
					} else {
						yy, u, v = data[pair+1+(x%2)*2], data[pair], data[pair+2]
					}
				}
				lum := d.y[yy]
				r = clipPixel(lum + d.r[v])
				g = clipPixel(lum + d.gu[u] + d.gv[v])
				b = clipPixel(lum + d.b[u])
			}
			out.Pix[target], out.Pix[target+1], out.Pix[target+2], out.Pix[target+3] = r, g, b, 255
		}
	}
	return out, nil
}
