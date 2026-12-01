//go:build linux && (amd64 || arm64)

package v4l2

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

func (device *Device) highestResolution(ctx context.Context, fourcc uint32) (Options, error) {
	var highest Options
	for index := uint32(0); index < 4096; index++ {
		size := frameSizeEnum{Index: index, PixelFormat: fourcc}
		if err := device.control(ctx, vidiocEnumFrameSizes, unsafe.Pointer(&size)); err != nil {
			if errors.Is(err, syscall.EINVAL) && ctx.Err() == nil && highest.Width != 0 {
				return highest, nil
			}
			return Options{}, fmt.Errorf("ENUM_FRAMESIZES: %w", err)
		}
		width, height := size.Size[0], size.Size[1]
		switch size.Type {
		case frameSizeDiscrete:
		case frameSizeContinuous, frameSizeStepwise:
			minWidth, maxWidth, stepWidth := size.Size[0], size.Size[1], size.Size[2]
			minHeight, maxHeight, stepHeight := size.Size[3], size.Size[4], size.Size[5]
			if minWidth == 0 || minHeight == 0 || maxWidth < minWidth || maxHeight < minHeight {
				return Options{}, fmt.Errorf("ENUM_FRAMESIZES invalid range: %w", ErrOptions)
			}
			width, height = maxWidth, maxHeight
			if size.Type == frameSizeStepwise {
				if stepWidth == 0 || stepHeight == 0 {
					return Options{}, fmt.Errorf("ENUM_FRAMESIZES zero step: %w", ErrOptions)
				}
				width -= (maxWidth - minWidth) % stepWidth
				height -= (maxHeight - minHeight) % stepHeight
			}
		default:
			return Options{}, fmt.Errorf("ENUM_FRAMESIZES unknown type %d: %w", size.Type, ErrOptions)
		}
		if width == 0 || height == 0 {
			return Options{}, fmt.Errorf("ENUM_FRAMESIZES zero dimensions: %w", ErrOptions)
		}
		if uint64(width)*uint64(height) > uint64(highest.Width)*uint64(highest.Height) {
			highest = Options{Width: width, Height: height}
		}
		if size.Type != frameSizeDiscrete {
			return highest, nil
		}
	}
	return Options{}, fmt.Errorf("ENUM_FRAMESIZES did not terminate: %w", ErrUnsupportedFormat)
}
