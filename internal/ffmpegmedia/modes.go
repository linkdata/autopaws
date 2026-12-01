package ffmpegmedia

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// VideoMode is one advertised size/rate and, when exposed, raw input format.
// PixelFormat is empty for DirectShow's MJPEG fallback and AVFoundation listings.
type VideoMode struct {
	Width, Height uint32
	FrameRate     string
	PixelFormat   string
}

var (
	avfoundationMode = regexp.MustCompile(`([0-9]+)x([0-9]+)@\[([0-9.]+) ([0-9.]+)\]fps`)
	directshowMode   = regexp.MustCompile(`(pixel_format|vcodec)=([a-zA-Z0-9_]+)\s+min s=([0-9]+)x([0-9]+) fps=([0-9.eE+-]+) max s=([0-9]+)x([0-9]+) fps=([0-9.eE+-]+)`)
)

// SelectVideoMode selects an advertised capture format, not HDMI input timing.
// Zero dimensions select the largest native size. Otherwise the requested size
// must fall within an advertised size range. Probing exits before streaming and
// normally fails by design.
func SelectVideoMode(ctx context.Context, backend string, inputArguments []string, width, height uint32) (VideoMode, error) {
	if (width == 0) != (height == 0) {
		return VideoMode{}, errors.New("ffmpeg: incomplete capture dimensions")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "info", "-f", backend}
	switch backend {
	case "avfoundation":
		// FFmpeg only lists AVFoundation modes after an unsupported request.
		args = append(args, "-video_size", "1x1", "-framerate", "30")
	case "dshow":
		args = append(args, "-list_options", "true")
	default:
		return VideoMode{}, fmt.Errorf("ffmpeg: unsupported mode probe %q", backend)
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, inputArguments...)...)
	ConfigureCommand(cmd)
	cmd.WaitDelay = time.Second
	var diagnostics Diagnostics
	cmd.Stderr = &diagnostics
	err := cmd.Run()
	if ctx.Err() != nil {
		return VideoMode{}, ctx.Err()
	}
	if !diagnostics.Truncated() {
		if mode, ok := selectVideoMode(backend, diagnostics.String(), width, height); ok {
			return mode, nil
		}
	}
	return VideoMode{}, fmt.Errorf("ffmpeg %s mode discovery: %w: %s", backend,
		errors.Join(errors.New("no complete supported capture mode matches requested dimensions"), err), diagnostics.String())
}

func selectVideoMode(backend, output string, requestedWidth, requestedHeight uint32) (best VideoMode, ok bool) {
	pattern := avfoundationMode
	if backend == "dshow" {
		pattern = directshowMode
	}
	var bestRate float64
	var bestQuality int
	for _, match := range pattern.FindAllStringSubmatch(output, -1) {
		width, height, minimum, maximum := match[1], match[2], match[3], match[4]
		minWidth, minHeight, pixelFormat := width, height, ""
		if backend == "dshow" {
			if match[1] == "vcodec" && match[2] != "mjpeg" {
				continue
			}
			if match[1] == "pixel_format" {
				pixelFormat = match[2]
			}
			minWidth, minHeight, minimum = match[3], match[4], match[5]
			width, height, maximum = match[6], match[7], match[8]
		}
		w, widthErr := strconv.ParseUint(width, 10, 32)
		h, heightErr := strconv.ParseUint(height, 10, 32)
		minW, minWidthErr := strconv.ParseUint(minWidth, 10, 32)
		minH, minHeightErr := strconv.ParseUint(minHeight, 10, 32)
		low, lowErr := strconv.ParseFloat(minimum, 64)
		high, highErr := strconv.ParseFloat(maximum, 64)
		if widthErr != nil || heightErr != nil || minWidthErr != nil || minHeightErr != nil || lowErr != nil || highErr != nil ||
			w == 0 || h == 0 || minW == 0 || minH == 0 || minW > w || minH > h ||
			low <= 0 || high < low || math.IsInf(high, 0) || math.IsNaN(high) {
			continue
		}
		if requestedWidth != 0 {
			if uint64(requestedWidth) < minW || uint64(requestedWidth) > w || uint64(requestedHeight) < minH || uint64(requestedHeight) > h {
				continue
			}
			w, h = uint64(requestedWidth), uint64(requestedHeight)
		}
		rate := high
		if backend == "dshow" {
			rate = max(low, min(30, high))
		}
		// AVFoundation's FFmpeg input matches each range's maximum rate only.
		// At equal size, preserve raw color detail before considering frame rate.
		quality, supported := pixelFormatQuality(pixelFormat)
		if !supported {
			continue
		}
		area, bestArea := w*h, uint64(best.Width)*uint64(best.Height)
		closerRate := math.Abs(rate-30) < math.Abs(bestRate-30) || math.Abs(rate-30) == math.Abs(bestRate-30) && rate < bestRate
		if !ok || area > bestArea || area == bestArea && (quality > bestQuality || quality == bestQuality && closerRate) {
			best = VideoMode{Width: uint32(w), Height: uint32(h), FrameRate: strconv.FormatFloat(rate, 'g', -1, 64), PixelFormat: pixelFormat}
			bestRate, bestQuality, ok = rate, quality, true
		}
	}
	return
}

func pixelFormatQuality(format string) (int, bool) {
	switch {
	case format == "": // MJPEG, or an AVFoundation list without pixel formats.
		return 0, true
	case format == "rgb24" || format == "bgr24" || format == "rgb0" || format == "bgr0" ||
		format == "0rgb" || format == "0bgr" || format == "rgba" || format == "bgra" ||
		format == "argb" || format == "abgr" || strings.HasPrefix(format, "gbr") ||
		strings.HasPrefix(format, "rgb48") || strings.HasPrefix(format, "bgr48") ||
		strings.HasPrefix(format, "rgba64") || strings.HasPrefix(format, "bgra64"):
		return 1, true
	case strings.HasPrefix(format, "rgb565") || strings.HasPrefix(format, "bgr565") ||
		strings.HasPrefix(format, "rgb555") || strings.HasPrefix(format, "bgr555") ||
		strings.HasPrefix(format, "rgb444") || strings.HasPrefix(format, "bgr444") ||
		format == "rgb8" || format == "bgr8" || strings.HasPrefix(format, "rgb4") || strings.HasPrefix(format, "bgr4"):
		return -1, true
	default:
		// DirectShow's mode listing does not establish a YUV matrix/range.
		// Do not choose an input that requires an unverified color conversion.
		return 0, false
	}
}
