package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/linkdata/autopaws/apiclient"
	"github.com/linkdata/autopaws/apiwire"
	"github.com/linkdata/autopaws/hid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type keyboardOCRTestRead struct{ Mode, Text string }

func keyboardOCRTestHelper() {
	path := os.Getenv("AUTOPAWS_KEYBOARD_OCR_TEXT")
	queue, err := os.ReadFile(path)
	var reads []keyboardOCRTestRead
	if err == nil {
		err = json.Unmarshal(queue, &reads)
	}
	if err != nil || len(reads) == 0 || !reflect.DeepEqual(os.Args[1:], []string{"stdin", "stdout", "--oem", "3", "--psm", reads[0].Mode, "-l", "eng"}) {
		fmt.Fprint(os.Stderr, "keyboard OCR requires PSM 6 for empty rows and PSM 7 for probes")
		os.Exit(20)
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(21)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() < 180 || img.Bounds().Dx() > 320 || img.Bounds().Dy() < 24 || img.Bounds().Dy() > 48 {
		fmt.Fprint(os.Stderr, "keyboard OCR requires an unscaled PNG input-row crop")
		os.Exit(22)
	}
	crops, err := os.OpenFile(path+".crops", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(24)
	}
	fmt.Fprintf(crops, "%d,%d\n", img.Bounds().Dx(), img.Bounds().Dy())
	_ = crops.Close()
	remaining, _ := json.Marshal(reads[1:])
	if os.WriteFile(path, remaining, 0o600) != nil || os.WriteFile(path+".started", nil, 0o600) != nil {
		os.Exit(23)
	}
	fmt.Fprint(os.Stdout, reads[0].Text)
	os.Exit(0)
}

type keyboardTestCaller struct {
	mu        sync.Mutex
	mode      string
	path      string
	jpeg      []byte
	probeJPEG []byte
	movedJPEG []byte
	layout    string
	sets      []string
	probes    []textInput
	clears    []sequenceInput
	buffer    string
	clearing  bool
	captures  int
	cancel    context.CancelFunc
}

func newKeyboardTestCaller(t *testing.T, mode string) (*keyboardTestCaller, string) {
	t.Helper()
	executable := fakeTesseract(t, "keyboard")
	path := filepath.Join(t.TempDir(), "ocr.txt")
	t.Setenv("AUTOPAWS_KEYBOARD_OCR_TEXT", path)
	encode := func(img image.Image) []byte {
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 90}); err != nil {
			t.Fatal(err)
		}
		return encoded.Bytes()
	}
	bounds := image.Rect(0, 0, 320, 160)
	before, after := keyboardRegionTestImage(bounds, false), keyboardRegionTestImage(bounds, true)
	switch mode {
	case "no visible change":
		after = before
	case "dimensions changed":
		after = keyboardRegionTestImage(image.Rect(0, 0, 321, 160), true)
	}
	moved := keyboardRegionTestCopy(before)
	keyboardRegionTestGlyphs(moved, image.Rect(100, 30, 280, 54))
	return &keyboardTestCaller{mode: mode, path: path, jpeg: encode(before), probeJPEG: encode(after), movedJPEG: encode(moved), layout: "us104", clearing: true}, executable
}

