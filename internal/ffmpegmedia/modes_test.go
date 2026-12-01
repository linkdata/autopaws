package ffmpegmedia

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

func TestSelectVideoMode(t *testing.T) {
	for _, test := range []struct {
		name, backend, output string
		width, height         uint32
		want                  VideoMode
	}{
		{"avfoundation size before rate", "avfoundation", `1920x1080@[60.000240 60.000240]fps
2560x1440@[10.000000 10.000000]fps
2560x1440@[30.000030 30.000030]fps
800x600@[30.000030 30.000030]fps`, 0, 0, VideoMode{2560, 1440, "30.00003", ""}},
		{"avfoundation lower rate retains larger mode", "avfoundation", `1920x1080@[30.000000 30.000000]fps
3840x2160@[15.000000 15.000000]fps`, 0, 0, VideoMode{3840, 2160, "15", ""}},
		{"avfoundation continuous range requires its maximum", "avfoundation", `2560x1440@[1.000000 60.000000]fps`, 0, 0, VideoMode{2560, 1440, "60", ""}},
		{"avfoundation explicit size retains supported low rate", "avfoundation", `1920x1080@[30.000000 30.000000]fps
2560x1440@[10.000000 10.000000]fps`, 2560, 1440, VideoMode{2560, 1440, "10", ""}},
		{"directshow largest RGB size", "dshow", `pixel_format=bgr24 min s=3840x2160 fps=10 max s=3840x2160 fps=30
vcodec=mjpeg min s=1920x1080 fps=10 max s=1920x1080 fps=60
vcodec=mjpeg min s=1280x720 fps=10 max s=2560x1440 fps=30`, 0, 0, VideoMode{3840, 2160, "30", "bgr24"}},
		{"directshow native size before raw format", "dshow", `pixel_format=bgr24 min s=1920x1080 fps=30 max s=1920x1080 fps=30
vcodec=mjpeg min s=3840x2160 fps=1 max s=3840x2160 fps=15`, 0, 0, VideoMode{3840, 2160, "15", ""}},
		{"directshow raw before frame rate", "dshow", `vcodec=mjpeg min s=2560x1440 fps=30 max s=2560x1440 fps=60
pixel_format=bgr24 min s=2560x1440 fps=5 max s=2560x1440 fps=5`, 0, 0, VideoMode{2560, 1440, "5", "bgr24"}},
		{"directshow RGB before subsampled raw", "dshow", `pixel_format=yuyv422 min s=2560x1440 fps=30 max s=2560x1440 fps=30
pixel_format=bgr24 min s=2560x1440 fps=10 max s=2560x1440 fps=10
pixel_format=nv12 min s=2560x1440 fps=30 max s=2560x1440 fps=60`, 0, 0, VideoMode{2560, 1440, "10", "bgr24"}},
		{"directshow MJPEG before low bit RGB", "dshow", `pixel_format=rgb565le min s=1920x1080 fps=30 max s=1920x1080 fps=30
pixel_format=rgb555le min s=1920x1080 fps=30 max s=1920x1080 fps=30
pixel_format=rgb444le min s=1920x1080 fps=30 max s=1920x1080 fps=30
vcodec=mjpeg min s=1920x1080 fps=15 max s=1920x1080 fps=15`, 0, 0, VideoMode{1920, 1080, "15", ""}},
		{"directshow full color before monochrome indexed or mosaic input", "dshow", `pixel_format=gray8 min s=1920x1080 fps=30 max s=1920x1080 fps=30
pixel_format=monob min s=1920x1080 fps=30 max s=1920x1080 fps=30
pixel_format=pal8 min s=1920x1080 fps=30 max s=1920x1080 fps=30
pixel_format=bayer_rggb8 min s=1920x1080 fps=30 max s=1920x1080 fps=30
vcodec=mjpeg min s=1920x1080 fps=15 max s=1920x1080 fps=15`, 0, 0, VideoMode{1920, 1080, "15", ""}},
		{"directshow lower precision RGB remains available alone", "dshow", `pixel_format=rgb565le min s=1920x1080 fps=15 max s=1920x1080 fps=15`, 0, 0, VideoMode{1920, 1080, "15", "rgb565le"}},
		{"directshow unverified YUV cannot displace MJPEG", "dshow", `pixel_format=yuyv422 min s=3840x2160 fps=30 max s=3840x2160 fps=30
pixel_format=nv12 min s=3840x2160 fps=30 max s=3840x2160 fps=30
vcodec=mjpeg min s=2560x1440 fps=15 max s=2560x1440 fps=15`, 0, 0, VideoMode{2560, 1440, "15", ""}},
		{"directshow high minimum", "dshow", `vcodec=mjpeg min s=640x480 fps=60 max s=640x480 fps=1.2e+02`, 0, 0, VideoMode{640, 480, "60", ""}},
		{"directshow explicit size selects raw range and rate", "dshow", `vcodec=mjpeg min s=1920x1080 fps=30 max s=1920x1080 fps=30
pixel_format=bgr24 min s=1280x720 fps=1 max s=2560x1440 fps=5`, 1920, 1080, VideoMode{1920, 1080, "5", "bgr24"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := selectVideoMode(test.backend, test.output, test.width, test.height)
			if !ok || got != test.want {
				t.Fatalf("mode = %+v, %t; want %+v", got, ok, test.want)
			}
		})
	}
}

