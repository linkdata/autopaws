package main

import (
	"context"
	"errors"
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/linkdata/autopaws/apiclient"
	"github.com/linkdata/autopaws/apiwire"
)

func TestSetupChecklistsFormForwardFlow(t *testing.T) {
	for name, options := range setupTestOptions() {
		t.Run(name, func(t *testing.T) { checkSetupFlow(t, options) })
	}
}

func setupTestOptions() map[string]mcpOptions {
	return map[string]mcpOptions{
		"default": {}, "vision": {Vision: &visionClient{}},
	}
}

func setupTestSession(t *testing.T, options mcpOptions) sdkSession {
	t.Helper()
	capture := sdkCapture{jpeg: sdkJPEG(t, 5, 3), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	capturePending := true
	server := newServer(t.Context(), options, unitCaller(func(_ context.Context, method string, _ any, output any) error {
		if method == "capture_frame" && capturePending {
			capturePending = false
			return waitFrameReply(output, capture)
		}
		t.Error("setup checklist called the KVM API")
		return errors.New("setup must not query devices or send target input")
	}))
	session := sdkConnect(t, server)
	sdkTool(t, session, "capture_screen", map[string]any{}, false)
	return session
}

func checkSetupFlow(t *testing.T, options mcpOptions) {
	t.Helper()
	session := setupTestSession(t, options)
	instructions := session.client.InitializeResult().Instructions
	if !strings.Contains(instructions, "setup") || !strings.Contains(instructions, "Do not add manual sleeps between input and observation.") {
		t.Fatal("missing setup entry or post-input delay instructions")
	}
	if options.Vision != nil && (!strings.Contains(instructions, "require condition_met") || !strings.Contains(instructions, "inspect the returned image") || !strings.Contains(instructions, "stop without replaying input")) {
		t.Error("Vision setup must check the condition and image without replaying input on failure")
	}
	texts := make(map[string]string)
	checklistLine := regexp.MustCompile(`(?m)^([0-9]+)\. `)
	marker := regexp.MustCompile(`@[a-z][a-z0-9_]*@`)
	for name, limit := range map[string]int{
		"setup":         80,
		"setup_windows": 250, "setup_linux": 250, "setup_macos": 250,
		"setup_windows_displays": 200, "setup_macos_displays": 200,
		"setup_linux_wayland": 200, "setup_linux_gnome_wayland": 200, "setup_linux_x11": 200,
		"setup_pointer": 270,
	} {
		text := sdkText(sdkTool(t, session, name, map[string]any{}, false))
		texts[name] = text
		if words := len(strings.Fields(text)); words > limit {
			t.Errorf("%s has %d words; limit %d", name, words, limit)
		}
		steps := checklistLine.FindAllStringSubmatch(text, -1)
		if len(steps) < 2 || strings.Contains(text, "- [ ]") {
			t.Errorf("%s must return numbered instructions", name)
		}
		for i, step := range steps {
			if step[1] != strconv.Itoa(i+1) {
				t.Errorf("%s step %s is out of order; want %d", name, step[1], i+1)
			}
		}
		if unresolved := marker.FindString(text); unresolved != "" {
			t.Errorf("%s contains unresolved marker %s", name, unresolved)
		}
		if !strings.Contains(text, "Run calls sequentially and await each result.") || (options.Vision != nil && (!strings.Contains(text, "wait_for: require condition_met") || !strings.Contains(text, "stop without replaying input"))) {
			t.Errorf("%s must return its sequential-call and applicable wait-failure rules", name)
		}
		hasWait := strings.Contains(text, `"wait_for":`)
		wantWait := options.Vision != nil && name != "setup" && name != "setup_linux_wayland" && name != "setup_pointer"
		if hasWait != wantWait {
			t.Errorf("%s wait_for presence = %t, want %t", name, hasWait, wantWait)
		}
		if strings.Contains(text, "Natural scrolling") != (name == "setup_macos") {
			t.Errorf("%s has unexpected Natural scrolling guidance", name)
		}
	}
	if !strings.Contains(texts["setup_macos"], "positive mouse_scroll amounts scroll down and negative amounts scroll up") {
		t.Error("macOS setup must describe the Natural scrolling wheel directions")
	}
	root := texts["setup"]
	capture := strings.Index(root, "capture_screen")
	prerequisite := strings.Index(root, "Confirm capture primary/main or mirrored")
	if capture < 0 || prerequisite <= capture || prerequisite >= strings.Index(root, "setup_linux") || !strings.Contains(root, "already-visible Display settings or the user") || !strings.Contains(root, "do not navigate yet") {
		t.Error("setup must capture first, then confirm primary/main or mirrored from visible evidence before navigation or OS setup")
	}
	edges := make(map[string][]string)
	refs := regexp.MustCompile(`\b(setup_[a-z0-9_]+)\(\{\}\)`)
	rootCall := regexp.MustCompile(`(?i)(?:\bcall\s+setup\b|\bsetup\s*\()`)
	for name, text := range texts {
		for _, call := range refs.FindAllStringSubmatch(text, -1) {
			edges[name] = append(edges[name], call[1])
		}
		if rootCall.MatchString(text) {
			edges[name] = append(edges[name], "setup")
		}
		for _, next := range edges[name] {
			if _, exists := texts[next]; !exists {
				t.Fatalf("%s refers to unregistered checklist %s", name, next)
			}
		}
	}
	state := make(map[string]int)
	var visit func(string)
	visit = func(name string) {
		if state[name] == 1 {
			t.Fatalf("setup flow cycles through %s", name)
		}
		if state[name] == 2 {
			return
		}
		state[name] = 1
		if name == "setup_pointer" {
			if len(edges[name]) != 0 {
				t.Error("pointer verification must finish setup without another handoff")
			}
		} else if len(edges[name]) == 0 {
			t.Errorf("%s ends before pointer verification", name)
		}
		for _, next := range edges[name] {
			visit(next)
		}
		state[name] = 2
	}
	visit("setup")
	for name := range texts {
		if state[name] != 2 {
			t.Errorf("%s is unreachable from setup", name)
		}
	}

	for name, next := range map[string][]string{
		"setup":               {"setup_windows", "setup_linux", "setup_macos"},
		"setup_windows":       {"setup_windows_displays"},
		"setup_macos":         {"setup_macos_displays"},
		"setup_linux":         {"setup_linux_wayland", "setup_linux_x11"},
		"setup_linux_wayland": {"setup_linux_gnome_wayland", "setup_pointer"},
	} {
		for _, target := range next {
			if !strings.Contains(texts[name], target) {
				t.Errorf("%s must hand off to %s", name, target)
			}
		}
	}
	for _, name := range []string{"setup_windows", "setup_linux", "setup_macos"} {
		text := texts[name]
		check := strings.Index(text, setupKeyboardProbe)
		if check < 0 {
			t.Fatalf("%s is missing its keyboard verification step", name)
		}
		gate := strings.Index(text, "Require visible, focused idle prompt and empty input on capture")
		if gate < 0 || gate >= check || !strings.Contains(text[gate:check], "stop") || !strings.Contains(text[gate:check], "ask") {
			t.Fatalf("%s must verify a visible, focused idle terminal on capture before typing", name)
		}
		launcher := text[:check]
		if !strings.Contains(launcher, "Wrong launcher text:") || !strings.Contains(launcher, "stop and ask the user to open/focus") {
			t.Errorf("%s must ask for a visible terminal when launcher typing is wrong", name)
		}
		inputs := setupTextInputs(t, text)
		verified := strings.Index(text, `set_keyboard_layout({"layout":"NAME"})`)
		clearCall := `send_key({"key":"0x18","modifiers":["ctrl"]`
		if name == "setup_windows" {
			clearCall = `send_key({"key":"home","modifiers":["ctrl"]`
		}
		clear := strings.Index(text, clearCall)
		if clear <= check || verified <= clear || !strings.Contains(text[clear:verified], "Verify empty input") {
			t.Fatalf("%s must clear the probe with its terminal shortcut and verify empty input before selecting a layout", name)
		}
		if options.Vision == nil && !strings.Contains(text[clear:verified], "capture_screen({})") || options.Vision != nil && !strings.Contains(text[clear:verified], `"wait_for":"The terminal input row is empty."`) {
			t.Errorf("%s must observe the cleared terminal input", name)
		}
		list := strings.Index(text, "list_keyboard_layouts({})")
		if list <= gate || list >= check || strings.Count(text, "send_key_sequence(") != 1 || strings.Count(text, clearCall) != 1 || strings.Count(text, "set_keyboard_layout(") != 1 {
			t.Errorf("%s must list layouts, send one probe, clear once, then select the matching layout", name)
		}
		match := text[check:clear]
		if !strings.Contains(text[gate:check], "once without Enter") || !strings.HasPrefix(match, setupKeyboardProbe+"; capture_screen({}).") || strings.Count(match, "capture_screen(") != 1 || strings.Contains(match, "wait_for") {
			t.Errorf("%s must take one fresh capture after the physical probe without an extra wait or Enter", name)
		}
		if !strings.Contains(match, `Match the full input (exclude prompt and cursor) exactly to one listed, error-free map with source "builtin".`) || !strings.Contains(match, "If unmatched, ambiguous or unreadable, stop and ask for the input source. No retries or more input.") || !strings.Contains(match, setupKeyboardSignatures) {
			t.Errorf("%s must require a unique exact built-in match before sending more input", name)
		}
		for _, input := range inputs {
			if input.isQuery() && input.at <= verified {
				t.Errorf("%s must verify typing before target query %q", name, input.Text)
			}
		}
		for _, next := range edges[name] {
			if strings.Index(text, next) <= verified {
				t.Errorf("%s must verify typing before handing off to %s", name, next)
			}
		}
	}
	linux := texts["setup_linux"]
	if !strings.Contains(linux, "XDG_SESSION_TYPE") || !strings.Contains(linux, "XDG_CURRENT_DESKTOP") {
		t.Error("Linux must inspect session type and desktop before selecting its child")
	}
	if strings.Contains(linux, "busctl ") || strings.Contains(linux, "gdbus call") || strings.Contains(linux, "xrandr --query") {
		t.Error("Linux must delegate platform-specific display commands to its children")
	}
	if !strings.Contains(strings.ToLower(linux), "if ctrl+alt+t is a known terminal shortcut") || !strings.Contains(linux, "If launching without a known shortcut") {
		t.Error("Linux must only use the terminal shortcut when its binding is known")
	}
	wayland := texts["setup_linux_wayland"]
	if !strings.Contains(wayland, "Preserve the verified keyboard map") || strings.Contains(wayland, "active input source") || strings.Contains(wayland, "set_keyboard_layout") {
		t.Error("other Wayland desktops must preserve the verified map without another source check")
	}
	for _, name := range []string{"setup_windows_displays", "setup_macos_displays", "setup_linux_gnome_wayland", "setup_linux_x11"} {
		text := strings.ToLower(texts[name])
		for _, repeated := range []string{"set_keyboard_layout", "get-winuserlanguagelist", "appleselectedinputsources", "gsettings get", "setxkbmap"} {
			if strings.Contains(text, repeated) {
				t.Errorf("%s repeats keyboard discovery after verification: %s", name, repeated)
			}
		}
	}
	if !strings.Contains(texts["setup_linux_x11"], "xrandr --query | more") {
		t.Error("X11 must page display output so screen geometry remains readable")
	}
	gnome := texts["setup_linux_gnome_wayland"]
	if !strings.Contains(gnome, "busctl --user --no-pager --json=short call ") || !strings.Contains(gnome, " | python3 -c '") || strings.Contains(gnome, " | more") || strings.Contains(gnome, "More pages needed") {
		t.Error("GNOME must calculate display geometry without paging")
	}
	if strings.Contains(gnome, "char_delay_ms") || !strings.Contains(gnome, "No set_capture_resolution printed: native pixels match capture") || !strings.Contains(gnome, "otherwise its width,height give PW,PH") || !strings.Contains(gnome, "Save printed calls; keep mapping geometry unchanged") || !strings.Contains(gnome, "execute calls only there") {
		t.Error("GNOME must use default typing speed and preserve the resulting call for pointer setup")
	}
	query, failure, handoff := strings.Index(gnome, "GetCurrentState"), strings.Index(gnome, "Query failed or tools missing: stop and ask"), strings.Index(gnome, "setup_pointer({})")
	if query < 0 || failure <= query || handoff <= failure || !strings.Contains(gnome, "do not install anything") || strings.Contains(gnome, "gsettings") {
		t.Error("GNOME must stop on a failed geometry query before pointer setup without repeating keyboard checks")
	}
	for _, name := range []string{"setup_windows_displays", "setup_macos_displays", "setup_linux_wayland"} {
		if !strings.Contains(texts[name], "do not navigate") {
			t.Errorf("%s must defer settings navigation until pointer verification", name)
		}
	}
	mac := texts["setup_macos_displays"]
	if strings.Contains(mac, "Arrange") || !strings.Contains(mac, "main/mirrored capture at (0,0) as the initial span") || !strings.Contains(mac, "setup_pointer({}) must verify it") {
		t.Error("macOS must send its initial main/mirrored span to pointer verification without settings navigation")
	}
	pointer := texts["setup_pointer"]
	capture, mapping := strings.Index(pointer, "capture_screen"), strings.Index(pointer, "get_mouse_mapping")
	setter := strings.Index(pointer, "set_capture_resolution(")
	physical := strings.Index(pointer, "Obtain physical output pixels PW,PH")
	unknown := strings.Index(pointer, "unknown: stop and ask")
	fresh := strings.Index(pointer, "capture_screen({}) once")
	recheck := strings.Index(pointer, "Require screenshot dimensions PW,PH")
	stop := strings.Index(pointer, "Still different: stop and ask")
	if capture < 0 || physical <= capture || unknown <= physical || setter <= unknown || fresh <= setter || recheck <= fresh || stop <= recheck || mapping <= stop {
		t.Error("pointer setup must know physical pixels, resize once if needed, capture and recheck before mapping")
	}
	if strings.Count(pointer, "set_capture_resolution(") != 1 || !strings.Contains(pointer, "Mirrored/single-display mismatch:") || !strings.Contains(pointer, "once. Error: stop.") || strings.Contains(pointer, "get_device_info(") {
		t.Error("capture correction must be one bounded mirrored/single-display step without another discovery loop")
	}
	move, click := strings.Index(pointer, "mouse_move"), strings.Index(pointer, "mouse_click")
	if !strings.Contains(pointer, "get_mouse_mapping") || !strings.Contains(pointer, "set_mouse_mapping") || move < 0 || click <= move {
		t.Error("pointer checklist must inspect/configure mapping, then verify movement before a click")
	}
	if strings.Contains(pointer, "mouse_drag") || !strings.Contains(pointer, "click CX,CY with a visible result") {
		t.Error("pointer setup must verify a visible click result without requiring a drag")
	}
	if !regexp.MustCompile(`(?i)(two|2).{0,40}(point|position)`).MatchString(pointer) || !strings.Contains(pointer, "far apart in both X and Y") {
		t.Error("pointer verification must use two image positions covering both axes")
	}
	if !strings.Contains(pointer, `mouse_click({"x":CX,"y":CY})`) || !strings.Contains(pointer, "-mouse-absolute-refresh") {
		t.Error("pointer test must use positioned clicks and report ignored-position compatibility")
	}
	preclick := strings.Index(pointer, `mouse_move({"x":CX,"y":CY`)
	if strings.Count(pointer, "macOS first:") != 1 || preclick < 0 || preclick >= click {
		t.Error("macOS must preposition the click")
	}
	if !strings.Contains(pointer, "On failure, stop") || !strings.Contains(pointer, "primary/main at upper-left with the highest supported native capture resolution, or mirror") || !strings.Contains(pointer, "Correct geometry but ignored absolute destinations") || !strings.Contains(pointer, "KVM restart with -mouse-absolute-refresh") {
		t.Error("pointer failures must distinguish display geometry remedies from the absolute-input restart remedy")
	}
}

func TestSDKSetupTargetButtonDefaults(t *testing.T) {
	for _, test := range []struct{ tool, mode string }{
		{"", ""}, {"setup_linux", "relative"}, {"setup_windows", "relative"}, {"setup_macos", "absolute"},
	} {
		t.Run(test.tool+"/"+test.mode, func(t *testing.T) {
			capture := sdkCapture{jpeg: sdkJPEG(t, 5, 3), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
			fake := sdkNewAPI(t, func(_ net.Conn, request apiwire.Request) sdkReply { return sdkDefaultReply(request, capture) })
			session := sdkConnect(t, newServer(t.Context(), mcpOptions{}, apiclient.New(fake.listener.Addr().String())))
			if test.tool != "" {
				sdkTool(t, session, test.tool, map[string]any{}, false)
			}
			sdkTool(t, session, "mouse_click", map[string]any{"x": 0, "y": 0}, true)
			sdkTool(t, session, "capture_screen", map[string]any{}, false)
			if test.tool != "" {
				before := len(fake.snapshot())
				sdkTool(t, session, test.tool, map[string]any{}, false)
				if len(fake.snapshot()) != before {
					t.Fatal("OS setup called the KVM API")
				}
			}
			// Position-free clicks must not inherit the positioned macOS default.
			before := len(fake.snapshot())
			sdkTool(t, session, "mouse_click", map[string]any{}, false)
			requests := fake.snapshot()[before:]
			if len(requests) != 1 || requests[0].Method != "mouse_click" {
				t.Fatalf("position-free click API calls = %+v", requests)
			}
			sdkEqualParams(t, requests[0], map[string]any{})
			for _, override := range []string{"", "relative", "absolute", ""} {
				mode := override
				if mode == "" {
					mode = test.mode
				}
				for _, action := range []struct {
					name       string
					args, want map[string]any
				}{
					{"mouse_click", map[string]any{"x": 4, "y": 2}, map[string]any{"x": 8, "y": 6}},
					{"mouse_drag", map[string]any{"start_x": 0, "start_y": 2, "end_x": 4, "end_y": 0}, map[string]any{"start_x": 0, "start_y": 6, "end_x": 8, "end_y": 0}},
				} {
					if override != "" {
						action.args["button_mode"] = override
					}
					if mode != "" {
						action.want["button_mode"] = mode
					}
					before := len(fake.snapshot())
					sdkTool(t, session, action.name, action.args, false)
					requests := fake.snapshot()[before:]
					if len(requests) != 1 || requests[0].Method != action.name {
						t.Fatalf("%s API calls = %+v", action.name, requests)
					}
					sdkEqualParams(t, requests[0], action.want)
				}
			}
		})
	}
}

func TestSDKSetupSwitchingAndSessionIsolation(t *testing.T) {
	capture := sdkCapture{jpeg: sdkJPEG(t, 5, 3), width: 5, height: 3, targetWidth: 9, targetHigh: 7}
	fake := sdkNewAPI(t, func(_ net.Conn, request apiwire.Request) sdkReply { return sdkDefaultReply(request, capture) })
	server := newServer(t.Context(), mcpOptions{}, apiclient.New(fake.listener.Addr().String()))
	first, second := sdkConnect(t, server), sdkConnect(t, server)
	checkClick := func(session sdkSession, mode string) {
		t.Helper()
		before := len(fake.snapshot())
		sdkTool(t, session, "mouse_click", map[string]any{"x": 4, "y": 2}, false)
		requests := fake.snapshot()[before:]
		if len(requests) != 1 || requests[0].Method != "mouse_click" {
			t.Fatalf("positioned click API calls = %+v", requests)
		}
		want := map[string]any{"x": 8, "y": 6}
		if mode != "" {
			want["button_mode"] = mode
		}
		sdkEqualParams(t, requests[0], want)
	}
	sdkTool(t, second, "capture_screen", map[string]any{}, false)
	sdkTool(t, first, "setup_macos", map[string]any{}, false)
	sdkTool(t, first, "setup", map[string]any{}, false)
	sdkTool(t, first, "capture_screen", map[string]any{}, false)
	for _, name := range []string{"setup_windows_displays", "setup_macos_displays", "setup_linux_wayland", "setup_linux_gnome_wayland", "setup_linux_x11", "setup_pointer"} {
		sdkTool(t, first, name, map[string]any{}, false)
	}
	// Guidance-only child checklists preserve both the OS mode and captured coordinates.
	sdkTool(t, first, "mouse_move", map[string]any{"x": 4, "y": 2}, false)
	checkClick(first, "absolute")
	checkClick(second, "")
	// Setup in the first session must preserve the second session's screenshot.
	sdkTool(t, second, "mouse_move", map[string]any{"x": 4, "y": 2}, false)
	sdkTool(t, second, "setup_windows", map[string]any{}, false)
	checkClick(second, "relative")
	checkClick(first, "absolute")
	sdkTool(t, first, "setup_linux", map[string]any{}, false)
	checkClick(first, "relative")
}
