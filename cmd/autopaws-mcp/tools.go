package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type apiCaller interface {
	Call(context.Context, string, any, any) error
}

type toolServer struct {
	lifetime     context.Context
	options      mcpOptions
	caller       apiCaller
	mu           sync.Mutex
	sessions     map[*mcp.ServerSession]*screenState
	instance     string
	observations atomic.Uint64
}

type textInput struct {
	waitInput
	Text string `json:"text" jsonschema:"Text to type. Characters unavailable in the configured autopaws map are rejected before typing."`
	Raw  bool   `json:"raw,omitempty" jsonschema:"Type braces literally instead of interpreting key tags. Default false."`
}

type keyInput struct {
	waitInput
	Key       string   `json:"key" jsonschema:"Named key such as enter, escape, f1, a, or a 0x-prefixed HID keycode."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Modifiers such as ctrl, shift, alt, or super."`
}

type keyStepInput struct {
	Key       string   `json:"key" jsonschema:"Named key or 0x-prefixed HID keycode."`
	Modifiers []string `json:"modifiers,omitempty" jsonschema:"Modifiers such as ctrl, shift, alt, or super."`
	DelayMS   *int64   `json:"delay_ms,omitempty" jsonschema:"Delay after this key in milliseconds, 0 through 60000."`
}

type sequenceInput struct {
	waitInput
	Steps          []keyStepInput `json:"steps" jsonschema:"Complete sequence, at most 4096 steps. Every step is validated before typing."`
	DefaultDelayMS *int64         `json:"default_delay_ms,omitempty" jsonschema:"Default delay after each key in milliseconds, 0 through 60000. Default 100."`
}

type moveInput struct {
	waitInput
	X        int  `json:"x" jsonschema:"Screenshot x pixel, or signed horizontal delta when relative is true."`
	Y        int  `json:"y" jsonschema:"Screenshot y pixel, or signed vertical delta when relative is true."`
	Relative bool `json:"relative,omitempty" jsonschema:"Use unscaled relative deltas, each -127 through 127. Default false."`
}

type clickInput struct {
	waitInput
	Button     string `json:"button,omitempty" jsonschema:"left, right, or middle. Default left."`
	X          *int   `json:"x,omitempty" jsonschema:"Optional screenshot x pixel. Supply both x and y."`
	Y          *int   `json:"y,omitempty" jsonschema:"Optional screenshot y pixel. Supply both x and y."`
	ButtonMode string `json:"button_mode,omitempty" jsonschema:"absolute or relative. Omit to use this session's OS setup default, or the daemon default before OS setup."`
}

type dragInput struct {
	waitInput
	StartX     int    `json:"start_x" jsonschema:"Start x pixel in the latest screenshot."`
	StartY     int    `json:"start_y" jsonschema:"Start y pixel in the latest screenshot."`
	EndX       int    `json:"end_x" jsonschema:"End x pixel in the latest screenshot."`
	EndY       int    `json:"end_y" jsonschema:"End y pixel in the latest screenshot."`
	Button     string `json:"button,omitempty" jsonschema:"left, right, or middle. Default left."`
	ButtonMode string `json:"button_mode,omitempty" jsonschema:"absolute or relative. Omit to use this session's OS setup default, or the daemon default before OS setup."`
}

type scrollInput struct {
	waitInput
	Amount int `json:"amount" jsonschema:"Signed wheel amount, clamped by the daemon to -127 through 127."`
}

type captureDeviceInput struct {
	Device string `json:"device" jsonschema:"Capture device path such as /dev/video0, macOS avfoundation:NAME, or Windows dshow:SELECTOR from list_capture_devices. Numeric indexes are not supported."`
}

type captureResolutionInput struct {
	Width  uint32 `json:"width" jsonschema:"Positive capture width in pixels."`
	Height uint32 `json:"height" jsonschema:"Positive capture height in pixels."`
}

type keyboardLayoutInput struct {
	Layout string `json:"layout" jsonschema:"Autopaws text map name: us104, uk105, de105, fr105, jp106, se105, or a custom name from the daemon's configured layouts directory."`
}

