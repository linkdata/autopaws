package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"slices"
	"strings"
	"time"

	"github.com/linkdata/autopaws/hid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type keyboardSetupInput struct {
	Terminal string `json:"terminal" jsonschema:"Terminal line editor: powershell for default PowerShell, posix for bash/zsh/readline. Requires ASCII input and a focused, idle terminal with an empty input row in the top half of the captured screen. Other bindings need manual verification."`
}

type keyboardCalibrationReport struct {
	Status         string `json:"status"`
	Layout         string `json:"layout,omitempty"`
	OriginalLayout string `json:"original_layout,omitempty"`
	Trials         int    `json:"trials"`
	// Cleared requires fresh OCR to match the original empty input row.
	Cleared bool `json:"cleared"`
	// Restored also covers an original layout that was never changed.
	Restored bool   `json:"restored"`
	Detail   string `json:"detail,omitempty"`
}

func keyboardCalibrationResult(report keyboardCalibrationReport) *mcp.CallToolResult {
	encoded, _ := json.Marshal(report)
	result := textResult(string(encoded))
	result.StructuredContent = report
	result.IsError = report.Status != "matched"
	return result
}

func keyboardCalibrationCandidates(original string, layouts []hid.LayoutInfo) ([]string, error) {
	supported := []string{"us104", "uk105", "de105", "fr105", "jp106", "se105"}
	usable := make(map[string]bool)
	for _, layout := range layouts {
		usable[layout.Name] = layout.Source == "builtin" && layout.Error == ""
	}
	if !slices.Contains(supported, original) || !usable[original] {
		return nil, errors.New("current keyboard map is not a reloadable supported built-in; verify it manually")
	}
	var candidates []string
	for _, name := range append([]string{original}, supported...) {
		if usable[name] {
			candidates = append(candidates, name)
			delete(usable, name)
		}
	}
	return candidates, nil
}

func keyboardOCRLine(text string) (string, bool) {
	line := strings.TrimRightFunc(text, ocrWhitespace)
	return line, !strings.ContainsAny(line, "\r\n")
}

// The fresh marked probe must match exactly; OCR outside its markers is irrelevant.
func keyboardProbeMatches(text, expected string) bool {
	line, single := keyboardOCRLine(text)
	return single && expected != "" && strings.Contains(line, expected)
}

func keyboardProbeCleared(text, baseline string) bool {
	line, single := keyboardOCRLine(text)
	return single && line == baseline
}

type keyboardObservation struct {
	before   image.Image
	region   *screenRegion
	baseline string
}

func keyboardChannelDelta(before, after uint32) uint32 {
	if before > after {
		return (before - after) >> 8
	}
	return (after - before) >> 8
}

func keyboardPixelChanged(before, after image.Image, x, y int) bool {
	br, bg, bb, _ := before.At(x, y).RGBA()
	ar, ag, ab, _ := after.At(x, y).RGBA()
	return max(keyboardChannelDelta(br, ar), keyboardChannelDelta(bg, ag), keyboardChannelDelta(bb, ab)) > 48
}

func keyboardProbeRegion(before, after image.Image) (*screenRegion, error) {
	bounds := before.Bounds()
	if bounds != after.Bounds() {
		return nil, errors.New("capture dimensions changed during keyboard calibration")
	}
	type changedBand struct {
		bounds image.Rectangle
		pixels int
	}
	var bands []changedBand
	for y := bounds.Min.Y; y < bounds.Min.Y+bounds.Dy()/2; y++ {
		left, right, pixels := bounds.Max.X, bounds.Min.X, 0
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if keyboardPixelChanged(before, after, x, y) {
				left, right, pixels = min(left, x), max(right, x+1), pixels+1
			}
		}
		if pixels == 0 {
			continue
		}
		row := image.Rect(left, y, right, y+1)
		if len(bands) > 0 && y-bands[len(bands)-1].bounds.Max.Y < 3 {
			last := &bands[len(bands)-1]
			last.bounds, last.pixels = last.bounds.Union(row), last.pixels+pixels
		} else {
			bands = append(bands, changedBand{row, pixels})
		}
	}
	var selected *changedBand
	for index := range bands {
		band := &bands[index]
		if band.bounds.Dx() < 128 || band.bounds.Dy() < 8 || band.pixels < max(128, band.bounds.Dx()*band.bounds.Dy()/32) {
			continue
		}
		if selected != nil {
			return nil, nil
		}
		selected = band
	}
	if selected == nil || selected.bounds.Dy() > bounds.Dy()/4 || selected.bounds.Max.Y >= bounds.Min.Y+bounds.Dy()/2 {
		return nil, nil
	}
	band := selected.bounds
	left, top := max(bounds.Min.X, band.Min.X-4), max(bounds.Min.Y, band.Min.Y-4)
	// Keep the original input start and room for later candidates' longer probes.
	right, bottom := bounds.Max.X, min(bounds.Max.Y, band.Max.Y+4)
	return &screenRegion{X: left, Y: top, Width: right - left, Height: bottom - top}, nil
}

