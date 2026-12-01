//go:build linux && (amd64 || arm64)

package v4l2

import (
	"context"
	"errors"
	"reflect"
	"syscall"
	"testing"
	"unsafe"
)

func TestAutomaticResolution(t *testing.T) {
	for _, test := range []struct {
		name  string
		sizes []frameSizeEnum
		want  Options
	}{
		{"discrete", []frameSizeEnum{
			{Type: frameSizeDiscrete, Size: [6]uint32{1920, 1080}},
			{Type: frameSizeDiscrete, Size: [6]uint32{2560, 1440}},
			{Type: frameSizeDiscrete, Size: [6]uint32{1280, 720}},
		}, Options{2560, 1440}},
		{"continuous", []frameSizeEnum{{Type: frameSizeContinuous, Size: [6]uint32{320, 2560, 1, 240, 1440, 1}}}, Options{2560, 1440}},
		{"stepwise", []frameSizeEnum{{Type: frameSizeStepwise, Size: [6]uint32{320, 2561, 16, 240, 1441, 8}}}, Options{2560, 1440}},
		{"area", []frameSizeEnum{
			{Type: frameSizeDiscrete, Size: [6]uint32{4000, 500}},
			{Type: frameSizeDiscrete, Size: [6]uint32{2560, 1440}},
		}, Options{2560, 1440}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake, ops := fakeOperations()
			var selected Options
			ops.ioctl = func(fd uintptr, request uintptr, pointer unsafe.Pointer) error {
				switch request {
				case vidiocEnumFrameSizes:
					size := (*frameSizeEnum)(pointer)
					if size.PixelFormat != PixFmtMJPEG {
						t.Fatal("enumerated a non-MJPEG format")
					}
					if int(size.Index) >= len(test.sizes) {
						return syscall.EINVAL
					}
					*size = test.sizes[size.Index]
					return nil
				case vidiocSFmt:
					format := (*format)(pointer)
					selected = Options{format.Pix.Width, format.Pix.Height}
					format.Pix = fake.actual
					return nil
				}
				return fake.ioctl(fd, request, pointer)
			}
			device, err := open(context.Background(), "/fake/video", Options{}, ops)
			if err != nil {
				t.Fatal(err)
			}
			defer device.Close()
			if selected != test.want {
				t.Fatalf("selected=%+v; want %+v", selected, test.want)
			}
			if got := device.Format(); got.Width != fake.actual.Width || got.Height != fake.actual.Height {
				t.Fatalf("actual negotiated size was hidden: %+v", got)
			}
		})
	}
}

func TestAutomaticResolutionRejectsMalformedOrUnavailableModes(t *testing.T) {
	injected := errors.New("enumeration failed")
	for _, test := range []struct {
		name string
		size frameSizeEnum
		err  error
	}{
		{name: "no modes", err: syscall.EINVAL},
		{name: "driver error", err: injected},
		{name: "zero", size: frameSizeEnum{Type: frameSizeDiscrete}},
		{name: "unknown type", size: frameSizeEnum{Type: 99}},
		{name: "zero step", size: frameSizeEnum{Type: frameSizeStepwise, Size: [6]uint32{320, 2560, 0, 240, 1440, 8}}},
		{name: "reversed range", size: frameSizeEnum{Type: frameSizeContinuous, Size: [6]uint32{2560, 320, 1, 240, 1440, 1}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			device := &Device{raw: &fakeRaw{}, ops: operations{ioctl: func(_ uintptr, request uintptr, pointer unsafe.Pointer) error {
				if request != vidiocEnumFrameSizes {
					t.Fatal("unexpected ioctl")
				}
				*(*frameSizeEnum)(pointer) = test.size
				return test.err
			}}}
			if got, err := device.highestResolution(context.Background(), PixFmtMJPEG); err == nil || !reflect.DeepEqual(got, Options{}) {
				t.Fatalf("invalid modes accepted: %+v, %v", got, err)
			} else if test.err != nil && !errors.Is(err, test.err) {
				t.Fatalf("driver cause lost: %v", err)
			}
		})
	}
}

func TestAutomaticResolutionBoundsNonterminatingDriver(t *testing.T) {
	calls := 0
	device := &Device{raw: &fakeRaw{}, ops: operations{ioctl: func(_ uintptr, request uintptr, pointer unsafe.Pointer) error {
		if request != vidiocEnumFrameSizes {
			t.Fatal("unexpected ioctl")
		}
		calls++
		if calls > 4096 {
			t.Fatal("frame-size enumeration exceeded its bound")
		}
		size := (*frameSizeEnum)(pointer)
		if size.Index != uint32(calls-1) || size.PixelFormat != PixFmtMJPEG {
			t.Fatalf("enumeration request = %+v", size)
		}
		*size = frameSizeEnum{Type: frameSizeDiscrete, Size: [6]uint32{1920, 1080}}
		return nil
	}}}
	got, err := device.highestResolution(t.Context(), PixFmtMJPEG)
	if !errors.Is(err, ErrUnsupportedFormat) || got != (Options{}) || calls != 4096 {
		t.Fatalf("nonterminating enumeration = %+v, %v; calls=%d", got, err, calls)
	}
}