const displayGuidance = " If movement disagrees with the image, stop positioned clicks/drags and inspect get_mouse_mapping and the target's display geometry."

func newServer(lifetime context.Context, options mcpOptions, caller apiCaller) *mcp.Server {
	owner := &toolServer{lifetime: lifetime, options: options, caller: caller, sessions: make(map[*mcp.ServerSession]*screenState), instance: rand.Text()}
	instructions := setupInstructions
	if options.Vision != nil {
		instructions += " For setup waits, require condition_met and inspect the returned image; otherwise stop without replaying input."
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "autopaws-mcp", Version: options.Version}, &mcp.ServerOptions{Logger: options.Logger, Instructions: instructions})
	addTool(server, owner, "setup", "Start here: require capture primary/main or mirrored, confirm the target OS once, then follow its setup checklist. Guidance only; browser styling does not identify the OS.", true, owner.setupGuide(setupChecklist, "", ""))
	addTool(server, owner, "setup_windows", "Confirmed Windows: verify terminal and keyboard, then call setup_windows_displays. Sends no target input.", false, owner.setupGuide(setupWindows, "relative", "powershell"))
	addTool(server, owner, "setup_linux", "Confirmed Linux: verify terminal and keyboard, query session type, then follow its X11 or Wayland checklist. Sends no target input.", false, owner.setupGuide(setupLinux, "relative", "posix"))
	addTool(server, owner, "setup_macos", "Confirmed macOS: verify terminal and keyboard, then call setup_macos_displays. Sends no target input.", false, owner.setupGuide(setupMacOS, "absolute", "posix"))
	addTool(server, owner, "setup_windows_displays", "After Windows typing verification: collect display geometry, then call setup_pointer. Checklist only; no device calls or state changes.", true, owner.setupGuide(setupWindowsDisplays, "", ""))
	addTool(server, owner, "setup_macos_displays", "After macOS typing verification: collect display geometry, then call setup_pointer. Checklist only; no device calls or state changes.", true, owner.setupGuide(setupMacOSDisplays, "", ""))
	addTool(server, owner, "setup_linux_wayland", "After the Linux session query: choose the GNOME checklist or already-visible settings/user geometry, then continue forward. Checklist only; no device calls or state changes.", true, owner.setupGuide(setupLinuxWayland, "", ""))
	addTool(server, owner, "setup_linux_gnome_wayland", "With a current screenshot and verified GNOME terminal: check native pixels and collect geometry, then call setup_pointer. Guidance only; sends no input.", true, owner.setupLinuxGNOMEGuide)
	addTool(server, owner, "setup_linux_x11", "Confirmed X11 with verified typing: collect xrandr geometry, then call setup_pointer. Checklist only; no device calls or state changes.", true, owner.setupGuide(setupLinuxX11, "", ""))
	addTool(server, owner, "setup_pointer", "Final checklist: apply only necessary geometry changes and verify two cursor positions before click/drag tests and application work. Guidance only; no device calls or state changes.", true, owner.setupGuide(setupPointer, "", ""))
	addTool(server, owner, "type_text", "Type text on the target keyboard. The entire text is validated against the configured autopaws keyboard map before input. By default {enter} and {ctrl+c} are key tags; raw types braces literally.", false, owner.typeText)
	addTool(server, owner, "send_key", "Press and release one named key or 0x-prefixed HID keycode, with optional ctrl, shift, alt or super modifiers.", false, owner.sendKey)
	addTool(server, owner, "send_key_sequence", "Send one atomic keyboard sequence of at most 4096 steps. The complete sequence is validated first. Step delays default to 100 ms and may be 0 through 60000 ms.", false, owner.sendKeySequence)
	addTool(server, owner, "mouse_move", "Move the target pointer. Absolute x/y are integer pixels in this session's latest successful capture_screen image; capture first. Relative deltas are unchanged and each must be -127 through 127."+displayGuidance, false, owner.mouseMove)
	addTool(server, owner, "mouse_click", "Click left, right or middle (default left). Optional x and y are pixels in this session's latest successful capture_screen; supply both. A click at the current pointer needs no screenshot. button_mode overrides the OS setup or daemon default."+displayGuidance, false, owner.mouseClick)
	addTool(server, owner, "mouse_drag", "Drag in one atomic daemon action, with 50 ms after button down and after the move. Both endpoints are pixels in this session's latest successful capture_screen image. Default button left; button_mode overrides the OS setup or daemon default."+displayGuidance, false, owner.mouseDrag)
	addTool(server, owner, "mouse_scroll", "Scroll the target's wheel by a signed amount, clamped to -127 through 127.", false, owner.mouseScroll)
	addTool(server, owner, "capture_screen", "Capture the current screen with its native width and height. Establishes this session's pixel coordinates for later absolute mouse actions."+displayGuidance, true, owner.captureScreen)
	addTool(server, owner, "get_mouse_mapping", "Read the shared KVM mouse mapping, mode, revision, configured geometry and readiness. Unconfigured geometry differs from a configured zero origin."+mappingGuidance, true, owner.getMouseMapping)
	addTool(server, owner, "set_mouse_mapping", "Select legacy/extended mode or set display and full desktop-span geometry. Origins default to zero; all dimensions are required and use the same desktop units. The KVM validates and applies the mapping to subsequent mouse actions. This invalidates this session's screenshot coordinates."+mappingGuidance, false, owner.setMouseMapping)
	addTool(server, owner, "reset_mouse_mapping", "Clear configured geometry, retaining the current mode. Extended becomes not ready; explicitly set mode=legacy to restore identity. Releases held mouse input and invalidates this session's screenshot coordinates.", false, owner.resetMouseMapping)
	addTool(server, owner, "get_device_info", "Read daemon configuration, capture information and the configured autopaws keyboard map. Does not detect the target OS or its active keyboard layout.", true, owner.deviceInfo)
	addTool(server, owner, "list_capture_devices", "List capture devices available to the daemon.", true, owner.listCaptureDevices)
	addTool(server, owner, "list_keyboard_layouts", "List built-in/custom autopaws text maps and the configured selection, not the target's active keyboard layout. Entries report source and load errors; no settings change.", true, owner.listKeyboardLayouts)
	addTool(server, owner, "set_capture_device", "Select a capture device by path. Every attempt invalidates this session's screenshot coordinates, including failed attempts; capture_screen again before absolute mouse input.", false, owner.setCaptureDevice)
	addTool(server, owner, "set_capture_resolution", "Set a positive capture width and height. Every attempt invalidates this session's screenshot coordinates, including failed attempts; capture_screen again before absolute mouse input.", false, owner.setCaptureResolution)
	addTool(server, owner, "set_keyboard_layout", "Select the autopaws text map used by subsequent keyboard actions without restarting or reconnecting. Use list_keyboard_layouts to discover names. This runtime setting does not change the target OS input source or screenshot coordinates; restart restores the configured startup layout. Selecting the same name reloads its file. Use sequential requests through one MCP connection.", false, owner.setKeyboardLayout)
	if options.TesseractPath != "" {
		addTool(server, owner, "get_screen_text", "Read text with local Tesseract from a required region in screenshot pixels. Choose the text area, not the whole desktop. Language defaults to eng; combinations such as eng+swe need matching traineddata. Does not establish screenshot coordinates for mouse actions.", true, owner.getScreenText)
		addTool(server, owner, "calibrate_keyboard", "Match a built-in keyboard map with two exact Tesseract eng probes. Run this call by itself. Requires a visible, focused empty terminal prompt in the screen's top half. Finds the changed input area automatically; no bounding box needed. Clears with End then Ctrl+Home (PowerShell) or Ctrl+U (POSIX), verifies clearing, never presses Enter; restores the original map on failure. Custom maps require manual verification. Does not detect the target OS.", false, owner.calibrateKeyboard)
		addTool(server, owner, "execute_and_read", "Type command plus Enter, wait, then OCR its output in a required screenshot-pixel region. Verify terminal focus and keyboard mapping first. Wait defaults to 1 second (0 through 60); a fresh frame does not prove completion. Language defaults to eng; other languages need traineddata. Does not establish screenshot coordinates.", false, owner.executeAndRead)
	}
	return server
}