func (caller *keyboardTestCaller) Call(ctx context.Context, method string, input, output any) error {
	caller.mu.Lock()
	defer caller.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	decode := func(output any) error {
		encoded, err := json.Marshal(input)
		if err != nil {
			return err
		}
		return json.Unmarshal(encoded, output)
	}
	switch method {
	case "list_keyboard_layouts":
		return unitAssign(output, map[string]any{"keyboard_layout": "us104", "layouts": []hid.LayoutInfo{{Name: "us104", Source: "builtin"}, {Name: "se105", Source: "builtin"}}})
	case "set_keyboard_layout":
		var value keyboardLayoutInput
		if err := decode(&value); err != nil {
			return err
		}
		caller.sets = append(caller.sets, value.Layout)
		if caller.mode == "restore error" && value.Layout == "us104" && caller.layout != "us104" {
			return errors.New("restore failed")
		}
		caller.layout = value.Layout
		if caller.mode == "partial setter" && value.Layout == "se105" {
			return errors.New("setter acknowledgement lost after applying map")
		}
	case "type_text":
		var value textInput
		if err := decode(&value); err != nil {
			return err
		}
		caller.probes = append(caller.probes, value)
		caller.clearing = false
		if caller.layout == "se105" {
			caller.buffer += value.Text
		} else {
			caller.buffer += "wrong keyboard map"
		}
		if caller.layout == "se105" {
			switch caller.mode {
			case "partial typing", "restore error":
				return errors.New("typing failed after partial input")
			case "cancel":
				caller.cancel()
				return ctx.Err()
			}
		}
	case "send_key_sequence":
		var value sequenceInput
		if err := decode(&value); err != nil {
			return err
		}
		caller.clears = append(caller.clears, value)
		caller.clearing = true
		if caller.mode == "cleanup error" && len(caller.probes) > 0 && strings.HasSuffix(strings.TrimRight(caller.probes[len(caller.probes)-1].Text, " "), keyboardProbeSamples("se105")[1]) {
			return errors.New("probe cleanup failed")
		}
		finalIgnored := caller.mode == "final clear ignored" && len(caller.probes) > 0 && strings.HasSuffix(strings.TrimRight(caller.probes[len(caller.probes)-1].Text, " "), keyboardProbeSamples("se105")[1])
		if caller.mode != "clear ignored" && !finalIgnored {
			caller.buffer = ""
		}
	case "capture_frame":
		caller.captures++
		text := caller.buffer
		if caller.layout == "se105" && text != "" {
			if caller.mode == "first wrong" {
				text = "wrong first probe"
			} else if strings.HasSuffix(strings.TrimRight(text, " "), keyboardProbeSamples("se105")[1]) {
				switch caller.mode {
				case "stale":
					text = caller.probes[len(caller.probes)-2].Text
				case "case":
					text = strings.ToLower(text)
				case "wrong":
					text = "different terminal text"
				}
			}
		}
		prefix, pageSegmentation := "prompt> ", "7"
		if caller.mode == "probe only" {
			prefix, text = "", strings.TrimLeft(text, " ")
		}
		if caller.clearing {
			pageSegmentation = "6"
		}
		ocrText := prefix + text + "\n"
		if caller.mode == "noisy baseline and edges" {
			if text == "" {
				ocrText = "|\n"
			} else {
				ocrText = "xterm x prompt> " + text + " fj\n"
			}
		}
		reads := []keyboardOCRTestRead{{pageSegmentation, ocrText}}
		if _, err := os.Stat(caller.path + ".started"); os.IsNotExist(err) && !caller.clearing {
			baseline := prefix + "\n"
			if caller.mode == "noisy baseline and edges" {
				baseline = "|\n"
			}
			if caller.mode == "multiline baseline" {
				baseline = "first row\nsecond row\n"
			}
			reads = append([]keyboardOCRTestRead{{"6", baseline}}, reads...)
		}
		encoded, _ := json.Marshal(reads)
		if err := os.WriteFile(caller.path, encoded, 0o600); err != nil {
			return err
		}
		frame := caller.jpeg
		if caller.buffer != "" {
			frame = caller.probeJPEG
			if caller.mode == "moved probe" && caller.layout == "se105" {
				frame = caller.movedJPEG
			}
		}
		dimensions, _, err := image.DecodeConfig(bytes.NewReader(frame))
		if err != nil {
			return err
		}
		return unitAssign(output, map[string]any{"jpeg_b64": frame, "width": dimensions.Width, "height": dimensions.Height, "target_width": dimensions.Width, "target_height": dimensions.Height})
	default:
		return fmt.Errorf("unexpected calibration API call %s", method)
	}
	return unitAssign(output, map[string]bool{"done": true})
}

