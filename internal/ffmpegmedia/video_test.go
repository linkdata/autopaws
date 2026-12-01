//go:build (linux || darwin || windows) && (amd64 || arm64)

package ffmpegmedia

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/linkdata/autopaws/v4l2"
)

func videoJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func videoPart(data []byte) []byte {
	part := fmt.Appendf(nil, "--%s\r\nContent-type: image/jpeg\r\nContent-length: %d\r\n\r\n", videoBoundary, len(data))
	part = append(part, data...)
	return append(part, '\r', '\n')
}

func TestVideoJPEGFraming(t *testing.T) {
	original := videoJPEG(t, 32, 24)
	data := bytes.Clone(original[:2])
	// JPEG application data can contain MIME boundaries and apparent JPEG
	// endings. Large segments must cross pipe refills without splitting frames.
	payload := bytes.Repeat([]byte{0x73}, 60000)
	copy(payload[100:], "\r\n--"+videoBoundary+"\r\n")
	copy(payload[200:], []byte{0xff, 0xd9, 0xff, 0xd8})
	for range 3 {
		data = append(data, 0xff, 0xef, byte((len(payload)+2)>>8), byte((len(payload)+2)&255))
		data = append(data, payload...)
	}
	data = append(data, original[2:]...)
	stream := append(videoPart(data), videoPart(data)...)
	stream = append(stream, []byte("--"+videoBoundary+"--\r\n")...)
	for name, input := range map[string]io.Reader{
		"buffered":          bytes.NewReader(stream),
		"single byte reads": iotest.OneByteReader(bytes.NewReader(stream)),
		"partial reads":     iotest.HalfReader(bytes.NewReader(stream)),
		"initial CRLF":      bytes.NewReader(append([]byte("\r\n"), stream...)),
		"FFmpeg final empty boundary": bytes.NewReader(bytes.Replace(stream,
			[]byte("--"+videoBoundary+"--\r\n"), []byte("--"+videoBoundary+"\r\n"), 1)),
	} {
		t.Run(name, func(t *testing.T) {
			reader := bufio.NewReader(input)
			for index := range 2 {
				got, err := readVideoPart(reader)
				if err != nil || !bytes.Equal(got, data) {
					t.Fatalf("frame %d: got %d bytes, want %d: %v", index, len(got), len(data), err)
				}
				if _, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
					t.Fatalf("invalid framed JPEG: %v", err)
				}
			}
			if _, err := readVideoPart(reader); !errors.Is(err, io.EOF) {
				t.Fatalf("trailing result %v", err)
			}
		})
	}
}

func TestVideoJPEGRejectsInvalidAndOversizedFrames(t *testing.T) {
	original := videoJPEG(t, 32, 24)
	part := videoPart(original)
	for _, test := range []struct {
		name string
		data []byte
	}{
		{"boundary", []byte("not a boundary\r\n")},
		{"oversized boundary", bytes.Repeat([]byte{'x'}, 5000)},
		{"oversized header", []byte("--" + videoBoundary + "\r\nX-Large: " + strings.Repeat("a", 5000) + "\r\n")},
		{"cumulative headers", []byte("--" + videoBoundary + "\r\n" + strings.Repeat("X-Other: value\r\n", 400))},
		{"malformed header", []byte("--" + videoBoundary + "\r\nno colon\r\n")},
		{"missing length", []byte("--" + videoBoundary + "\r\nContent-type: image/jpeg\r\n\r\n")},
		{"missing type", []byte("--" + videoBoundary + "\r\nContent-length: 4\r\n\r\n")},
		{"wrong type", bytes.Replace(part, []byte("image/jpeg"), []byte("image/other"), 1)},
		{"duplicate length", bytes.Replace(part, []byte("Content-length:"), []byte("Content-length: 4\r\nContent-length:"), 1)},
		{"duplicate type", bytes.Replace(part, []byte("Content-type:"), []byte("Content-type: image/jpeg\r\nContent-type:"), 1)},
		{"negative length", []byte("--" + videoBoundary + "\r\nContent-length: -1\r\n")},
		{"oversized length", fmt.Appendf(nil, "--%s\r\nContent-length: %d\r\n", videoBoundary, v4l2.MaxImageBytes+1)},
		{"truncated payload", part[:len(part)-20]},
		{"missing start", videoPart(original[2:])},
		{"missing end", videoPart(original[:len(original)-2])},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := readVideoPart(bufio.NewReader(bytes.NewReader(test.data))); err == nil {
				t.Fatal("accepted invalid JPEG part")
			}
		})
	}
}

