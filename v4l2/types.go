// Package v4l2 defines video frame types and Linux V4L2 capture.
//
// FFmpeg capture on macOS and Windows shares these frame types.
package v4l2

import (
	"errors"
	"image"
	"math"
)

var (
	ErrClosed            = errors.New("v4l2: device closed")
	ErrOptions           = errors.New("v4l2: invalid capture options")
	ErrNotCapture        = errors.New("v4l2: not a streaming video capture device")
	ErrUnsupportedFormat = errors.New("v4l2: supported capture pixel format unavailable")
	ErrInvalidBuffer     = errors.New("v4l2: invalid buffer descriptor")
	ErrTimestamp         = errors.New("v4l2: invalid capture timestamp")
	ErrDisconnected      = errors.New("v4l2: device disconnected")
)

const (
	// MaxImageBytes bounds one encoded JPEG payload.
	MaxImageBytes = 32 << 20
	// MaxImagePixels bounds one decoded image, including raw capture pixels.
	MaxImagePixels = 64 << 20
)

// Options requests a capture size. Both dimensions zero select the highest
// advertised resolution; otherwise both must be positive. The driver may adjust
// them; Format reports what it accepted. Frame rate remains driver-selected;
// this package does not issue S_PARM or enumerate intervals.
type Options struct{ Width, Height uint32 }

// Format is the single-planar format returned by S_FMT.
type Format struct {
	Width, Height           uint32
	FourCC                  uint32
	BytesPerLine, SizeImage uint32
}

// PixelFormat is one ENUM_FMT result, in driver preference order.
type PixelFormat struct {
	FourCC      uint32
	Description string
	Flags       uint32
}

// Timestamp stores a frame's source time as seconds and microseconds.
//
// Consult [Frame.Flags] before interpreting the clock domain or capture instant.
// Unknown timestamps may use wall-clock or monotonic time. FFmpeg sources
// estimate pipe-read time using the host monotonic clock.
type Timestamp struct{ Seconds, Microseconds int64 }

// Nanoseconds converts a valid nonnegative timeval without overflow. Check the
// frame's TimestampMask first before comparing it to another clock's reading.
func (timestamp Timestamp) Nanoseconds() (int64, error) {
	if timestamp.Seconds < 0 || timestamp.Microseconds < 0 || timestamp.Microseconds >= 1_000_000 ||
		timestamp.Seconds > (math.MaxInt64-timestamp.Microseconds*1_000)/1_000_000_000 {
		return 0, ErrTimestamp
	}
	return timestamp.Seconds*1_000_000_000 + timestamp.Microseconds*1_000, nil
}

// Timestamp flag masks preserve the Linux clock domain and capture instant.
// UNKNOWN must not be interpreted as CLOCK_MONOTONIC. COPY is a copied timestamp,
// rather than a promise that this source generated a monotonic capture time.
const (
	TimestampMask            uint32 = 0x0000e000
	TimestampUnknown         uint32 = 0x00000000
	TimestampMonotonic       uint32 = 0x00002000
	TimestampCopy            uint32 = 0x00004000
	TimestampSourceMask      uint32 = 0x00070000
	TimestampEndOfFrame      uint32 = 0x00000000
	TimestampStartOfExposure uint32 = 0x00010000
)

// Frame owns its payload independently of MMAP buffers, subsequent reads and Close.
// Data contains encoded JPEG. Image contains immutable decoded pixels;
// when Image is non-nil, Data is nil and its bounds start at (0,0).
// No consumer may modify either payload.
// Linux Flags and Sequence retain the driver's full values. FFmpeg-backed
// sources synthesize sequence/timing and set TimestampEstimated.
// ERROR-flagged, zero-byte and incomplete raw buffers are requeued and skipped.
type Frame struct {
	Data      []byte
	Image     image.Image
	Timestamp Timestamp
	Flags     uint32
	Sequence  uint32
}

// TimestampEstimated marks host receipt estimates from FFmpeg sources.
const TimestampEstimated uint32 = 0x80000000

// Pixel format identifiers preserve the negotiated source format.
const (
	PixFmtMJPEG = 'M' | 'J'<<8 | 'P'<<16 | 'G'<<24
	PixFmtRGB24 = 'R' | 'G'<<8 | 'B'<<16 | '3'<<24
	PixFmtBGR24 = 'B' | 'G'<<8 | 'R'<<16 | '3'<<24
	PixFmtYUYV  = 'Y' | 'U'<<8 | 'Y'<<16 | 'V'<<24
	PixFmtUYVY  = 'U' | 'Y'<<8 | 'V'<<16 | 'Y'<<24
	PixFmtNV12  = 'N' | 'V'<<8 | '1'<<16 | '2'<<24
)