func keyboardTestReport(t *testing.T, result *mcp.CallToolResult) keyboardCalibrationReport {
	t.Helper()
	var report keyboardCalibrationReport
	if err := json.Unmarshal([]byte(sdkText(result)), &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func assertKeyboardProbeSafety(t *testing.T, caller *keyboardTestCaller, terminal string) {
	t.Helper()
	caller.mu.Lock()
	defer caller.mu.Unlock()
	seen := make(map[string]bool)
	for _, probe := range caller.probes {
		fields := strings.Fields(probe.Text)
		if len(fields) < 2 || fields[0] != "x" {
			t.Fatal("empty keyboard probe")
		}
		nonce := fields[1]
		if !probe.Raw || strings.ContainsAny(probe.Text, "\r\n") || seen[nonce] || !strings.HasSuffix(probe.Text, " x   ") {
			t.Errorf("probe must be raw, unsubmitted and fresh: %+v", probe)
		}
		seen[nonce] = true
	}
	wantClears := len(caller.probes)
	if caller.mode == "clear ignored" {
		wantClears++ // Independent cleanup retries the failed intermediate clear.
	}
	if len(caller.clears) != wantClears {
		t.Fatal("each pending probe must be cleared once, with no initial clear")
	}
	for _, clear := range caller.clears {
		if clear.DefaultDelayMS == nil || *clear.DefaultDelayMS != 0 || len(clear.Steps) != 2 {
			t.Fatalf("unexpected probe clear sequence: %+v", clear)
		}
		want := "0x18"
		if terminal == "powershell" {
			want = "home"
		}
		if clear.Steps[0].Key != "end" || len(clear.Steps[0].Modifiers) != 0 || clear.Steps[1].Key != want || !slices.Equal(clear.Steps[1].Modifiers, []string{"ctrl"}) {
			t.Errorf("unexpected %s probe cleanup: %+v", terminal, clear.Steps)
		}
	}
}

func TestKeyboardCalibrationRequiresTwoFreshExactProbes(t *testing.T) {
	for _, mode := range []string{"match", "probe only", "moved probe", "noisy baseline and edges", "first wrong", "stale", "case", "wrong"} {
		t.Run(mode, func(t *testing.T) {
			wantMatch := mode == "match" || mode == "probe only" || mode == "moved probe" || mode == "noisy baseline and edges"
			caller, path := newKeyboardTestCaller(t, mode)
			fake := sdkNewAPI(t, func(_ net.Conn, request apiwire.Request) sdkReply {
				var output json.RawMessage
				if err := caller.Call(t.Context(), request.Method, request.Params, &output); err != nil {
					return sdkReply{code: apiwire.ErrUnavailable, detail: err.Error()}
				}
				return sdkReply{result: output}
			})
			session := sdkConnect(t, newServer(t.Context(), mcpOptions{TesseractPath: path}, apiclient.New(fake.listener.Addr().String())))
			result := sdkTool(t, session, "calibrate_keyboard", map[string]any{"terminal": "posix"}, !wantMatch)
			report := keyboardTestReport(t, result)
			if report.Trials != 2 || !report.Cleared || report.OriginalLayout != "us104" {
				t.Fatalf("calibration report=%+v", report)
			}
			caller.mu.Lock()
			layout, probes := caller.layout, len(caller.probes)
			caller.mu.Unlock()
			if wantMatch {
				if report.Status != "matched" || report.Layout != "se105" || report.Restored || layout != "se105" || probes != 3 {
					t.Fatalf("two-probe match=%+v layout=%s probes=%d", report, layout, probes)
				}
			} else if report.Status != "not_verified" || report.Layout != "us104" || !report.Restored || layout != "us104" {
				t.Fatalf("incorrect second OCR selected a map: %+v actual=%s", report, layout)
			}
			if !wantMatch && !strings.Contains(report.Detail, "stop and ask the user") {
				t.Fatalf("unmatched calibration did not direct the caller to stop: %+v", report)
			}
			assertKeyboardProbeSafety(t, caller, "posix")
			if mode == "moved probe" {
				data, err := os.ReadFile(caller.path + ".crops")
				if err != nil {
					t.Fatal(err)
				}
				crops := strings.Fields(string(data))
				for _, crop := range crops[1:] {
					if crop != crops[0] {
						t.Fatalf("input crop recentered after the first probe: %v", crops)
					}
				}
			}
		})
	}
}

func TestKeyboardCalibrationRestoresAfterPartialFailureAndCancellation(t *testing.T) {
	for _, mode := range []string{"partial setter", "partial typing", "cancel", "cleanup error", "restore error"} {
		t.Run(mode, func(t *testing.T) {
			caller, path := newKeyboardTestCaller(t, mode)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			caller.cancel = cancel
			owner := &toolServer{options: mcpOptions{TesseractPath: path}, caller: caller, sessions: map[*mcp.ServerSession]*screenState{nil: {}}}
			result, err := owner.calibrateKeyboard(ctx, &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: "posix"})
			if !slices.Equal(caller.sets, []string{"us104", "se105", "us104"}) {
				t.Fatalf("map restoration calls=%v", caller.sets)
			}
			if mode == "cancel" {
				if !errors.Is(err, context.Canceled) || caller.layout != "us104" {
					t.Fatalf("cancellation err=%v layout=%s", err, caller.layout)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				report := keyboardTestReport(t, result)
				if !result.IsError || report.Status != "not_verified" || report.Cleared != (mode != "cleanup error") || report.Restored != (mode != "restore error") {
					t.Fatalf("partial-failure report=%+v", report)
				}
			}
			assertKeyboardProbeSafety(t, caller, "posix")
		})
	}
}

func TestKeyboardCalibrationPreflightSendsNoInput(t *testing.T) {
	for _, test := range []struct {
		name, path, terminal string
	}{
		{name: "no Tesseract", terminal: "posix"},
		{name: "missing terminal", path: "not invoked"},
		{name: "unsupported terminal", path: "not invoked", terminal: "custom"},
	} {
		t.Run(test.name, func(t *testing.T) {
			owner := &toolServer{options: mcpOptions{TesseractPath: test.path}, caller: unitCaller(func(context.Context, string, any, any) error {
				t.Fatal("preflight failure called target API")
				return nil
			})}
			result, err := owner.calibrateKeyboard(t.Context(), &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: test.terminal})
			if err != nil || !result.IsError || keyboardTestReport(t, result).Status != "not_verified" {
				t.Fatalf("preflight result=%+v err=%v", result, err)
			}
		})
	}
}

func TestKeyboardCalibrationRejectsUnsafeMapsBeforeInput(t *testing.T) {
	for _, test := range []struct{ name, source, loadError string }{
		{name: "us104", source: "custom"},
		{name: "us104"},
		{name: "custom-map", source: "builtin"},
		{name: "us104", source: "builtin", loadError: "unreadable map"},
	} {
		t.Run(test.name+"/"+test.source+"/"+test.loadError, func(t *testing.T) {
			owner := &toolServer{options: mcpOptions{TesseractPath: "not invoked"}, sessions: map[*mcp.ServerSession]*screenState{nil: {}}, caller: unitCaller(func(_ context.Context, method string, _, output any) error {
				if method != "list_keyboard_layouts" {
					t.Fatalf("unsafe current map sent target call %s", method)
				}
				return unitAssign(output, map[string]any{"keyboard_layout": test.name, "layouts": []hid.LayoutInfo{{Name: test.name, Source: test.source, Error: test.loadError}}})
			})}
			result, err := owner.calibrateKeyboard(t.Context(), &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: "posix"})
			if err != nil || !result.IsError || keyboardTestReport(t, result).Trials != 0 {
				t.Fatalf("unsafe-map result=%+v err=%v", result, err)
			}
		})
	}
	candidates, err := keyboardCalibrationCandidates("us104", []hid.LayoutInfo{{Name: "us104", Source: "builtin"}, {Name: "se105", Source: "custom"}})
	if err != nil || !slices.Equal(candidates, []string{"us104"}) {
		t.Fatalf("custom override entered probe candidates: %v, %v", candidates, err)
	}
}

