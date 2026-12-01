package directshow

import (
	"context"
	"fmt"

	"github.com/linkdata/autopaws/internal/ffmpegmedia"
	"github.com/linkdata/autopaws/v4l2"
)

type Video = ffmpegmedia.Video

func OpenVideo(ctx context.Context, path string, options v4l2.Options) (*Video, error) {
	if (options.Width == 0) != (options.Height == 0) {
		return nil, v4l2.ErrOptions
	}
	if err := validateSelector(path); err != nil {
		return nil, err
	}
	devices, err := Discover(ctx)
	if err != nil {
		return nil, err
	}
	device, err := selectDevice(devices, path, false)
	if err != nil {
		return nil, err
	}
	mode, err := ffmpegmedia.SelectVideoMode(ctx, "dshow", inputArguments(device), options.Width, options.Height)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-hide_banner", "-loglevel", "error", "-f", "dshow",
		"-video_size", fmt.Sprintf("%dx%d", mode.Width, mode.Height), "-framerate", mode.FrameRate,
	}
	if mode.PixelFormat != "" {
		args = append(args, "-pixel_format", mode.PixelFormat)
	} else {
		args = append(args, "-vcodec", "mjpeg")
	}
	return ffmpegmedia.OpenVideo(ctx, append(args, inputArguments(device)...))
}