func TestSelectVideoModeRejectsInvalidListingsAndUnavailableSizes(t *testing.T) {
	for _, test := range []struct {
		backend, output string
		width, height   uint32
	}{
		{"avfoundation", "camera permission denied", 0, 0},
		{"avfoundation", "0x1080@[30.000000 30.000000]fps", 0, 0},
		{"avfoundation", "4294967296x1080@[30.000000 30.000000]fps", 0, 0},
		{"avfoundation", "1920x1080@[0.000000 0.000000]fps", 0, 0},
		{"avfoundation", "1920x1080@[60.000000 30.000000]fps", 0, 0},
		{"avfoundation", "1920x1080@[30.000000 NaN]fps", 0, 0},
		{"avfoundation", "1920x1080@[30.000000 +Inf]fps", 0, 0},
		{"avfoundation", "1920x1080@[30.000000 30.000000]fps", 2560, 1440},
		{"dshow", "vcodec=mjpeg min s=1920x1080 fps=60 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "vcodec=mjpeg min s=1920x1080 fps=0 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "vcodec=mjpeg min s=1920x1080 fps=1 max s=1920x1080 fps=1e999", 0, 0},
		{"dshow", "pixel_format=yuyv422 min s=1920x1080 fps=1 max s=1280x720 fps=30", 0, 0},
		{"dshow", "pixel_format=yuyv422 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "pixel_format=uyvy422 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "pixel_format=nv12 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "pixel_format=yuv444p min s=1920x1080 fps=1 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "pixel_format=gray8 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "vcodec=h264 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 0, 0},
		{"dshow", "pixel_format=yuyv422 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 2560, 1440},
		{"dshow", "pixel_format=yuyv422 min s=1920x1080 fps=1 max s=1920x1080 fps=30", 640, 480},
	} {
		if got, ok := selectVideoMode(test.backend, test.output, test.width, test.height); ok {
			t.Errorf("accepted invalid %s listing %q or unavailable size %dx%d: %+v", test.backend, test.output, test.width, test.height, got)
		}
	}
}

func TestSelectVideoModeUnavailableOrCanceled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, backend := range []string{"avfoundation", "dshow"} {
		_, err := SelectVideoMode(t.Context(), backend, []string{"-i", "fixture"}, 0, 0)
		var commandErr *exec.Error
		if !errors.As(err, &commandErr) {
			t.Fatalf("missing FFmpeg (%s): %v", backend, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := SelectVideoMode(ctx, backend, nil, 0, 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled mode discovery (%s): %v", backend, err)
		}
	}
	if _, err := SelectVideoMode(t.Context(), "avfoundation", nil, 128, 0); err == nil {
		t.Fatal("accepted incomplete requested dimensions")
	}
}