func TestKeyboardCalibrationCleanupUsesCommonPhysicalU(t *testing.T) {
	for _, name := range []string{"us104", "uk105", "de105", "fr105", "jp106", "se105"} {
		layout, err := hid.LoadLayout(name, "")
		if err != nil {
			t.Fatal(err)
		}
		if strokes, ok := layout.Lookup('u'); !ok || !slices.Equal(strokes, []hid.Stroke{{Keycode: 0x18}}) {
			t.Errorf("%s does not share physical U: %v", name, strokes)
		}
	}
}

func TestKeyboardProbeMatchesExactMarkedText(t *testing.T) {
	expected := "x PAWS12345601 " + keyboardProbeSamples("se105")[0]
	for _, test := range []struct {
		name, text, probe string
		want              bool
	}{
		{name: "probe only", text: expected + "\n", probe: expected, want: true},
		{name: "prompt contains x", text: "xterm alex> " + expected + "\n", probe: expected, want: true},
		{name: "outside noise", text: "| " + expected + " fj\n", probe: expected, want: true},
		{name: "old nonce only", text: strings.Replace(expected, "12345601", "12345600", 1), probe: expected},
		{name: "missing opening marker", text: strings.TrimPrefix(expected, "x "), probe: expected},
		{name: "missing closing marker", text: strings.TrimSuffix(expected, " x"), probe: expected},
		{name: "punctuation mismatch", text: strings.Replace(expected, "yz:", "yz;", 1), probe: expected},
		{name: "extra inside markers", text: strings.Replace(expected, " x", " f x", 1), probe: expected},
		{name: "old input row", text: "old row\nprompt> " + expected, probe: expected},
		{name: "case mismatch", text: strings.ToLower(expected), probe: expected},
		{name: "empty expected", text: "prompt> "},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := keyboardProbeMatches(test.text, test.probe); got != test.want {
				t.Fatalf("match=%v, want %v", got, test.want)
			}
		})
	}
}

