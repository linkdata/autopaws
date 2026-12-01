// Package capture distributes native-resolution images from a shared source.
package capture

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"sync"

	"github.com/linkdata/autopaws/v4l2"
)

// Metadata describes a [Frame]'s geometry, source generation and timing.
//
// Crop is empty when no crop applies. TimestampNS uses the source's clock domain;
// TimestampFlags identifies that domain, the capture instant and timing estimates.
// Sequence is the per-open source counter and can reset on reopen; use
// DeliverySequence for delivery order across source reopens.
type Metadata struct {
	Width, Height            int
	Crop                     image.Rectangle
	Generation               uint64
	TimestampNS              int64
	TimestampFlags, Sequence uint32
	DeliverySequence         uint64 // Manager-wide order; survives idle source reopen.
}

// Snapshot contains a high-quality cropped JPEG, or the unchanged source JPEG.
// Bytes are read-only and may be shared with other users.
type Snapshot struct {
	JPEG          []byte
	Width, Height int
	Generation    uint64
	Sequence      uint64
	Metadata      Metadata
}

// Frame holds immutable bytes and metadata plus lazily cached decode and encode
// results. The shared producer transfers ownership of its source bytes here.
type Frame struct {
	metadata  Metadata
	jpeg      []byte
	decode    sync.Once
	image     image.Image
	decodeErr error
	encode    sync.Once
	snapshot  Snapshot
	encodeErr error
}

func (frame *Frame) Metadata() Metadata { return frame.metadata }

// JPEG returns read-only normalized source bytes, without applying Crop. Web
// viewers use Metadata to crop at presentation time without a server encode.
func (frame *Frame) JPEG() []byte { return frame.jpeg }

func (frame *Frame) decoded() (image.Image, error) {
	frame.decode.Do(func() {
		if frame.image == nil {
			frame.image, frame.decodeErr = jpeg.Decode(bytes.NewReader(frame.jpeg))
		}
	})
	return frame.image, frame.decodeErr
}

// Snapshot validates a full decode even on the passthrough path and caches the
// crop encode. A crop is encoded once per Frame,
// regardless of how many snapshot requests receive that frame.
func (frame *Frame) Snapshot() (Snapshot, error) {
	frame.encode.Do(func() {
		img, err := frame.decoded()
		if err != nil {
			frame.encodeErr = err
			return
		}
		result := Snapshot{JPEG: frame.jpeg, Width: frame.metadata.Width, Height: frame.metadata.Height, Generation: frame.metadata.Generation, Sequence: frame.metadata.DeliverySequence, Metadata: frame.metadata}
		if !frame.metadata.Crop.Empty() {
			crop := frame.metadata.Crop
			if !crop.In(img.Bounds()) {
				frame.encodeErr = fmt.Errorf("crop %v outside frame %v", crop, img.Bounds())
				return
			}
			// JPEG and raw capture use standard image types, all of which
			// implement SubImage without copying the decoded pixels.
			img = img.(interface {
				SubImage(image.Rectangle) image.Image
			}).SubImage(crop)
			encoded, err := encodeJPEG(img)
			if err != nil {
				frame.encodeErr = err
				return
			}
			result.JPEG, result.Width, result.Height = encoded, crop.Dx(), crop.Dy()
		}
		frame.snapshot = result
	})
	return frame.snapshot, frame.encodeErr
}

type processor struct {
	autocrop                  bool
	screenWidth, screenHeight int
	started                   bool
	frames                    uint64
	crop                      image.Rectangle
}

func newProcessor(autocrop bool, screenWidth, screenHeight int) *processor {
	return &processor{autocrop: autocrop, screenWidth: screenWidth, screenHeight: screenHeight}
}

// process takes ownership of raw. Full decoding happens during initial warmup,
// crop detection and snapshot acquisition, then is reused by Snapshot.
func (processor *processor) process(raw []byte, metadata Metadata, needSnapshot bool, pixels image.Image) (*Frame, error) {
	if len(raw) > v4l2.MaxImageBytes {
		return nil, fmt.Errorf("%w: capture image exceeds %d bytes", errInvalidCaptureImage, v4l2.MaxImageBytes)
	}
	normalized := NormalizeMJPEG(raw)
	if len(normalized) > v4l2.MaxImageBytes {
		return nil, fmt.Errorf("%w: normalized capture image exceeds %d bytes", errInvalidCaptureImage, v4l2.MaxImageBytes)
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(normalized))
	if err != nil {
		return nil, err
	}
	if metadata.Width <= 0 || metadata.Height <= 0 || config.Width != metadata.Width || config.Height != metadata.Height {
		return nil, fmt.Errorf("%w: image size %dx%d differs from capture size %dx%d", errInvalidCaptureImage, config.Width, config.Height, metadata.Width, metadata.Height)
	}
	if uint64(config.Width)*uint64(config.Height) > v4l2.MaxImagePixels {
		return nil, fmt.Errorf("%w: capture image exceeds %d pixels", errInvalidCaptureImage, v4l2.MaxImagePixels)
	}
	if pixels != nil && pixels.Bounds() != image.Rect(0, 0, config.Width, config.Height) {
		return nil, fmt.Errorf("%w: decoded pixel bounds do not match capture dimensions", errInvalidCaptureImage)
	}
	processor.frames++
	frame := &Frame{metadata: metadata, jpeg: normalized, image: pixels}
	detect := processor.autocrop && (!processor.started || processor.frames%30 == 0 || needSnapshot && processor.crop.Empty())
	if !processor.started || detect || needSnapshot {
		img, err := frame.decoded()
		if err != nil {
			return nil, err
		}
		if detect {
			processor.crop, _ = DetectCrop(img, processor.screenWidth, processor.screenHeight)
		}
	}
	processor.started = true
	frame.metadata.Crop = processor.crop
	return frame, nil
}

var errInvalidCaptureImage = errors.New("invalid capture image")

type imageBuffer struct{ bytes.Buffer }

func (buffer *imageBuffer) Write(data []byte) (int, error) {
	if len(data) > v4l2.MaxImageBytes-buffer.Len() {
		return 0, fmt.Errorf("capture image exceeds %d bytes", v4l2.MaxImageBytes)
	}
	return buffer.Buffer.Write(data)
}

func encodeJPEG(img image.Image) ([]byte, error) {
	bounds := img.Bounds()
	if bounds.Empty() || uint64(bounds.Dx())*uint64(bounds.Dy()) > v4l2.MaxImagePixels {
		return nil, fmt.Errorf("invalid capture image bounds %v", bounds)
	}
	var buffer imageBuffer
	if err := jpeg.Encode(&buffer, img, &jpeg.Options{Quality: 98}); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
