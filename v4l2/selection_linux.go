//go:build linux && (amd64 || arm64)

package v4l2

import (
	"context"
	"errors"
	"fmt"
	"unsafe"
)

func sourceFormat(p pixFormat) Format {
	return Format{p.Width, p.Height, p.PixelFormat, p.BytesPerLine, p.SizeImage}
}

func sourceDecoder(p pixFormat) (*pixelDecoder, error) {
	if p.Width == 0 || p.Height == 0 {
		return nil, ErrOptions
	}
	return newPixelDecoder(sourceFormat(p), pixelColor{p.Colorspace, p.YcbcrEnc, p.Quantization, p.XferFunc}, p.Field)
}

// negotiate compares accepted sizes, rather than assuming S_FMT honors a size.
// Pixel area wins over compression/frame rate; explicit exact sizes win first.
// The driver selects a valid frame interval for the chosen native format.
func (device *Device) negotiate(ctx context.Context, options Options) (pixFormat, *pixelDecoder, error) {
	var best pixFormat
	attempts := 0
	var decoder *pixelDecoder
	var causes []error
	found := false
	explicit := options.Width != 0
	better := func(p pixFormat) bool {
		if !found {
			return true
		}
		if explicit {
			exact := p.Width == options.Width && p.Height == options.Height
			previous := best.Width == options.Width && best.Height == options.Height
			if exact != previous {
				return exact
			}
		}
		area, previous := uint64(p.Width)*uint64(p.Height), uint64(best.Width)*uint64(best.Height)
		return area > previous || area == previous && pixelQuality(p.PixelFormat) < pixelQuality(best.PixelFormat)
	}
	for _, candidate := range device.formats {
		if pixelQuality(candidate.FourCC) < 0 {
			continue
		}
		size := options
		if !explicit {
			var err error
			size, err = device.highestResolution(ctx, candidate.FourCC)
			if err != nil {
				causes = append(causes, err)
				continue
			}
		}
		selected := format{Type: bufTypeVideoCapture, Pix: pixFormat{Width: size.Width, Height: size.Height, PixelFormat: candidate.FourCC, Field: fieldNone, Priv: pixFormatPrivMagic}}
		attempts++
		if err := device.control(ctx, vidiocSFmt, unsafe.Pointer(&selected)); err != nil {
			causes = append(causes, fmt.Errorf("S_FMT: %w", err))
			continue
		}
		last := selected.Pix
		pixels, err := sourceDecoder(last)
		if err != nil {
			causes = append(causes, err)
			continue
		}
		if better(last) {
			best, decoder, found = last, pixels, true
		}
	}
	if err := ctx.Err(); err != nil {
		return pixFormat{}, nil, err
	}
	if !found {
		return pixFormat{}, nil, errors.Join(append([]error{ErrUnsupportedFormat}, causes...)...)
	}
	if attempts > 1 {
		selected := format{Type: bufTypeVideoCapture, Pix: best}
		if err := device.control(ctx, vidiocSFmt, unsafe.Pointer(&selected)); err != nil {
			return pixFormat{}, nil, fmt.Errorf("S_FMT selected mode: %w", err)
		}
		if selected.Pix != best {
			return pixFormat{}, nil, fmt.Errorf("selected format changed during negotiation: %w", ErrUnsupportedFormat)
		}
	}
	return best, decoder, nil
}
