//go:build (linux || darwin || windows) && (amd64 || arm64)

package ffmpegmedia

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAVFoundationRGBMetadata(t *testing.T) {
	for _, q := range []struct {
		name, log  string
		ready, bad bool
	}{
		{"requested only", "-pixel_format bgr0\n", false, false},
		{"device label is insufficient", "Camera Video: rawvideo, bgr0\n", false, false},
		{"partial stream line", "Stream #0:0: Video: rawvideo (BGRA), bgr0", false, false},
		{"verified RGB", "Stream #0:0: Video: rawvideo (BGRA), bgr0(pc), 2560x1440\n", true, false},
		{"output JPEG is insufficient", "Stream #0:0: Video: mjpeg, yuvj444p, 2560x1440\n", false, false},
		{"unverified YUV", "Stream #0:0: Video: rawvideo (UYVY), uyvy422, 2560x1440\n", false, false},
		{"unsupported request", "Selected pixel format (bgr0) is not supported by the input device.\n", false, true},
		{"fallback", "Overriding selected pixel format to use uyvy422 instead.\n", false, true},
	} {
		t.Run(q.name, func(t *testing.T) {
			ready, err := avfoundationRGB(q.log)
			if ready != q.ready || (err != nil) != q.bad {
				t.Fatalf("ready=%t error=%v", ready, err)
			}
		})
	}
}

func TestVideoAVFoundationStartupValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("AVFoundation mock launcher uses a POSIX shell")
	}
	for _, mode := range []string{"rgb", "fallback", "missing", "cancel", "exit"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			program := "#!/bin/sh\nexec '" + strings.ReplaceAll(os.Args[0], "'", "'\"'\"'") + "' -test.run=^TestAVFoundationHelperProcess$\n"
			if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(program), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("AUTOPAWS_AVF_HELPER", mode)
			t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
			started := filepath.Join(dir, "started")
			t.Setenv("AUTOPAWS_AVF_STARTED", started)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if mode == "missing" {
				ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
			}
			if mode == "cancel" {
				go func() {
					for ctx.Err() == nil {
						if _, err := os.Stat(started); err == nil {
							cancel()
							return
						}
						time.Sleep(time.Millisecond)
					}
				}()
			}
			source, err := openVideoCommand(ctx, []string{"-f", "avfoundation"})
			switch mode {
			case "rgb":
				if err != nil {
					t.Fatal(err)
				}
				if source.Format().Width != 8 || source.Format().Height != 6 {
					t.Fatalf("verified JPEG dimensions=%+v", source.Format())
				}
				_ = source.Close()
			case "fallback":
				if source != nil || err == nil || !strings.Contains(err.Error(), "did not provide requested bgr0") {
					t.Fatalf("unverified fallback escaped startup: source=%v error=%v", source, err)
				}
			case "missing":
				if source != nil || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("missing metadata escaped startup deadline: source=%v error=%v", source, err)
				}
			case "cancel":
				if source != nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled metadata wait escaped startup: source=%v error=%v", source, err)
				}
			case "exit":
				var exit *exec.ExitError
				if source != nil || !errors.As(err, &exit) || exit.ExitCode() != 2 || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "fixture camera permission denied") {
					t.Fatalf("early exit did not preserve process failure: source=%v error=%v", source, err)
				}
			}
		})
	}
}

func TestAVFoundationHelperProcess(t *testing.T) {
	mode := os.Getenv("AUTOPAWS_AVF_HELPER")
	if mode == "" {
		return
	}
	if mode == "exit" {
		fmt.Fprintln(os.Stderr, "fixture camera permission denied")
		os.Exit(2)
	}
	// Put a complete valid JPEG into stdout before stderr metadata arrives.
	// It must never be enough to admit a fallback/unknown-format stream.
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 8, 6)), nil); err != nil {
		os.Exit(2)
	}
	if _, err := os.Stdout.Write(videoPart(encoded.Bytes())); err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(os.Getenv("AUTOPAWS_AVF_STARTED"), nil, 0o600); err != nil {
		os.Exit(2)
	}
	switch mode {
	case "rgb":
		fmt.Fprintln(os.Stderr, "Stream #0:0: Video: rawvideo (BGRA), bgr0(pc), 8x6")
	case "fallback":
		fmt.Fprintln(os.Stderr, "Selected pixel format (bgr0) is not supported by the input device.")
		fmt.Fprintln(os.Stderr, "Overriding selected pixel format to use uyvy422 instead.")
		fmt.Fprintln(os.Stderr, "Stream #0:0: Video: rawvideo (UYVY), uyvy422, 8x6")
	}
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	os.Exit(0)
}
