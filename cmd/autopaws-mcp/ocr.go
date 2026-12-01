package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const ocrTimeout = 15 * time.Second

func extractOCR(ctx context.Context, executable string, data []byte, input ocrInput) (string, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("decode OCR image: %w", err)
	}
	img, err = cropOCRImage(img, &input.Region)
	if err != nil {
		return "", err
	}
	pgm, err := preparePGM(img)
	if err != nil {
		return "", err
	}
	text, err := runTesseract(ctx, executable, pgm, input.Language, ocrTimeout)
	if err != nil {
		return "", err
	}
	return postprocessOCR(text), nil
}

// Preserve JPEG luminance and convert RGB pixels to grayscale without contrast
// changes, invert dark backgrounds, then replicate each pixel into a 2x2 block.
func preparePGM(img image.Image) ([]byte, error) {
	bounds := img.Bounds()
	if bounds.Empty() {
		return nil, fmt.Errorf("OCR image is empty")
	}
	var luma func(int, int) byte
	switch img := img.(type) {
	case *image.YCbCr:
		luma = func(x, y int) byte { return img.Y[img.YOffset(x, y)] }
	case *image.Gray:
		luma = func(x, y int) byte { return img.Pix[img.PixOffset(x, y)] }
	case *image.RGBA:
		luma = func(x, y int) byte {
			i := img.PixOffset(x, y)
			p := img.Pix[i : i+4 : i+4]
			r, g, b := uint32(p[0])*0x101, uint32(p[1])*0x101, uint32(p[2])*0x101
			return byte((19595*r + 38470*g + 7471*b + 1<<15) >> 24)
		}
	case *image.NRGBA:
		luma = func(x, y int) byte {
			i := img.PixOffset(x, y)
			p := img.Pix[i : i+4 : i+4]
			a := uint32(p[3])
			// Match color.NRGBA.RGBA's 16-bit premultiplication before luma.
			r, g, b := uint32(p[0])*0x101*a/0xff, uint32(p[1])*0x101*a/0xff, uint32(p[2])*0x101*a/0xff
			return byte((19595*r + 38470*g + 7471*b + 1<<15) >> 24)
		}
	case *image.CMYK:
		return nil, fmt.Errorf("unsupported OCR image color model %T", img)
	default:
		luma = func(x, y int) byte { return color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y }
	}
	var sum uint64
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			sum += uint64(luma(x, y))
		}
	}
	invert := sum < uint64(bounds.Dx())*uint64(bounds.Dy())*128
	width, height := bounds.Dx()*2, bounds.Dy()*2
	header := fmt.Appendf(nil, "P5\n%d %d\n255\n", width, height)
	result := make([]byte, len(header)+width*height)
	copy(result, header)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			value := luma(x, y)
			if invert {
				value = 255 - value
			}
			index := len(header) + (y-bounds.Min.Y)*2*width + (x-bounds.Min.X)*2
			result[index], result[index+1] = value, value
			result[index+width], result[index+width+1] = value, value
		}
	}
	return result, nil
}

func runTesseract(ctx context.Context, executable string, pgm []byte, language string, timeout time.Duration) (string, error) {
	return runTesseractPSM(ctx, executable, pgm, language, timeout, 6)
}

func runTesseractPSM(ctx context.Context, executable string, data []byte, language string, timeout time.Duration, pageSegmentation int) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if language == "" {
		language = "eng"
	}
	command := exec.CommandContext(ctx, executable, "stdin", "stdout", "--oem", "3", "--psm", strconv.Itoa(pageSegmentation), "-l", language)
	command.Stdin = bytes.NewReader(data)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	// Reap the process and bound inherited-pipe waits after cancellation/exit.
	command.WaitDelay = time.Second
	err := command.Run()
	if contextErr := ctx.Err(); contextErr != nil {
		return "", contextErr
	}
	if err != nil {
		return "", fmt.Errorf("tesseract: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// Tesseract can succeed after dropping an unavailable language from a combination.
	if strings.Contains(stderr.String(), "Failed loading language") {
		return "", fmt.Errorf("tesseract: %s", strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

var excessOCRNewlines = regexp.MustCompile(`\n{4,}`)

// ocrWhitespace is Unicode white space plus the U+001C..U+001F separators.
func ocrWhitespace(r rune) bool {
	return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f
}

// postprocessOCR trims trailing white space from each line, caps blank-line
// runs at two, fixes common "|s" misreadings of ls and trims the result.
func postprocessOCR(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(line, ocrWhitespace)
	}
	text = excessOCRNewlines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n\n")
	for _, correction := range [][2]string{{" |s ", " ls "}, {" |s\n", " ls\n"}, {"\n|s ", "\nls "}} {
		text = strings.ReplaceAll(text, correction[0], correction[1])
	}
	return strings.TrimFunc(text, ocrWhitespace)
}
