package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func waitFrameReply(output any, frame sdkCapture) error {
	return unitAssign(output, map[string]any{
		"jpeg_b64": frame.jpeg, "mime_type": "image/jpeg", "width": frame.width, "height": frame.height,
		"target_width": frame.targetWidth, "target_height": frame.targetHigh,
	})
}

func waitCheckedImage(t *testing.T, request *http.Request) []byte {
	t.Helper()
	var body struct {
		Messages []struct {
			Content []struct {
				ImageURL map[string]string `json:"image_url"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil || len(body.Messages) != 1 || len(body.Messages[0].Content) != 2 {
		t.Errorf("invalid vision request: %+v, %v", body, err)
		return nil
	}
	encoded, ok := strings.CutPrefix(body.Messages[0].Content[1].ImageURL["url"], "data:image/jpeg;base64,")
	if !ok {
		t.Error("vision request did not contain a JPEG data URL")
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Error(err)
	}
	return data
}

func waitReadReport(t *testing.T, result *mcp.CallToolResult) (observationResult, []byte) {
	t.Helper()
	var report observationResult
	if err := json.Unmarshal([]byte(sdkText(result)), &report); err != nil {
		t.Fatalf("invalid observation JSON: %v", err)
	}
	if result.StructuredContent == nil {
		t.Fatal("observation omitted structured content")
	}
	var image []byte
	for _, content := range result.Content {
		if part, ok := content.(*mcp.ImageContent); ok {
			err := validateJPEG(part.Data)
			if image != nil || err != nil || part.MIMEType != "image/jpeg" {
				t.Fatal("observation must return at most one image with its correct MIME type")
			}
			image = part.Data
		}
	}
	return report, image
}

func waitAssertFrame(t *testing.T, report observationResult, returned []byte, frame sdkCapture) {
	t.Helper()
	digest := sha256.Sum256(frame.jpeg)
	if !bytes.Equal(returned, frame.jpeg) || report.Frame == nil || report.Frame.ID == "" || report.Frame.SHA256 != hex.EncodeToString(digest[:]) || report.Frame.ImageWidth != frame.width || report.Frame.ImageHeight != frame.height || report.Frame.AgeMS < 0 {
		t.Fatalf("returned frame metadata/image mismatch: %+v", report.Frame)
	}
}

func TestWaitToolSchemasFollowVisionConfiguration(t *testing.T) {
	for _, configured := range []bool{false, true, false} {
		options := mcpOptions{TesseractPath: "resolved-at-startup"}
		if configured {
			options.Vision = &visionClient{}
		}
		session := sdkConnect(t, newServer(t.Context(), options, unitCaller(func(context.Context, string, any, any) error {
			t.Error("tools/list called API")
			return nil
		})))
		result, err := session.client.ListTools(sdkContext(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		var inputTools int
		for _, tool := range result.Tools {
			inputTool := slices.Contains([]string{"type_text", "send_key", "send_key_sequence", "mouse_move", "mouse_click", "mouse_drag", "mouse_scroll"}, tool.Name)
			if inputTool {
				inputTools++
			}
			encoded, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			}
			if err := json.Unmarshal(encoded, &schema); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"wait_for", "wait_timeout_ms"} {
				if _, exists := schema.Properties[field]; exists != (configured && inputTool) {
					t.Errorf("%s advertises %s=%t with vision=%t", tool.Name, field, exists, configured)
				}
				if slices.Contains(schema.Required, field) {
					t.Errorf("%s requires optional %s", tool.Name, field)
				}
			}
		}
		if inputTools != 7 {
			t.Fatalf("found %d input tools, want 7", inputTools)
		}
	}
}

func TestWaitValidationSendsNoInput(t *testing.T) {
	for _, configured := range []bool{false, true} {
		var calls atomic.Int32
		options := mcpOptions{}
		if configured {
			options.Vision = &visionClient{}
		}
		session := sdkConnect(t, newServer(t.Context(), options, unitCaller(func(context.Context, string, any, any) error {
			calls.Add(1)
			return nil
		})))
		for _, tool := range []struct {
			name string
			args map[string]any
		}{
			{"type_text", map[string]any{"text": "fixture"}},
			{"send_key", map[string]any{"key": "enter"}},
			{"send_key_sequence", map[string]any{"steps": []any{map[string]any{"key": "enter"}}}},
			{"mouse_move", map[string]any{"x": 1, "y": 0, "relative": true}},
			{"mouse_click", map[string]any{}},
			{"mouse_drag", map[string]any{"start_x": 0, "start_y": 0, "end_x": 1, "end_y": 1}},
			{"mouse_scroll", map[string]any{"amount": 1}},
		} {
			invalid := []map[string]any{
				{"wait_timeout_ms": 100},
				{"wait_for": " "},
				{"wait_for": strings.Repeat("x", 2049)},
				{"wait_for": "condition", "wait_timeout_ms": 0},
				{"wait_for": "condition", "wait_timeout_ms": 60001},
			}
			if !configured {
				invalid = append(
					invalid,
					map[string]any{"wait_for": "condition"},
					map[string]any{"wait_for": nil},
					map[string]any{"wait_timeout_ms": nil},
				)
			}
			for _, wait := range invalid {
				args := make(map[string]any)
				for key, value := range tool.args {
					args[key] = value
				}
				for key, value := range wait {
					args[key] = value
				}
				result := sdkTool(t, session, tool.name, args, true)
				if !strings.Contains(sdkText(result), "wait") {
					t.Fatalf("%s failed after wait validation: %s", tool.name, sdkText(result))
				}
			}
		}
		if got := calls.Load(); got != 0 {
			t.Fatalf("invalid wait configuration made %d daemon calls", got)
		}
	}
}

func TestWaitRefreshesAfterPositiveInferenceAndCommitsReturnedCoordinates(t *testing.T) {
	for _, test := range []struct {
		name               string
		falseFirst, resize bool
	}{{name: "first true"}, {name: "false then true", falseFirst: true}, {name: "resized analysis original result", resize: true}} {
		t.Run(test.name, func(t *testing.T) {
			frames := []sdkCapture{{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}}
			if test.falseFirst {
				frames = append(frames, sdkCapture{jpeg: sdkJPEG(t, 7, 4), width: 7, height: 4, targetWidth: 21, targetHigh: 13})
			}
			if test.resize {
				frames[0] = sdkCapture{jpeg: sdkJPEG(t, 128, 72), width: 128, height: 72, targetWidth: 1920, targetHigh: 1080}
			}
			fresh := sdkCapture{jpeg: sdkJPEG(t, 11, 8), width: 11, height: 8, targetWidth: 31, targetHigh: 25}
			var checks atomic.Int32
			vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
				index := int(checks.Add(1)) - 1
				if index >= len(frames) {
					t.Error("unexpected extra predicate evaluation")
					http.Error(writer, "extra check", http.StatusBadRequest)
					return
				}
				checked := waitCheckedImage(t, request)
				if test.resize {
					config, _, err := image.DecodeConfig(bytes.NewReader(checked))
					if err != nil || config.Width != 64 || config.Height != 36 {
						t.Errorf("model image = %+v, %v", config, err)
					}
				} else if !bytes.Equal(checked, frames[index].jpeg) {
					t.Error("model checked a different image")
				}
				if index == len(frames)-1 {
					time.Sleep(25 * time.Millisecond)
					writeVisionResult(t, writer, `{"satisfied":true}`)
				} else {
					writeVisionResult(t, writer, `{"satisfied":false}`)
				}
			})
			if test.resize {
				vision.maxWidth = 64
			}
			var captures, inputs atomic.Int32
			caller := unitCaller(func(_ context.Context, method string, input, output any) error {
				if method == "capture_frame" {
					index := int(captures.Add(1)) - 1
					if inputs.Load() == 0 || index > len(frames) {
						t.Error("capture was not a fresh post-input candidate")
						return context.Canceled
					}
					if index == len(frames) {
						if checks.Load() != int32(len(frames)) {
							t.Error("refresh happened before inference completed")
						}
						return waitFrameReply(output, fresh)
					}
					return waitFrameReply(output, frames[index])
				}
				encoded, err := json.Marshal(input)
				if err != nil {
					return err
				}
				if bytes.Contains(encoded, []byte("wait_")) {
					t.Error("MCP wait options reached the daemon")
				}
				if method == "mouse_move" {
					var point struct{ X, Y int }
					if err := json.Unmarshal(encoded, &point); err != nil {
						return err
					}
					if point.X != fresh.targetWidth-1 || point.Y != fresh.targetHigh-1 {
						t.Errorf("committed coordinate mapping = %+v", point)
					}
				}
				inputs.Add(1)
				return unitAssign(output, map[string]bool{"sent": true})
			})
			session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: vision}, caller))
			result := sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "fixture condition"}, false)
			report, image := waitReadReport(t, result)
			if !report.Input.Sent || string(report.Input.Result) != `{"sent":true}` || report.Observation.Status != "condition_met" || report.Predicate.Satisfied == nil || !*report.Predicate.Satisfied || report.Predicate.Evaluations != len(frames) || checks.Load() != int32(len(frames)) {
				t.Fatalf("positive observation = %+v", report)
			}
			waitAssertFrame(t, report, image, fresh)
			checked := report
			checked.Frame = report.Predicate.Frame
			last := frames[len(frames)-1]
			waitAssertFrame(t, checked, last.jpeg, last)
			if captures.Load() != int32(len(frames)+1) || report.Frame.ID == report.Predicate.Frame.ID || report.Predicate.Frame.AgeMS < 25 || report.Predicate.Frame.AgeMS <= report.Frame.AgeMS {
				t.Fatalf("refresh did not separate returned image from earlier predicate: %+v, captures=%d", report, captures.Load())
			}
			sdkTool(t, session, "mouse_move", map[string]any{"x": fresh.width - 1, "y": fresh.height - 1}, false)
		})
	}
}

func TestWaitObservationFailuresPreserveSuccessfulInput(t *testing.T) {
	for _, test := range []struct {
		name, wantStatus string
		captureError     bool
		httpError        bool
	}{
		{name: "capture error", wantStatus: "capture_error", captureError: true},
		{name: "invalid model output", wantStatus: "invalid_output"},
		{name: "provider error", wantStatus: "analysis_error", httpError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				if test.httpError {
					http.Error(writer, "provider failure", http.StatusServiceUnavailable)
					return
				}
				writeVisionResult(t, writer, `{"satisfied":"true"}`)
			})
			frame := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
			var inputs atomic.Int32
			caller := unitCaller(func(_ context.Context, method string, _, output any) error {
				if method == "capture_frame" {
					if test.captureError {
						return errors.New("capture unavailable")
					}
					return waitFrameReply(output, frame)
				}
				inputs.Add(1)
				return unitAssign(output, map[string]bool{"sent": true})
			})
			session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: vision}, caller))
			report, image := waitReadReport(t, sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "condition"}, false))
			if !report.Input.Sent || string(report.Input.Result) != `{"sent":true}` || report.Observation.Status != test.wantStatus || report.Frame != nil || image != nil || inputs.Load() != 1 {
				t.Fatalf("observation failure lost input outcome: %+v", report)
			}
		})
	}
}

func TestWaitInputFailureDoesNotObserve(t *testing.T) {
	var calls atomic.Int32
	caller := unitCaller(func(_ context.Context, method string, _, _ any) error {
		calls.Add(1)
		if method != "send_key" {
			t.Errorf("failed input reached %s", method)
		}
		return errors.New("fixture input failure")
	})
	session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: &visionClient{}}, caller))
	result := sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "condition"}, true)
	if calls.Load() != 1 || !strings.Contains(sdkText(result), "fixture input failure") {
		t.Fatalf("input failure = %s, calls %d", sdkText(result), calls.Load())
	}
}

func TestWaitTimeoutPreservesInputAndLastCheckedFrame(t *testing.T) {
	first := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	newer := sdkCapture{jpeg: sdkJPEG(t, 7, 4), width: 7, height: 4, targetWidth: 21, targetHigh: 13}
	var checks atomic.Int32
	canceled := make(chan struct{})
	vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		if checks.Add(1) == 1 {
			writeVisionResult(t, writer, `{"satisfied":false}`)
			return
		}
		<-request.Context().Done()
		close(canceled)
	})
	var captures, inputs atomic.Int32
	caller := unitCaller(func(_ context.Context, method string, _, output any) error {
		if method == "capture_frame" {
			if captures.Add(1) == 1 {
				return waitFrameReply(output, first)
			}
			return waitFrameReply(output, newer)
		}
		inputs.Add(1)
		return unitAssign(output, map[string]bool{"sent": true})
	})
	session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: vision}, caller))
	result := sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "condition", "wait_timeout_ms": 200}, false)
	report, image := waitReadReport(t, result)
	if !report.Input.Sent || report.Observation.Status != "timeout" || report.Predicate.Satisfied == nil || *report.Predicate.Satisfied || report.Predicate.Evaluations != 2 || inputs.Load() != 1 {
		t.Fatalf("timeout lost successful input or checked predicate: %+v", report)
	}
	waitAssertFrame(t, report, image, first)
	if report.Predicate.Frame == nil || report.Frame.ID != report.Predicate.Frame.ID || captures.Load() != 2 {
		t.Fatalf("expired budget refreshed instead of returning the checked fallback: %+v, captures=%d", report, captures.Load())
	}
	<-canceled
	// The canceled second check must not establish the newer frame's coordinates.
	sdkTool(t, session, "mouse_move", map[string]any{"x": 6, "y": 3}, true)
	if inputs.Load() != 1 {
		t.Fatal("timeout committed an unchecked newer image")
	}
}

func TestWaitPeriodicallyRechecksUnchangedFrames(t *testing.T) {
	var checks, captures atomic.Int32
	var firstCompleted time.Time
	var mu sync.Mutex
	vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		if checks.Add(1) == 1 {
			writeVisionResult(t, writer, `{"satisfied":false}`)
			mu.Lock()
			firstCompleted = time.Now()
			mu.Unlock()
			return
		}
		mu.Lock()
		elapsed := time.Since(firstCompleted)
		mu.Unlock()
		if elapsed < 500*time.Millisecond {
			t.Errorf("unchanged frame rechecked after %s, before periodic interval", elapsed)
		}
		writeVisionResult(t, writer, `{"satisfied":true}`)
	})
	frame := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	caller := unitCaller(func(_ context.Context, method string, _, output any) error {
		if method == "capture_frame" {
			captures.Add(1)
			return waitFrameReply(output, frame)
		}
		return unitAssign(output, map[string]bool{"sent": true})
	})
	session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: vision}, caller))
	report, image := waitReadReport(t, sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "condition", "wait_timeout_ms": 3000}, false))
	if report.Observation.Status != "condition_met" || report.Predicate.Satisfied == nil || !*report.Predicate.Satisfied || report.Predicate.Evaluations != 2 || checks.Load() != 2 || captures.Load() < 3 {
		t.Fatalf("unchanged frames starved or bypassed the model gate: %+v, captures %d", report, captures.Load())
	}
	waitAssertFrame(t, report, image, frame)
}

func TestWaitCaptureChangeCannotCommitCheckedCoordinates(t *testing.T) {
	frame := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		close(entered)
		<-release
		writeVisionResult(t, writer, `{"satisfied":true}`)
	})
	t.Cleanup(unblock)
	var inputs atomic.Int32
	caller := unitCaller(func(_ context.Context, method string, _, output any) error {
		if method == "capture_frame" {
			return waitFrameReply(output, frame)
		}
		if method == "send_key" || method == "mouse_move" {
			inputs.Add(1)
		}
		return unitAssign(output, map[string]bool{"sent": true})
	})
	session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: vision}, caller))
	type outcome struct {
		result *mcp.CallToolResult
		err    error
	}
	done := make(chan outcome, 1)
	ctx := sdkContext(t)
	go func() {
		result, err := session.client.CallTool(ctx, &mcp.CallToolParams{Name: "send_key", Arguments: map[string]any{"key": "enter", "wait_for": "condition"}})
		done <- outcome{result, err}
	}()
	sdkReceive(t, entered)
	sdkTool(t, session, "set_capture_resolution", map[string]any{"width": 640, "height": 480}, false)
	unblock()
	finished := sdkReceive(t, done)
	if finished.err != nil || finished.result.IsError {
		t.Fatalf("observation call = %+v, %v", finished.result, finished.err)
	}
	report, image := waitReadReport(t, finished.result)
	if !report.Input.Sent || report.Observation.Status != "capture_changed" || report.Predicate.Satisfied != nil || report.Frame != nil || image != nil {
		t.Fatalf("configuration change restored old image: %+v", report)
	}
	sdkTool(t, session, "mouse_move", map[string]any{"x": 0, "y": 0}, true)
	if inputs.Load() != 1 {
		t.Fatal("invalidated observation restored absolute coordinates")
	}
}

func TestWaitSerializesSessionInputAndCancelsQueuedAction(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		close(entered)
		<-release
		writeVisionResult(t, writer, `{"satisfied":true}`)
	})
	t.Cleanup(unblock)
	frame := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	var mu sync.Mutex
	var keys []string
	caller := unitCaller(func(_ context.Context, method string, input, output any) error {
		if method == "capture_frame" {
			return waitFrameReply(output, frame)
		}
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		var key struct{ Key string }
		if err := json.Unmarshal(data, &key); err != nil {
			return err
		}
		mu.Lock()
		keys = append(keys, key.Key)
		mu.Unlock()
		return unitAssign(output, map[string]bool{"sent": true})
	})
	server := newServer(t.Context(), mcpOptions{Vision: vision}, caller)
	queued, queueFinished := make(chan struct{}), make(chan struct{})
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			if params, ok := request.GetParams().(*mcp.CallToolParamsRaw); ok && method == "tools/call" && strings.Contains(string(params.Arguments), `"b"`) {
				close(queued)
				defer close(queueFinished)
			}
			return next(ctx, method, request)
		}
	})
	first, independent := sdkConnect(t, server), sdkConnect(t, server)
	initial := make(chan error, 1)
	ctx := sdkContext(t)
	go func() {
		result, err := first.client.CallTool(ctx, &mcp.CallToolParams{Name: "send_key", Arguments: map[string]any{"key": "a", "wait_for": "condition"}})
		if err == nil && result.IsError {
			err = context.Canceled
		}
		initial <- err
	}()
	sdkReceive(t, entered)
	queuedCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	queuedDone := make(chan error, 1)
	go func() {
		_, err := first.client.CallTool(queuedCtx, &mcp.CallToolParams{Name: "send_key", Arguments: map[string]any{"key": "b"}})
		queuedDone <- err
	}()
	sdkReceive(t, queued)
	// Another session can still act while the first session waits on its model.
	sdkTool(t, independent, "send_key", map[string]any{"key": "c"}, false)
	cancel()
	if err := sdkReceive(t, queuedDone); err == nil {
		t.Fatal("queued action ignored cancellation")
	}
	sdkReceive(t, queueFinished)
	unblock()
	if err := sdkReceive(t, initial); err != nil {
		t.Fatalf("initial observation = %v", err)
	}
	sdkTool(t, first, "send_key", map[string]any{"key": "d"}, false)
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(keys, "") != "acd" {
		t.Fatalf("session serialization/cancellation sent keys %v", keys)
	}
}

func TestWaitActiveCancellationPreservesScreenshotState(t *testing.T) {
	for _, mode := range []string{"request", "lifetime"} {
		for _, priorImage := range []bool{false, true} {
			name := mode + "/no prior image"
			if priorImage {
				name = mode + "/prior image"
			}
			t.Run(name, func(t *testing.T) {
				entered, canceled, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
				vision := testVisionClient(t, func(_ http.ResponseWriter, request *http.Request) {
					_, _ = io.Copy(io.Discard, request.Body)
					close(entered)
					<-request.Context().Done()
					close(canceled)
				})
				prior := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
				candidate := sdkCapture{jpeg: sdkJPEG(t, 7, 4), width: 7, height: 4, targetWidth: 21, targetHigh: 13}
				var captures, inputs atomic.Int32
				lifetime, stop := context.WithCancel(t.Context())
				defer stop()
				owner := &toolServer{lifetime: lifetime, options: mcpOptions{Vision: vision}, sessions: make(map[*mcp.ServerSession]*screenState), instance: "fixture"}
				owner.caller = unitCaller(func(_ context.Context, method string, _, output any) error {
					if method == "capture_frame" {
						if captures.Add(1) == 1 && priorImage {
							return waitFrameReply(output, prior)
						}
						return waitFrameReply(output, candidate)
					}
					inputs.Add(1)
					return unitAssign(output, map[string]bool{"sent": true})
				})
				server := mcp.NewServer(&mcp.Implementation{Name: "wait-cancellation-test", Version: "test"}, nil)
				addTool(server, owner, "send_key", "Fixture input", false, owner.sendKey)
				addTool(server, owner, "capture_screen", "Fixture capture", true, owner.captureScreen)
				server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
					return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
						if params, ok := request.GetParams().(*mcp.CallToolParamsRaw); ok && method == "tools/call" && params.Name == "send_key" {
							defer close(finished)
						}
						return next(ctx, method, request)
					}
				})
				session := sdkConnect(t, server)
				if priorImage {
					sdkTool(t, session, "capture_screen", map[string]any{}, false)
				}
				ctx, cancel := context.WithCancel(sdkContext(t))
				defer cancel()
				type outcome struct {
					result *mcp.CallToolResult
					err    error
				}
				done := make(chan outcome, 1)
				go func() {
					result, err := session.client.CallTool(ctx, &mcp.CallToolParams{Name: "send_key", Arguments: map[string]any{"key": "enter", "wait_for": "condition"}})
					done <- outcome{result, err}
				}()
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("wait did not start provider request")
				}
				if mode == "request" {
					cancel()
				} else {
					stop()
				}
				for _, signal := range []<-chan struct{}{canceled, finished} {
					sdkReceive(t, signal)
				}
				completed := sdkReceive(t, done)
				if mode == "request" && !errors.Is(completed.err, context.Canceled) {
					t.Fatalf("request cancellation = %+v, %v", completed.result, completed.err)
				}
				if mode == "lifetime" && (completed.err != nil || completed.result == nil || !completed.result.IsError) {
					t.Fatalf("lifetime cancellation = %+v, %v", completed.result, completed.err)
				}
				owner.mu.Lock()
				defer owner.mu.Unlock()
				for _, state := range owner.sessions {
					dimensions, err := state.snapshot()
					if priorImage && (err != nil || dimensions != (screenDimensions{5, 3, 9, 7, nil})) {
						t.Fatalf("cancellation changed prior coordinates: %+v, %v", dimensions, err)
					}
					if !priorImage && err == nil {
						t.Fatal("cancellation installed unchecked screenshot coordinates")
					}
				}
				if len(owner.sessions) != 1 || inputs.Load() != 1 {
					t.Fatalf("cancellation lost session or replayed input: %d sessions, %d inputs", len(owner.sessions), inputs.Load())
				}
			})
		}
	}
}

type waitRoundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip waitRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

type waitDeadlineReader struct {
	ctx context.Context
	io.Reader
}

func (reader waitDeadlineReader) Read(data []byte) (int, error) {
	<-reader.ctx.Done()
	return reader.Reader.Read(data)
}

func TestWaitAppliesObservationBudgetToCapture(t *testing.T) {
	for name, explicit := range map[string]bool{"default": false, "explicit": true} {
		t.Run(name, func(t *testing.T) {
			budget := 15 * time.Second
			args := map[string]any{"key": "enter", "wait_for": "condition"}
			if explicit {
				budget = 12 * time.Second
				args["wait_timeout_ms"] = 12000
			}
			var inputs, captures atomic.Int32
			caller := unitCaller(func(ctx context.Context, method string, _, output any) error {
				if method != "capture_frame" {
					inputs.Add(1)
					return unitAssign(output, map[string]bool{"sent": true})
				}
				captures.Add(1)
				deadline, ok := ctx.Deadline()
				if remaining := time.Until(deadline); !ok || remaining > budget || remaining < budget-time.Second {
					t.Errorf("capture observation budget = %v, has deadline = %t; want %v", remaining, ok, budget)
				}
				return errors.New("fixture capture stopped")
			})
			session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: &visionClient{}}, caller))
			report, _ := waitReadReport(t, sdkTool(t, session, "send_key", args, false))
			if !report.Input.Sent || report.Observation.Status != "capture_error" || inputs.Load() != 1 || captures.Load() != 1 {
				t.Fatalf("observation lost/replayed input or retried capture: %+v; inputs=%d captures=%d", report, inputs.Load(), captures.Load())
			}
		})
	}
}

func TestWaitRejectsPositiveResponseAfterObservationDeadline(t *testing.T) {
	vision := &visionClient{model: "fixture-model", endpoint: "http://fixture.invalid/chat/completions", maxWidth: 960}
	vision.http = &http.Client{Transport: waitRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		body := `{"choices":[{"finish_reason":"stop","message":{"content":"{\"satisfied\":true}"}}]}`
		return &http.Response{
			StatusCode: http.StatusOK, Header: make(http.Header), Request: request,
			Body: io.NopCloser(waitDeadlineReader{ctx: request.Context(), Reader: strings.NewReader(body)}),
		}, nil
	})}
	frame := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	caller := unitCaller(func(_ context.Context, method string, _, output any) error {
		if method == "capture_frame" {
			return waitFrameReply(output, frame)
		}
		return unitAssign(output, map[string]bool{"sent": true})
	})
	session := sdkConnect(t, newServer(t.Context(), mcpOptions{Vision: vision}, caller))
	report, image := waitReadReport(t, sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "condition", "wait_timeout_ms": 50}, false))
	if !report.Input.Sent || report.Observation.Status != "timeout" || report.Predicate.Evaluations != 1 || report.Predicate.Satisfied != nil || report.Frame != nil || image != nil {
		t.Fatalf("late positive response was accepted: %+v", report)
	}
}

func TestWaitRefreshFailureReturnsCheckedFallback(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "capture error"
		if deadline {
			name = "remaining budget expires"
		}
		t.Run(name, func(t *testing.T) {
			frame := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
			var captures, checks atomic.Int32
			vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
				if !bytes.Equal(waitCheckedImage(t, request), frame.jpeg) {
					t.Error("helper did not receive the earlier screenshot")
				}
				checks.Add(1)
				time.Sleep(30 * time.Millisecond)
				writeVisionResult(t, writer, `{"satisfied":true}`)
			})
			state := &screenState{}
			owner := &toolServer{options: mcpOptions{Vision: vision}, sessions: map[*mcp.ServerSession]*screenState{nil: state}, instance: "fixture"}
			const budgetMS = int64(150)
			owner.caller = unitCaller(func(ctx context.Context, method string, _, output any) error {
				if method != "capture_frame" {
					t.Fatalf("unexpected method %s", method)
				}
				if captures.Add(1) == 1 {
					return waitFrameReply(output, frame)
				}
				end, ok := ctx.Deadline()
				if !ok || time.Until(end) > (time.Duration(budgetMS)-20)*time.Millisecond {
					t.Error("refresh did not use the budget remaining after inference")
				}
				if deadline {
					<-ctx.Done()
					return ctx.Err()
				}
				return errors.New("fixture refresh unavailable")
			})
			condition, budget := "condition", budgetMS
			started := time.Now()
			result, _, err := owner.observe(t.Context(), &mcp.CallToolRequest{}, waitInput{WaitFor: &condition, WaitTimeoutMS: &budget}, textResult(`{"sent":true}`), 0)
			if err != nil {
				t.Fatal(err)
			}
			report, image := waitReadReport(t, result)
			waitAssertFrame(t, report, image, frame)
			if report.Observation.Status != "capture_error" || !strings.Contains(report.Observation.Detail, "refresh screenshot:") || report.Predicate.Satisfied == nil || !*report.Predicate.Satisfied || report.Predicate.Frame == nil || report.Frame.ID != report.Predicate.Frame.ID || captures.Load() != 2 || checks.Load() != 1 {
				t.Fatalf("refresh failure lost checked fallback or repeated work: %+v, captures=%d checks=%d", report, captures.Load(), checks.Load())
			}
			if elapsed := time.Since(started); elapsed > time.Second {
				t.Fatalf("refresh exceeded the observation budget: %s", elapsed)
			}
			if got, err := state.snapshot(); err != nil || got != (screenDimensions{5, 3, 9, 7, nil}) {
				t.Fatalf("fallback coordinates = %+v, %v", got, err)
			}
		})
	}
}

func TestWaitCancellationAndCaptureChangeDuringRefresh(t *testing.T) {
	for _, canceled := range []bool{true, false} {
		name := "capture setting changed"
		if canceled {
			name = "parent canceled"
		}
		t.Run(name, func(t *testing.T) {
			checked := sdkCapture{jpeg: unitJPEG(t), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
			fresh := sdkCapture{jpeg: sdkJPEG(t, 11, 8), width: 11, height: 8, targetWidth: 31, targetHigh: 25}
			var captures, checks atomic.Int32
			vision := testVisionClient(t, func(writer http.ResponseWriter, request *http.Request) {
				_, _ = io.Copy(io.Discard, request.Body)
				checks.Add(1)
				writeVisionResult(t, writer, `{"satisfied":true}`)
			})
			prior := screenDimensions{3, 2, 6, 4, nil}
			state := &screenState{dimensions: prior}
			owner := &toolServer{options: mcpOptions{Vision: vision}, sessions: map[*mcp.ServerSession]*screenState{nil: state}, instance: "fixture"}
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			t.Cleanup(unblock)
			owner.caller = unitCaller(func(ctx context.Context, method string, _, output any) error {
				if method != "capture_frame" {
					t.Fatalf("unexpected method %s", method)
				}
				if captures.Add(1) == 1 {
					return waitFrameReply(output, checked)
				}
				close(entered)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					return waitFrameReply(output, fresh)
				}
			})
			type outcome struct {
				result *mcp.CallToolResult
				err    error
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan outcome, 1)
			go func() {
				condition := "condition"
				result, _, err := owner.observe(ctx, &mcp.CallToolRequest{}, waitInput{WaitFor: &condition}, textResult(`{"sent":true}`), 0)
				done <- outcome{result, err}
			}()
			sdkReceive(t, entered)
			if canceled {
				cancel()
			} else {
				state.invalidate()
				unblock()
			}
			finished := sdkReceive(t, done)
			if canceled {
				if !errors.Is(finished.err, context.Canceled) || finished.result != nil {
					t.Fatalf("canceled refresh returned an image: %+v, %v", finished.result, finished.err)
				}
				if got, err := state.snapshot(); err != nil || got != prior {
					t.Fatalf("canceled refresh changed prior coordinates: %+v, %v", got, err)
				}
			} else {
				if finished.err != nil {
					t.Fatal(finished.err)
				}
				report, image := waitReadReport(t, finished.result)
				if report.Observation.Status != "capture_changed" || report.Frame != nil || report.Predicate.Frame != nil || report.Predicate.Satisfied != nil || image != nil {
					t.Fatalf("capture change during refresh retained invalid image/predicate: %+v", report)
				}
				if _, err := state.snapshot(); err == nil {
					t.Fatal("capture change during refresh restored screenshot coordinates")
				}
			}
			if captures.Load() != 2 || checks.Load() != 1 {
				t.Fatalf("refresh repeated capture/inference: captures=%d checks=%d", captures.Load(), checks.Load())
			}
		})
	}
}

func TestVisualChangeThreshold(t *testing.T) {
	if visualChange([]byte{20, 20}, []byte{32, 8}) || !visualChange([]byte{20, 20}, []byte{33, 20}) || !visualChange([]byte{20}, []byte{20, 20}) {
		t.Fatal("visual gate did not honor absolute delta threshold and dimensions")
	}
}
