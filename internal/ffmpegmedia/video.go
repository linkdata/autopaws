package ffmpegmedia

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/linkdata/autopaws/internal/monotime"
	"github.com/linkdata/autopaws/v4l2"
)

const videoBoundary = "autopaws-frame"

type videoResult struct {
	frame v4l2.Frame
	err   error
}

// Video owns one FFmpeg process and a continuously drained latest-frame slot.
//
// Close stops and joins the process, including a blocked pipe read. Timestamps
// are estimated pipe-read times; FFmpeg/OS buffering precedes these timestamps.
type Video struct {
	format  v4l2.Format
	frames  chan videoResult
	process *process
}

// OpenVideo encodes one FFmpeg input as bounded high-quality 4:4:4 JPEG frames.
// Input arguments precede shared output arguments; ctx governs startup only.
func OpenVideo(ctx context.Context, inputArguments []string) (*Video, error) {
	args := append(append([]string(nil), inputArguments...), "-an", "-c:v", "mjpeg", "-q:v", "1", "-pix_fmt", "yuvj444p",
		"-threads", "1", "-fps_mode", "passthrough", "-f", "mpjpeg", "-boundary_tag", videoBoundary, "-flush_packets", "1", "pipe:1")
	return openVideoCommand(ctx, args)
}

func openVideoCommand(ctx context.Context, args []string) (*Video, error) {
	source := &Video{frames: make(chan videoResult, 1)}
	diagnostics := &Diagnostics{}
	read := source.run
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-f" && args[i+1] == "avfoundation" {
			read = func(pipe io.Reader, ready func()) error {
				startup, cancel := context.WithTimeout(ctx, mediaReadTimeout)
				err := diagnostics.waitFor(startup, avfoundationRGB)
				cancel()
				if err != nil {
					return fmt.Errorf("verify AVFoundation RGB input: %w", err)
				}
				return source.run(pipe, ready)
			}
			break
		}
	}
	owner, err := startProcess(ctx, "video", func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "ffmpeg", args...)
		cmd.Stderr = diagnostics
		return cmd
	}, read, func(err error) {
		source.publish(videoResult{err: err})
		close(source.frames)
	})
	if err != nil {
		return nil, err
	}
	source.process = owner
	return source, nil
}

var rawBGR0 = regexp.MustCompile(`(?m)^\s*Stream #0:[0-9]+[^\r\n]*Video:\s+rawvideo[^\r\n]*\bbgr0\b`)

func avfoundationRGB(log string) (bool, error) {
	if strings.Contains(log, "Selected pixel format (bgr0) is not supported") || strings.Contains(log, "Overriding selected pixel format") {
		return false, errors.New("ffmpeg: AVFoundation did not provide requested bgr0 RGB buffers")
	}
	// Require the complete input-stream line, not merely a requested format.
	if end := strings.LastIndexByte(log, '\n'); end >= 0 {
		return rawBGR0.MatchString(log[:end]), nil
	}
	return false, nil
}

func (source *Video) run(pipe io.Reader, ready func()) error {
	reader := bufio.NewReader(pipe)
	var sequence uint32
	var err error
	for {
		// Read-start rather than read-end avoids counting a frame whose pipe
		// read was already underway when a snapshot request arrived as new.
		timestamp, clockErr := monotime.Now()
		if clockErr != nil {
			err = clockErr
			break
		}
		var data []byte
		data, err = readVideoPart(reader)
		if err != nil {
			break
		}
		config, decodeErr := jpeg.DecodeConfig(bytes.NewReader(data))
		if decodeErr != nil {
			err = decodeErr
			break
		}
		if config.Width <= 0 || config.Height <= 0 || uint64(config.Width)*uint64(config.Height) > v4l2.MaxImagePixels {
			err = errors.New("ffmpeg: oversized JPEG dimensions")
			break
		}
		if sequence == 0 {
			source.format = v4l2.Format{Width: uint32(config.Width), Height: uint32(config.Height), FourCC: v4l2.PixFmtMJPEG}
			ready()
		} else if uint32(config.Width) != source.format.Width || uint32(config.Height) != source.format.Height {
			err = errors.New("ffmpeg: frame dimensions changed")
			break
		}
		sequence++
		frame := v4l2.Frame{
			Data: data, Timestamp: v4l2.Timestamp{Seconds: timestamp / 1e9, Microseconds: timestamp % 1e9 / 1e3},
			Flags: v4l2.TimestampMonotonic | v4l2.TimestampEstimated, Sequence: sequence,
		}
		source.publish(videoResult{frame: frame})
	}
	return err
}

func (source *Video) publish(result videoResult) {
	select {
	case <-source.frames:
	default:
	}
	source.frames <- result
}

func (source *Video) Format() v4l2.Format { return source.format }

func (source *Video) ReadFrame(ctx context.Context) (v4l2.Frame, error) {
	if err := ctx.Err(); err != nil {
		return v4l2.Frame{}, err
	}
	select {
	case <-ctx.Done():
		return v4l2.Frame{}, ctx.Err()
	case result, ok := <-source.frames:
		if !ok {
			return v4l2.Frame{}, ErrClosed
		}
		return result.frame, result.err
	}
}

func (source *Video) Close() error {
	source.process.close()
	return nil
}

// readVideoPart follows FFmpeg's Content-Length, so apparent MIME boundaries or
// JPEG endings inside metadata cannot split frames. Headers and payload are bounded.
func readVideoPart(reader *bufio.Reader) ([]byte, error) {
	part, err := reader.ReadSlice('\n')
	line := string(part)
	if err != nil {
		return nil, err
	}
	if line == "\r\n" {
		part, err = reader.ReadSlice('\n')
		line = string(part)
		if err != nil {
			return nil, err
		}
	}
	if line == "--"+videoBoundary+"--\r\n" {
		return nil, io.EOF
	}
	if line != "--"+videoBoundary+"\r\n" {
		return nil, errors.New("ffmpeg: invalid JPEG boundary")
	}
	length, contentType, headerBytes := int64(-1), "", 0
	for {
		part, readErr := reader.ReadSlice('\n')
		headerBytes += len(part)
		if errors.Is(readErr, bufio.ErrBufferFull) || headerBytes > 4096 {
			return nil, errors.New("ffmpeg: oversized JPEG headers")
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) && headerBytes == 0 {
				return nil, io.EOF // FFmpeg leaves a final empty boundary.
			}
			return nil, errors.Join(io.ErrUnexpectedEOF, readErr)
		}
		if len(part) < 2 || !bytes.HasSuffix(part, []byte("\r\n")) {
			return nil, errors.New("ffmpeg: invalid JPEG headers")
		}
		if len(part) == 2 {
			break
		}
		name, value, ok := strings.Cut(string(part[:len(part)-2]), ":")
		if !ok {
			return nil, errors.New("ffmpeg: invalid JPEG header")
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "content-type":
			if contentType != "" {
				return nil, errors.New("ffmpeg: duplicate JPEG content type")
			}
			contentType = strings.TrimSpace(value)
		case "content-length":
			if length != -1 {
				return nil, errors.New("ffmpeg: duplicate JPEG content length")
			}
			length, err = strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || length < 4 || length > v4l2.MaxImageBytes {
				return nil, errors.New("ffmpeg: invalid or oversized JPEG content length")
			}
		}
	}
	if contentType != "image/jpeg" || length < 4 {
		return nil, errors.New("ffmpeg: missing JPEG content type or length")
	}
	data := make([]byte, int(length))
	if _, err := io.ReadFull(reader, data); err != nil {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return nil, errors.New("ffmpeg: invalid JPEG image markers")
	}
	return data, nil
}