func addTool[In any](server *mcp.Server, owner *toolServer, name, description string, readOnly bool, handle func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, error)) {
	tool := &mcp.Tool{Name: name, Description: description}
	if owner.options.Vision == nil {
		schema, err := jsonschema.For[In](nil)
		if err != nil {
			panic(err)
		}
		delete(schema.Properties, "wait_for")
		delete(schema.Properties, "wait_timeout_ms")
		tool.InputSchema = schema
	}
	if readOnly {
		tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
	}
	mcp.AddTool(server, tool, func(ctx context.Context, request *mcp.CallToolRequest, input In) (*mcp.CallToolResult, any, error) {
		ctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(owner.lifetime, cancel)
		defer stop()
		defer cancel()
		if owner.lifetime.Err() != nil {
			cancel()
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		var wait waitInput
		waitParams, inputTool := any(&input).(interface{ takeWait() waitInput })
		if inputTool {
			wait = waitParams.takeWait()
			if err := validateWait(wait); err != nil {
				return nil, nil, err
			}
		}
		if inputTool || name == "execute_and_read" || name == "set_keyboard_layout" {
			state := owner.state(request.Session)
			unlock, err := state.lockAction(ctx)
			if err != nil {
				return nil, nil, err
			}
			defer unlock()
		}
		started := time.Now()
		result, err := handle(ctx, request, input)
		if err == nil && wait.WaitFor != nil {
			return owner.observe(ctx, request, wait, result, time.Since(started))
		}
		return result, nil, err
	})
}

func (owner *toolServer) state(session *mcp.ServerSession) *screenState {
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if state := owner.sessions[session]; state != nil {
		return state
	}
	state := &screenState{}
	owner.sessions[session] = state
	go func() {
		_ = session.Wait()
		owner.mu.Lock()
		delete(owner.sessions, session)
		owner.mu.Unlock()
	}()
	return state
}

func (owner *toolServer) call(ctx context.Context, method string, input any) (*mcp.CallToolResult, error) {
	var result json.RawMessage
	if err := owner.caller.Call(ctx, method, input, &result); err != nil {
		return nil, err
	}
	return textResult(string(result)), nil
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func (owner *toolServer) typeText(ctx context.Context, _ *mcp.CallToolRequest, input textInput) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "type_text", input)
}