func TestKeyboardProbeClearedMatchesOriginalRow(t *testing.T) {
	for _, test := range []struct {
		name, text, baseline string
		want                 bool
	}{
		{name: "empty row", text: "\n", want: true},
		{name: "prompt", text: "prompt> \n", baseline: "prompt>", want: true},
		{name: "visible bar prefix", text: "x | \n", baseline: "x |", want: true},
		{name: "pending input", text: "prompt> x PAWS12345601 aA qQ yz: x", baseline: "prompt>"},
		{name: "changed prefix", text: "different>", baseline: "prompt>"},
		{name: "multiple rows", text: "old\nprompt>", baseline: "prompt>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := keyboardProbeCleared(test.text, test.baseline); got != test.want {
				t.Fatalf("cleared=%v, want %v", got, test.want)
			}
		})
	}
}

func TestKeyboardCalibrationVerifiesClearing(t *testing.T) {
	for _, mode := range []string{"clear ignored", "final clear ignored"} {
		t.Run(mode, func(t *testing.T) {
			caller, path := newKeyboardTestCaller(t, mode)
			owner := &toolServer{options: mcpOptions{TesseractPath: path}, caller: caller, sessions: map[*mcp.ServerSession]*screenState{nil: {}}}
			result, err := owner.calibrateKeyboard(t.Context(), &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: "posix"})
			if err != nil {
				t.Fatal(err)
			}
			report := keyboardTestReport(t, result)
			if !result.IsError || report.Status != "not_verified" || report.Cleared || !report.Restored || caller.layout != "us104" || !strings.Contains(report.Detail, "did not clear") {
				t.Fatalf("ignored clear reported success: %+v", report)
			}
			if caller.buffer == "" || (mode == "clear ignored" && len(caller.probes) != 1) {
				t.Fatalf("input continued after ineffective clearing: probes=%d buffer=%q", len(caller.probes), caller.buffer)
			}
			assertKeyboardProbeSafety(t, caller, "posix")
		})
	}
}

