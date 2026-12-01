//go:build linux && (amd64 || arm64)

package v4l2

import (
	"context"
	"errors"
	"image/color"
	"syscall"
	"testing"
	"unsafe"
)

func rawMode(w, h, fourcc uint32) pixFormat {
	stride := w * 3
	if fourcc == PixFmtYUYV || fourcc == PixFmtUYVY {
		stride = w * 2
	}
	rows := h
	if fourcc == PixFmtNV12 {
		stride = w
		rows = h + h/2
	}
	if fourcc == PixFmtMJPEG {
		stride = 0
		rows = 0
	}
	return pixFormat{Width: w, Height: h, PixelFormat: fourcc, Field: fieldNone, BytesPerLine: stride, SizeImage: max(1, stride*rows), Colorspace: colorSRGB}
}

func TestRawSelectionPreservesResolutionAndExplicitSize(t *testing.T) {
	for _, q := range []struct {
		name    string
		options Options
		modes   []pixFormat
		want    uint32
	}{
		{"raw at native", Options{}, []pixFormat{rawMode(2560, 1440, PixFmtMJPEG), rawMode(2560, 1440, PixFmtYUYV)}, PixFmtYUYV},
		{"do not reduce native for raw", Options{}, []pixFormat{rawMode(2560, 1440, PixFmtMJPEG), rawMode(1920, 1080, PixFmtRGB24)}, PixFmtMJPEG},
		{"compare adjusted dimensions", Options{}, []pixFormat{rawMode(1920, 1080, PixFmtRGB24), rawMode(2560, 1440, PixFmtMJPEG)}, PixFmtMJPEG},
		{"prefer RGB to subsampling", Options{}, []pixFormat{rawMode(2560, 1440, PixFmtNV12), rawMode(2560, 1440, PixFmtRGB24), rawMode(2560, 1440, PixFmtYUYV)}, PixFmtRGB24},
		{"explicit size outranks adjusted larger", Options{1920, 1080}, []pixFormat{rawMode(1920, 1080, PixFmtYUYV), rawMode(2560, 1440, PixFmtMJPEG)}, PixFmtYUYV},
	} {
		t.Run(q.name, func(t *testing.T) {
			modes := map[uint32]pixFormat{}
			d := &Device{raw: &fakeRaw{}}
			for _, m := range q.modes {
				d.formats = append(d.formats, PixelFormat{FourCC: m.PixelFormat})
				modes[m.PixelFormat] = m
			}
			var current pixFormat
			d.ops.ioctl = func(_ uintptr, request uintptr, p unsafe.Pointer) error {
				switch request {
				case vidiocEnumFrameSizes:
					s := (*frameSizeEnum)(p)
					if s.Index != 0 {
						return syscall.EINVAL
					}
					m := modes[s.PixelFormat]
					s.Type = frameSizeDiscrete
					s.Size = [6]uint32{m.Width, m.Height}
					if q.name == "compare adjusted dimensions" && m.PixelFormat == PixFmtRGB24 {
						s.Size = [6]uint32{3840, 2160}
					}
					return nil
				case vidiocSFmt:
					f := (*format)(p)
					current = modes[f.Pix.PixelFormat]
					f.Pix = current
					return nil
				default:
					t.Fatalf("unexpected ioctl %#x", request)
					return nil
				}
			}
			got, _, err := d.negotiate(context.Background(), q.options)
			if err != nil {
				t.Fatal(err)
			}
			if got.PixelFormat != q.want || current != got {
				t.Fatalf("chosen=%+v active=%+v wantfourcc%#x", got, current, q.want)
			}
		})
	}
}

func TestRawSelectionFallsBackWithoutGuessingColor(t *testing.T) {
	d := &Device{raw: &fakeRaw{}, formats: []PixelFormat{{FourCC: PixFmtMJPEG}, {FourCC: PixFmtYUYV}}}
	d.ops.ioctl = func(_ uintptr, request uintptr, p unsafe.Pointer) error {
		if request != vidiocSFmt {
			t.Fatal("unexpected ioctl")
		}
		f := (*format)(p)
		f.Pix = rawMode(2560, 1440, f.Pix.PixelFormat)
		if f.Pix.PixelFormat == PixFmtYUYV {
			f.Pix.YcbcrEnc = 6
		}
		return nil
	}
	got, decoder, err := d.negotiate(context.Background(), Options{2560, 1440})
	if err != nil || got.PixelFormat != PixFmtMJPEG || decoder != nil {
		t.Fatalf("fallback=%+v,%v,%v", got, decoder, err)
	}
}