func TestVideoJPEGValidatesDimensionsBeforePublication(t *testing.T) {
	for _, test := range []struct {
		name string
		data []byte
		want string
	}{
		{"invalid image", []byte{0xff, 0xd8, 0xff, 0xd9}, ""},
		{"oversized dimensions", func() []byte {
			data := videoJPEG(t, 32, 24)
			start := bytes.Index(data, []byte{0xff, 0xc0})
			if start < 0 {
				t.Fatal("fixture has no JPEG frame header")
			}
			binary.BigEndian.PutUint16(data[start+5:], 65535)
			binary.BigEndian.PutUint16(data[start+7:], 65535)
			return data
		}(), "oversized JPEG dimensions"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := &Video{frames: make(chan videoResult, 1)}
			ready := false
			err := source.run(bytes.NewReader(videoPart(test.data)), func() { ready = true })
			if err == nil || ready || len(source.frames) != 0 || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("invalid image published: ready=%v frames=%d error=%v", ready, len(source.frames), err)
			}
		})
	}
	first := videoPart(videoJPEG(t, 32, 24))
	stream := append(first, videoPart(videoJPEG(t, 33, 24))...)
	source := &Video{frames: make(chan videoResult, 1)}
	err := source.run(bytes.NewReader(stream), func() {})
	if err == nil || !strings.Contains(err.Error(), "dimensions changed") || len(source.frames) != 1 {
		t.Fatalf("changed dimensions accepted: frames=%d error=%v", len(source.frames), err)
	}
}

func ffmpegRequired(t *testing.T) {
	t.Helper()
	if os.Getenv("AUTOPAWS_FFMPEG_TEST") != "1" {
		t.Skip("set AUTOPAWS_FFMPEG_TEST=1 to run FFmpeg fixture tests")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg fixture test requires ffmpeg on PATH")
	}
}

func TestVideoFFmpegLifecycle(t *testing.T) {
	ffmpegRequired(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range 2 {
		source, err := OpenVideo(ctx, []string{
			"-hide_banner", "-loglevel", "error", "-re", "-f", "lavfi", "-i", "testsrc=size=128x96:rate=30",
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = source.Close() })
		format := source.Format()
		if format.Width != 128 || format.Height != 96 || format.FourCC != v4l2.PixFmtMJPEG {
			t.Fatalf("format = %+v", format)
		}
		frame, err := source.ReadFrame(ctx)
		if err != nil || frame.Sequence == 0 || len(frame.Data) == 0 || frame.Flags != v4l2.TimestampMonotonic|v4l2.TimestampEstimated {
			t.Fatalf("frame = %+v, %v", frame, err)
		}
		if _, err := jpeg.Decode(bytes.NewReader(frame.Data)); err != nil {
			t.Fatal(err)
		}
		closed := make(chan error, 1)
		go func() { closed <- source.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("Close did not join FFmpeg")
		}
	}
}

func TestVideoFFmpegPreservesResolutionAndChroma(t *testing.T) {
	ffmpegRequired(t)
	// Odd dimensions and saturated edges expose resizing or chroma subsampling.
	original := image.NewNRGBA(image.Rect(0, 0, 17, 11))
	for y := range original.Bounds().Dy() {
		for x := range original.Bounds().Dx() {
			original.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 47), G: uint8(y * 71), B: uint8((x + y) * 113), A: 255})
		}
	}
	var encoded bytes.Buffer
	fmt.Fprintf(&encoded, "P6\n%d %d\n255\n", original.Bounds().Dx(), original.Bounds().Dy())
	for y := range original.Bounds().Dy() {
		for x := range original.Bounds().Dx() {
			pixel := original.NRGBAAt(x, y)
			encoded.Write([]byte{pixel.R, pixel.G, pixel.B})
		}
	}
	path := filepath.Join(t.TempDir(), "source.ppm")
	if err := os.WriteFile(path, encoded.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	source, err := OpenVideo(ctx, []string{"-hide_banner", "-loglevel", "error", "-re", "-loop", "1", "-i", path})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	frame, err := source.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(frame.Data))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds() != original.Bounds() {
		t.Fatalf("output bounds %v, want %v", decoded.Bounds(), original.Bounds())
	}
	if ycbcr, ok := decoded.(*image.YCbCr); !ok || ycbcr.SubsampleRatio != image.YCbCrSubsampleRatio444 {
		t.Fatalf("JPEG must retain full chroma resolution: %T %v", decoded, decoded)
	}
	var errorSum int
	for y := range original.Bounds().Dy() {
		for x := range original.Bounds().Dx() {
			got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			want := original.NRGBAAt(x, y)
			for _, delta := range []int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B)} {
				errorSum += max(delta, -delta)
			}
		}
	}
	meanError := float64(errorSum) / float64(original.Bounds().Dx()*original.Bounds().Dy()*3)
	if meanError > 10 {
		t.Fatalf("high-quality JPEG mean channel error = %.2f", meanError)
	}
}

func TestVideoFFmpegStartupCancellation(t *testing.T) {
	ffmpegRequired(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	source, err := OpenVideo(ctx, []string{
		"-hide_banner", "-loglevel", "error", "-re", "-f", "lavfi", "-i", "testsrc=size=128x96:rate=30", "-vf", "select=0",
	})
	if source != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("open canceled = %v, %v", source, err)
	}
}