func keyboardProbeWithoutCursor(before, after image.Image, region *screenRegion) image.Image {
	row, err := cropOCRImage(after, region)
	if err != nil {
		return after
	}
	if region == nil || before.Bounds() != after.Bounds() {
		return row
	}
	bounds := row.Bounds()
	type changedRun struct {
		bounds image.Rectangle
		pixels int
	}
	var runs []changedRun
	for x := bounds.Min.X; x < bounds.Max.X; x++ {
		top, bottom, pixels := bounds.Max.Y, bounds.Min.Y, 0
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			if keyboardPixelChanged(before, after, x, y) {
				top, bottom, pixels = min(top, y), max(bottom, y+1), pixels+1
			}
		}
		if pixels == 0 {
			continue
		}
		column := image.Rect(x, top, x+1, bottom)
		if len(runs) > 0 && x-runs[len(runs)-1].bounds.Max.X < 2 {
			last := &runs[len(runs)-1]
			last.bounds, last.pixels = last.bounds.Union(column), last.pixels+pixels
		} else {
			runs = append(runs, changedRun{column, pixels})
		}
	}
	if len(runs) < 2 {
		return row
	}
	cursor, previous := runs[len(runs)-1], runs[len(runs)-2]
	area := cursor.bounds.Dx() * cursor.bounds.Dy()
	if cursor.bounds.Min.X-previous.bounds.Max.X < region.Height || cursor.pixels < 8 || 100*cursor.pixels < 85*area {
		return row
	}
	// The spaced x marker keeps this isolated rectangle separate from typed glyphs.
	clean := image.NewRGBA(bounds)
	draw.Draw(clean, bounds, after, bounds.Min, draw.Src)
	mask := cursor.bounds.Inset(-2).Intersect(bounds)
	draw.Draw(clean, mask, before, mask.Min, draw.Src)
	return clean
}

func (owner *toolServer) clearKeyboardProbe(ctx context.Context, input keyboardSetupInput, observation *keyboardObservation) error {
	// Physical U is shared by the six layouts; PowerShell uses Ctrl+Home instead.
	clear := keyStepInput{Key: "0x18", Modifiers: []string{"ctrl"}}
	if input.Terminal == "powershell" {
		clear.Key = "home"
	}
	steps := []keyStepInput{{Key: "end"}, clear}
	zero := int64(0)
	var result json.RawMessage
	if err := owner.caller.Call(ctx, "send_key_sequence", sequenceInput{Steps: steps, DefaultDelayMS: &zero}, &result); err != nil {
		return err
	}
	if observation.region == nil {
		return errors.New("input row was not located; clearing could not be verified")
	}
	cleared, err := owner.waitKeyboardProbe(ctx, observation, "")
	if err != nil {
		return err
	}
	if !cleared {
		return errors.New("terminal input did not clear; verify the terminal editing bindings manually")
	}
	return nil
}

func (owner *toolServer) keyboardProbeImage(ctx context.Context) (image.Image, error) {
	frame, err := owner.capture(ctx, "calibrate_keyboard")
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(frame.data))
	return img, err
}

func (owner *toolServer) keyboardProbeOCR(ctx context.Context, img image.Image, region *screenRegion, pageSegmentation int) (string, error) {
	img, err := cropOCRImage(img, region)
	if err != nil {
		return "", err
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return "", err
	}
	// Probe recognition must not inherit general OCR's scaling or corrections.
	return runTesseractPSM(ctx, owner.options.TesseractPath, encoded.Bytes(), "eng", ocrTimeout, pageSegmentation)
}

func (owner *toolServer) waitKeyboardProbe(ctx context.Context, observation *keyboardObservation, expected string) (bool, error) {
	pageSegmentation := 7
	if expected == "" {
		pageSegmentation = 6 // Single-line mode can read a blank block cursor as text.
	}
	for read := 0; read < 3; read++ {
		if read > 0 {
			timer := time.NewTimer(500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false, ctx.Err()
			case <-timer.C:
			}
		}
		img, err := owner.keyboardProbeImage(ctx)
		if err != nil {
			return false, err
		}
		if img.Bounds() != observation.before.Bounds() {
			return false, errors.New("capture dimensions changed during keyboard calibration")
		}
		if observation.region == nil {
			region, err := keyboardProbeRegion(observation.before, img)
			if err != nil {
				return false, err
			}
			if region == nil {
				continue
			}
			text, err := owner.keyboardProbeOCR(ctx, observation.before, region, 6)
			if err != nil {
				return false, err
			}
			baseline, single := keyboardOCRLine(text)
			if !single {
				return false, errors.New("could not isolate a single terminal input row")
			}
			observation.region, observation.baseline = region, baseline
		}
		ocrRegion := observation.region
		if expected != "" {
			img = keyboardProbeWithoutCursor(observation.before, img, observation.region)
			ocrRegion = nil
		}
		text, err := owner.keyboardProbeOCR(ctx, img, ocrRegion, pageSegmentation)
		if err != nil {
			return false, err
		}
		matched := keyboardProbeMatches(text, expected)
		if expected == "" {
			matched = keyboardProbeCleared(text, observation.baseline)
		}
		if matched {
			return true, nil
		}
	}
	if observation.region == nil {
		return false, errors.New("could not isolate keyboard input; use a clear, empty terminal in the top half of the screen")
	}
	return false, nil
}