func openRawFake(t *testing.T) (*Device, *fakeCapture) {
	t.Helper()
	f, ops := fakeOperations()
	f.formats = []uint32{PixFmtRGB24}
	f.actual = rawMode(2, 1, PixFmtRGB24)
	f.actual.BytesPerLine, f.actual.SizeImage = 8, 8
	ops.ioctl = func(fd uintptr, request uintptr, p unsafe.Pointer) error {
		if request == vidiocSFmt {
			f.event("S_FMT")
			(*format)(p).Pix = f.actual
			return nil
		}
		return f.ioctl(fd, request, p)
	}
	d, err := open(context.Background(), "/fake/video", Options{2, 1}, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d, f
}

func TestRawFrameOwnsPixelsBeforeRequeueAndClose(t *testing.T) {
	d, f := openRawFake(t)
	copy(f.mapped[0], []byte{255, 0, 0, 0, 255, 0, 99, 99})
	f.descriptors = []buffer{frameDescriptor(0, 6)}
	f.after = func(request uintptr, _ unsafe.Pointer) error {
		if request == vidiocQbuf {
			clear(f.mapped[0])
		}
		return nil
	}
	frame, err := d.ReadFrame(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if frame.Data != nil || frame.Image == nil || frame.Sequence != 77 || frame.Timestamp != (Timestamp{123, 456}) {
		t.Fatalf("bad raw frame:%+v", frame)
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	if got := color.RGBAModel.Convert(frame.Image.At(0, 0)); got != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("red pixel changed afterQBUF/Close:%v", got)
	}
	if got := color.RGBAModel.Convert(frame.Image.At(1, 0)); got != (color.RGBA{0, 255, 0, 255}) {
		t.Fatalf("green pixel changed:%v", got)
	}
}

func TestRawFrameErrorsStillRequeue(t *testing.T) {
	for _, q := range []struct {
		name string
		used uint32
	}{{"shortqueuefailure", 5}, {"queuefailure", 6}} {
		t.Run(q.name, func(t *testing.T) {
			d, f := openRawFake(t)
			f.descriptors = []buffer{frameDescriptor(0, q.used)}
			f.fail = "QBUF0"
			before, _, _ := f.snapshot()
			frame, err := d.ReadFrame(context.Background())
			after, _, _ := f.snapshot()
			if !errors.Is(err, f.failure) || frame.Data != nil || frame.Image != nil {
				t.Fatalf("frame=%+v err=%v", frame, err)
			}
			if countEvent(after, "QBUF0") != countEvent(before, "QBUF0")+1 {
				t.Fatal("raw error did not return owned buffer")
			}
		})
	}
}

func TestRawShortFrameSkippedWithoutLosingStream(t *testing.T) {
	d, f := openRawFake(t)
	copy(f.mapped[1], []byte{255, 0, 0, 0, 255, 0, 99, 99})
	short, valid := frameDescriptor(0, 5), frameDescriptor(1, 6)
	short.Sequence, valid.Sequence = 76, 78
	f.descriptors = []buffer{short, valid}
	f.after = func(request uintptr, p unsafe.Pointer) error {
		if request == vidiocQbuf {
			clear(f.mapped[(*buffer)(p).Index])
		}
		return nil
	}
	before, _, _ := f.snapshot()
	frame, err := d.ReadFrame(context.Background())
	after, _, _ := f.snapshot()
	if err != nil || d.readErr != nil || frame.Data != nil || frame.Image == nil || frame.Sequence != 78 {
		t.Fatalf("valid frame lost after short payload:frame=%+v err=%v terminal=%v", frame, err, d.readErr)
	}
	if countEvent(after, "DQBUF") != countEvent(before, "DQBUF")+2 || countEvent(after, "QBUF0") != countEvent(before, "QBUF0")+1 || countEvent(after, "QBUF1") != countEvent(before, "QBUF1")+1 {
		t.Fatal("short and valid buffers were not both dequeued/requeued")
	}
	if got := color.RGBAModel.Convert(frame.Image.At(0, 0)); got != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("valid pixels changed after requeue:%v", got)
	}
	if got := color.RGBAModel.Convert(frame.Image.At(1, 0)); got != (color.RGBA{0, 255, 0, 255}) {
		t.Fatalf("valid second pixel changed:%v", got)
	}
}

func TestRawShortFrameCancellationPreservesStream(t *testing.T) {
	d, f := openRawFake(t)
	f.descriptors = []buffer{frameDescriptor(0, 5)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.after = func(request uintptr, _ unsafe.Pointer) error {
		if request == vidiocQbuf {
			cancel()
		}
		return nil
	}
	before, _, _ := f.snapshot()
	frame, err := d.ReadFrame(ctx)
	after, _, _ := f.snapshot()
	if !errors.Is(err, context.Canceled) || d.readErr != nil || frame.Image != nil || frame.Data != nil {
		t.Fatalf("cancel after short frame:frame=%+v err=%v terminal=%v", frame, err, d.readErr)
	}
	if countEvent(after, "QBUF0") != countEvent(before, "QBUF0")+1 {
		t.Fatal("cancelled short frame was not returned")
	}
	f.after = nil
	f.descriptors = []buffer{frameDescriptor(0, 6)}
	if frame, err = d.ReadFrame(context.Background()); err != nil || frame.Image == nil {
		t.Fatalf("stream unusable after cancellation:frame=%+v err=%v", frame, err)
	}
}

func TestRawDescriptorCorruptionRemainsTerminal(t *testing.T) {
	for _, q := range []struct {
		name       string
		descriptor buffer
		requeues   int
	}{{"oversize", frameDescriptor(0, 9), 1}, {"badindex", frameDescriptor(99, 6), 0}} {
		t.Run(q.name, func(t *testing.T) {
			d, f := openRawFake(t)
			f.descriptors = []buffer{q.descriptor}
			before, _, _ := f.snapshot()
			if frame, err := d.ReadFrame(context.Background()); !errors.Is(err, ErrInvalidBuffer) || frame.Data != nil || frame.Image != nil {
				t.Fatalf("bad descriptor accepted:frame=%+v err=%v", frame, err)
			}
			after, _, _ := f.snapshot()
			if d.readErr == nil || countEvent(after, "QBUF0") != countEvent(before, "QBUF0")+q.requeues {
				t.Fatal("descriptor corruption lost terminal/ownership behavior")
			}
			if _, err := d.ReadFrame(context.Background()); !errors.Is(err, ErrInvalidBuffer) {
				t.Fatalf("terminal cause lost:%v", err)
			}
			last, _, _ := f.snapshot()
			if countEvent(last, "DQBUF") != countEvent(after, "DQBUF") {
				t.Fatal("terminal stream dequeued again")
			}
		})
	}
}

func TestRawSelectionRestoresBestAfterFailedAttempt(t *testing.T) {
	d := &Device{raw: &fakeRaw{}, formats: []PixelFormat{{FourCC: PixFmtRGB24}, {FourCC: PixFmtMJPEG}}}
	var active pixFormat
	d.ops.ioctl = func(_ uintptr, request uintptr, p unsafe.Pointer) error {
		if request != vidiocSFmt {
			t.Fatal("unexpected ioctl")
		}
		f := (*format)(p)
		if f.Pix.PixelFormat == PixFmtMJPEG {
			active = rawMode(640, 480, PixFmtMJPEG)
			return syscall.EINVAL
		}
		active = rawMode(1920, 1080, PixFmtRGB24)
		f.Pix = active
		return nil
	}
	got, _, err := d.negotiate(context.Background(), Options{1920, 1080})
	if err != nil || active != got || got.PixelFormat != PixFmtRGB24 {
		t.Fatalf("best mode was not restored:%+v active%+v err%v", got, active, err)
	}
}