func (owner *toolServer) sendKey(ctx context.Context, _ *mcp.CallToolRequest, input keyInput) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "send_key", input)
}

func (owner *toolServer) sendKeySequence(ctx context.Context, _ *mcp.CallToolRequest, input sequenceInput) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "send_key_sequence", input)
}

func (owner *toolServer) mouseScroll(ctx context.Context, _ *mcp.CallToolRequest, input scrollInput) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "mouse_scroll", input)
}

func (owner *toolServer) deviceInfo(ctx context.Context, _ *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "get_device_info", input)
}

func (owner *toolServer) listCaptureDevices(ctx context.Context, _ *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "list_capture_devices", input)
}

func (owner *toolServer) listKeyboardLayouts(ctx context.Context, _ *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "list_keyboard_layouts", input)
}

func (owner *toolServer) setCaptureDevice(ctx context.Context, request *mcp.CallToolRequest, input captureDeviceInput) (*mcp.CallToolResult, error) {
	state := owner.state(request.Session)
	state.invalidate()
	defer state.invalidate()
	return owner.call(ctx, "set_capture_device", input)
}

func (owner *toolServer) setCaptureResolution(ctx context.Context, request *mcp.CallToolRequest, input captureResolutionInput) (*mcp.CallToolResult, error) {
	state := owner.state(request.Session)
	state.invalidate()
	defer state.invalidate()
	return owner.call(ctx, "set_capture_resolution", input)
}

func (owner *toolServer) setKeyboardLayout(ctx context.Context, _ *mcp.CallToolRequest, input keyboardLayoutInput) (*mcp.CallToolResult, error) {
	return owner.call(ctx, "set_keyboard_layout", input)
}