func keyboardProbeSamples(layout string) [2]string {
	// Each candidate's diagnostic punctuation must avoid Alt/AltGr shortcuts.
	suffix := ""
	switch layout {
	case "us104", "uk105":
		suffix = "@"
	case "jp106", "se105":
		suffix = ":"
	}
	return [2]string{"aA qQ yz" + suffix + " x", "zy Qq Aa" + suffix + " x"}
}

func (owner *toolServer) calibrateKeyboard(ctx context.Context, request *mcp.CallToolRequest, input keyboardSetupInput) (*mcp.CallToolResult, error) {
	report := keyboardCalibrationReport{Status: "not_verified", Cleared: true, Restored: true}
	fail := func(err error) (*mcp.CallToolResult, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		report.Detail = err.Error()
		return keyboardCalibrationResult(report), nil
	}
	if owner.options.TesseractPath == "" {
		return fail(errors.New("keyboard calibration requires Tesseract; no input sent"))
	}
	if input.Terminal != "powershell" && input.Terminal != "posix" {
		return fail(errors.New("terminal must be powershell or posix; no input sent"))
	}
	unlock, err := owner.state(request.Session).lockAction(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	operation, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var catalog struct {
		KeyboardLayout string           `json:"keyboard_layout"`
		Layouts        []hid.LayoutInfo `json:"layouts"`
	}
	if err := owner.caller.Call(operation, "list_keyboard_layouts", struct{}{}, &catalog); err != nil {
		return fail(err)
	}
	report.OriginalLayout, report.Layout = catalog.KeyboardLayout, catalog.KeyboardLayout
	candidates, err := keyboardCalibrationCandidates(catalog.KeyboardLayout, catalog.Layouts)
	if err != nil {
		return fail(err)
	}
	// Preserve the empty terminal image before changing a map or sending input.
	before, err := owner.keyboardProbeImage(operation)
	if err != nil {
		return fail(err)
	}
	observation := &keyboardObservation{before: before}
	var random [4]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fail(err)
	}
	nonce, probeNumber := binary.LittleEndian.Uint32(random[:])%1_000_000, 0
	mapDirty, pending := false, false
	var ignored json.RawMessage
	winner, trialErr := func() (string, error) {
		for _, candidate := range candidates {
			if err := operation.Err(); err != nil {
				return "", err
			}
			report.Trials++
			mapDirty, report.Restored, report.Layout = true, false, ""
			if err := owner.caller.Call(operation, "set_keyboard_layout", keyboardLayoutInput{Layout: candidate}, &ignored); err != nil {
				return "", err
			}
			report.Layout, report.Restored = candidate, candidate == catalog.KeyboardLayout
			matched := true
			for _, sample := range keyboardProbeSamples(candidate) {
				if err := operation.Err(); err != nil {
					return "", err
				}
				if pending {
					if err := owner.clearKeyboardProbe(operation, input, observation); err != nil {
						return "", err
					}
					pending, report.Cleared = false, true
				}
				probeNumber++
				expected := fmt.Sprintf("x PAWS%06d%02d %s", nonce, probeNumber, sample)
				// A failed RPC may still have typed part of the probe.
				pending, report.Cleared = true, false
				if err := owner.caller.Call(operation, "type_text", textInput{Text: expected + "   ", Raw: true}, &ignored); err != nil {
					return "", err
				}
				matched, err = owner.waitKeyboardProbe(operation, observation, expected)
				if err != nil {
					return "", err
				}
				if !matched {
					break
				}
			}
			if matched {
				return candidate, nil
			}
		}
		return "", errors.New("no exact keyboard-map match; stop and ask the user to check text size, terminal position, ASCII input and terminal profile")
	}()
	// Cleanup must still run after request cancellation, with independent budgets.
	if pending {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := owner.clearKeyboardProbe(cleanup, input, observation)
		stop()
		report.Cleared = err == nil
		trialErr = errors.Join(trialErr, err)
	}
	if operation.Err() != nil {
		trialErr = errors.Join(trialErr, operation.Err())
	}
	if trialErr == nil && winner != "" {
		report.Status = "matched"
	} else if mapDirty {
		restore, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		err := owner.caller.Call(restore, "set_keyboard_layout", keyboardLayoutInput{Layout: catalog.KeyboardLayout}, &ignored)
		stop()
		report.Restored = err == nil
		report.Layout = ""
		if err == nil {
			report.Layout = catalog.KeyboardLayout
		}
		trialErr = errors.Join(trialErr, err)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if trialErr != nil {
		report.Detail = trialErr.Error()
	}
	return keyboardCalibrationResult(report), nil
}
