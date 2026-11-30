//go:build (linux || darwin || windows) && (amd64 || arm64)

package api

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"testing"

	"github.com/linkdata/autopaws/apiclient"
	"github.com/linkdata/autopaws/capture"
	"github.com/linkdata/autopaws/hid"
	"github.com/linkdata/autopaws/v4l2"
)

type screenSizeCaptureSource struct {
	*metadataCaptureSource
	width, height uint32
}

func (source *screenSizeCaptureSource) Format() v4l2.Format {
	return v4l2.Format{Width: source.width, Height: source.height, FourCC: v4l2.PixFmtMJPEG}
}

func screenSizeFrame(t *testing.T, width, height int) ([]byte, <-chan v4l2.Frame) {
	t.Helper()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	frames := make(chan v4l2.Frame, 1)
	frames <- v4l2.Frame{Data: encoded.Bytes(), Timestamp: v4l2.Timestamp{Microseconds: 1}, Flags: v4l2.TimestampMonotonic}
	return encoded.Bytes(), frames
}

func TestScreenDimensionsFollowNegotiatedCapture(t *testing.T) {
	for _, test := range []struct {
		name                      string
		width, height             int
		firstWidth, firstHeight   int
		secondWidth, secondHeight int
	}{
		{"automatic", 0, 0, 5, 3, 7, 4},
		{"explicit width", 1280, 0, 1280, 3, 1280, 4},
		{"explicit height", 0, 720, 5, 720, 7, 720},
		{"explicit dimensions", 1280, 720, 1280, 720, 1280, 720},
	} {
		for _, change := range []struct {
			method string
			params any
		}{
			{"set_capture_resolution", map[string]int{"width": 1280, "height": 720}},
			{"set_capture_device", map[string]string{"device": "replacement"}},
		} {
			t.Run(test.name+"/"+change.method, func(t *testing.T) {
				firstJPEG, firstFrames := screenSizeFrame(t, 5, 3)
				secondJPEG, secondFrames := screenSizeFrame(t, 7, 4)
				manager, err := capture.New(capture.Options{
					Device: "test-capture", Width: 1920, Height: 1080,
					MonotonicNow: func() (int64, error) { return 1, nil },
					OpenSource: func(_ context.Context, device string, options v4l2.Options) (capture.Source, error) {
						if device == "test-capture" && options.Width == 1920 && options.Height == 1080 {
							return &metadataCaptureSource{frames: firstFrames}, nil
						}
						return &screenSizeCaptureSource{metadataCaptureSource: &metadataCaptureSource{frames: secondFrames}, width: 7, height: 4}, nil
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := manager.Close(); err != nil {
						t.Error(err)
					}
				})
				server, controller, _ := bareServer(t, Options{Capture: manager, ScreenWidth: test.width, ScreenHeight: test.height})
				server.mouse, err = hid.NewMouse(controller, hid.MouseOptions{Width: test.width, Height: test.height})
				if err != nil {
					t.Fatal(err)
				}
				address, _ := serveForTest(t, server, controller)
				client := apiclient.New(address)
				checkInfo := func(width, height int) {
					t.Helper()
					var info struct {
						Config struct {
							Width  int `json:"screen_width"`
							Height int `json:"screen_height"`
						}
					}
					if err := client.Call(t.Context(), "get_device_info", nil, &info); err != nil {
						t.Fatal(err)
					}
					if info.Config.Width != width || info.Config.Height != height {
						t.Fatalf("device info screen = %dx%d; want %dx%d", info.Config.Width, info.Config.Height, width, height)
					}
				}
				checkCapture := func(width, height, targetWidth, targetHeight int, jpeg []byte) uint64 {
					t.Helper()
					var frame struct {
						JPEG            []byte `json:"jpeg_b64"`
						Width           int    `json:"width"`
						Height          int    `json:"height"`
						TargetWidth     int    `json:"target_width"`
						TargetHeight    int    `json:"target_height"`
						MappingRevision uint64 `json:"mapping_revision"`
						FrameSequence   uint64 `json:"frame_sequence"`
					}
					if err := client.Call(t.Context(), "capture_frame", nil, &frame); err != nil {
						t.Fatal(err)
					}
					if frame.Width != width || frame.Height != height || frame.TargetWidth != targetWidth || frame.TargetHeight != targetHeight || !bytes.Equal(frame.JPEG, jpeg) {
						t.Fatalf("capture frame = %+v; want image %dx%d, target %dx%d and unchanged JPEG", frame, width, height, targetWidth, targetHeight)
					}
					var mapping hid.MappingState
					if err := client.Call(t.Context(), "get_mouse_mapping", nil, &mapping); err != nil {
						t.Fatal(err)
					}
					if frame.MappingRevision != mapping.Revision || frame.FrameSequence == 0 || frame.FrameSequence != mapping.Capture.Sequence || mapping.Capture.Width != width || mapping.Capture.Height != height {
						t.Fatalf("capture frame and bound mapping disagree: %+v, %+v", frame, mapping)
					}
					return frame.MappingRevision
				}
				checkInfo(test.width, test.height)
				firstRevision := checkCapture(5, 3, test.firstWidth, test.firstHeight, firstJPEG)
				checkInfo(test.firstWidth, test.firstHeight)
				if err := client.Call(t.Context(), change.method, change.params, nil); err != nil {
					t.Fatal(err)
				}
				checkInfo(test.width, test.height)
				if revision := checkCapture(7, 4, test.secondWidth, test.secondHeight, secondJPEG); revision <= firstRevision {
					t.Fatalf("reconfigured capture revision = %d; want greater than %d", revision, firstRevision)
				}
				checkInfo(test.secondWidth, test.secondHeight)
			})
		}
	}
}