func TestKeyboardCalibrationUsesPowerShellClearing(t *testing.T) {
	caller, path := newKeyboardTestCaller(t, "match")
	owner := &toolServer{options: mcpOptions{TesseractPath: path}, caller: caller, sessions: map[*mcp.ServerSession]*screenState{nil: {}}}
	result, err := owner.calibrateKeyboard(t.Context(), &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: "powershell"})
	if err != nil || result.IsError || keyboardTestReport(t, result).Status != "matched" || caller.buffer != "" {
		t.Fatalf("PowerShell calibration result=%+v err=%v", result, err)
	}
	assertKeyboardProbeSafety(t, caller, "powershell")
}

func TestKeyboardCalibrationRejectsUnverifiedBaseline(t *testing.T) {
	caller, path := newKeyboardTestCaller(t, "multiline baseline")
	owner := &toolServer{options: mcpOptions{TesseractPath: path}, caller: caller, sessions: map[*mcp.ServerSession]*screenState{nil: {}}}
	result, err := owner.calibrateKeyboard(t.Context(), &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: "posix"})
	if err != nil || !result.IsError {
		t.Fatalf("multiple rows reported success: result=%+v err=%v", result, err)
	}
	report := keyboardTestReport(t, result)
	if report.Cleared || !report.Restored || len(caller.probes) != 1 || caller.buffer != "" {
		t.Fatalf("unverified baseline claimed verified clearing: %+v", report)
	}
}

func TestKeyboardCalibrationFailsClosedWithoutInputRow(t *testing.T) {
	for _, mode := range []string{"no visible change", "dimensions changed"} {
		t.Run(mode, func(t *testing.T) {
			caller, path := newKeyboardTestCaller(t, mode)
			owner := &toolServer{options: mcpOptions{TesseractPath: path}, caller: caller, sessions: map[*mcp.ServerSession]*screenState{nil: {}}}
			result, err := owner.calibrateKeyboard(t.Context(), &mcp.CallToolRequest{}, keyboardSetupInput{Terminal: "posix"})
			if err != nil || !result.IsError {
				t.Fatalf("unlocated input reported success: result=%+v err=%v", result, err)
			}
			report := keyboardTestReport(t, result)
			if report.Cleared || !report.Restored || len(caller.probes) != 1 || len(caller.clears) != 1 || caller.buffer != "" || caller.layout != "us104" {
				t.Fatalf("unlocated input cleanup=%+v", report)
			}
			assertKeyboardProbeSafety(t, caller, "posix")
		})
	}
}

func TestKeyboardProbesAvoidAltAndDistinguishBuiltins(t *testing.T) {
	names := []string{"us104", "uk105", "de105", "fr105", "jp106", "se105"}
	for _, candidate := range names {
		for _, sample := range keyboardProbeSamples(candidate) {
			encodings := make(map[string]string)
			for _, name := range names {
				layout, err := hid.LoadLayout(name, "")
				if err != nil {
					t.Fatal(err)
				}
				var fingerprint strings.Builder
				for _, character := range "x PAWS0123456789 " + sample {
					strokes, ok := layout.Lookup(character)
					if !ok || len(strokes) != 1 {
						t.Fatalf("%s character %q has no single-stroke encoding: %v", name, character, strokes)
					}
					if name == candidate && strokes[0].Modifier&^byte(0x22) != 0 {
						t.Fatalf("%s probe character %q requires more than plain/Shift input: %v", candidate, character, strokes)
					}
					if name == candidate {
						// Printable tables omit pending accents on other real targets.
						switch strokes[0].Keycode {
						case 0x2e, 0x2f, 0x30, 0x35:
							t.Fatalf("%s probe character %q hits a possible French/German/Swedish dead key: %v", candidate, character, strokes)
						}
					}
					fmt.Fprintf(&fingerprint, "%02x/%02x ", strokes[0].Modifier, strokes[0].Keycode)
				}
				encodings[name] = fingerprint.String()
			}
			for _, other := range names {
				if other != candidate && encodings[other] == encodings[candidate] {
					t.Errorf("%s sample %q has the same encoding on %s", candidate, sample, other)
				}
			}
		}
	}
}
