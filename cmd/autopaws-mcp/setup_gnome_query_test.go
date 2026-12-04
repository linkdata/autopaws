package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestSetupGNOMECompactDisplayQuery(t *testing.T) {
	// The Windows Python install manager can install a runtime on first launch.
	t.Setenv("PYTHON_MANAGER_AUTOMATIC_INSTALL", "false")
	var python string
	for _, name := range []string{"python3", "python"} {
		probe := exec.CommandContext(t.Context(), name, "-I", "-c", "import sys; print(sys.version_info[0])")
		if output, err := probe.Output(); err == nil && strings.TrimSpace(string(output)) == "3" {
			python = probe.Path
			break
		}
	}
	if python == "" {
		t.Skip("requires a working Python 3 interpreter (python3 or python on PATH)")
	}
	var command string
	for _, input := range setupTextInputs(t, renderSetup(setupLinuxGNOMEWayland, false)) {
		if strings.HasPrefix(input.Text, "busctl ") {
			if command != "" {
				t.Fatal("multiple busctl commands")
			}
			command = input.Text
		}
	}
	_, script, ok := strings.Cut(command, " | python3 -c '")
	if !ok || !strings.HasSuffix(script, "'") {
		t.Fatalf("missing compact Python display query: %q", command)
	}
	script = strings.TrimSuffix(script, "'")
	script = strings.NewReplacer("@capture_width@", "2560", "@capture_height@", "1440").Replace(script)
	const clear = "\x1b[2J\x1b[H"
	// These helpers construct the literal GetCurrentState tuples and busctl variants.
	spec := func(connector string) []any { return []any{connector, "vendor", "product", "serial"} }
	mode := func(width, height int, current bool) []any {
		return []any{"mode", width, height, 60.0, 1.0, []float64{1.0, 1.25, 1.5, 2.0}, map[string]any{
			"is-current": map[string]any{"type": "b", "data": current},
		}}
	}
	monitor := func(connector string, modes ...[]any) []any {
		return []any{spec(connector), modes, map[string]any{}}
	}
	logical := func(x, y int, scale float64, transform int, primary bool, connectors ...string) []any {
		outputs := make([][]any, len(connectors))
		for i, connector := range connectors {
			outputs[i] = spec(connector)
		}
		return []any{x, y, scale, transform, primary, outputs, map[string]any{}}
	}
	capture := monitor("HDMI-1", mode(2560, 1440, true), mode(1920, 1080, false))
	builtin := monitor("eDP-1", mode(1920, 1080, true))
	const extended = `{"geometry":{"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`
	type testCase struct {
		name              string
		monitors, logical []any
		layoutMode        int
		want              string
		wantCapture       string
		reject            bool
	}
	tests := []testCase{
		{
			name: "actual extended layout ignores inactive modes and disabled outputs",
			monitors: []any{
				capture, builtin,
				monitor("DP-2", mode(4096, 2160, false)),
			},
			logical:    []any{logical(0, 0, 1, 0, true, "HDMI-1"), logical(2560, 0, 1, 0, false, "eDP-1")},
			layoutMode: 1,
			want:       extended,
		},
		{
			name:     "default logical layout divides each output by its own fractional scale",
			monitors: []any{capture, builtin},
			logical:  []any{logical(0, 0, 1.25, 0, true, "HDMI-1"), logical(2048, 0, 1.5, 0, false, "eDP-1")},
			want:     `{"geometry":{"width":2048,"height":1152,"span":{"width":3328,"height":1152}}}`,
		},
		{
			name:     "matching mirrored outputs occupy one logical rectangle",
			monitors: []any{capture, monitor("DP-1", mode(2560, 1440, true)), builtin},
			logical:  []any{logical(0, 0, 1, 0, true, "HDMI-1", "DP-1"), logical(2560, 0, 1, 0, false, "eDP-1")},
			want:     extended,
		},
		{
			name:     "nonzero capture offset omits its zero component",
			monitors: []any{capture, builtin},
			logical:  []any{logical(1920, 0, 1, 0, true, "HDMI-1"), logical(0, 0, 1, 0, false, "eDP-1")},
			want:     `{"geometry":{"offset":{"x":1920},"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`,
		},
		{
			name:       "unknown layout mode",
			monitors:   []any{capture},
			logical:    []any{logical(0, 0, 1, 0, true, "HDMI-1")},
			layoutMode: 3,
			reject:     true,
		},
		{
			name:     "mismatched mirror sizes",
			monitors: []any{capture, builtin},
			logical:  []any{logical(0, 0, 1, 0, true, "HDMI-1", "eDP-1")},
			reject:   true,
		},
		{
			name:     "missing current mode for active logical output",
			monitors: []any{monitor("HDMI-1", mode(2560, 1440, false))},
			logical:  []any{logical(0, 0, 1, 0, true, "HDMI-1")},
			reject:   true,
		},
		{
			name:     "missing primary",
			monitors: []any{capture, builtin},
			logical:  []any{logical(0, 0, 1, 0, false, "HDMI-1"), logical(2560, 0, 1, 0, false, "eDP-1")},
			reject:   true,
		},
		{
			name:     "duplicate primaries",
			monitors: []any{capture, builtin},
			logical:  []any{logical(0, 0, 1, 0, true, "HDMI-1"), logical(2560, 0, 1, 0, true, "eDP-1")},
			reject:   true,
		},
		{
			name:     "rotated primary",
			monitors: []any{capture},
			logical:  []any{logical(0, 0, 1, 1, true, "HDMI-1")},
			reject:   true,
		},
		{
			name:        "single display emits capture correction before mapping",
			monitors:    []any{monitor("HDMI-1", mode(1920, 1080, true))},
			logical:     []any{logical(0, 0, 1, 0, true, "HDMI-1")},
			want:        `{"geometry":{"width":1920,"height":1080,"span":{"width":1920,"height":1080}}}`,
			wantCapture: `{"width":1920,"height":1080}`,
		},
		{
			name:        "scaled mirrored outputs retain logical mapping and native capture pixels",
			monitors:    []any{monitor("HDMI-1", mode(1920, 1080, true)), monitor("DP-1", mode(1920, 1080, true))},
			logical:     []any{logical(0, 0, 1.5, 0, true, "HDMI-1", "DP-1")},
			want:        `{"geometry":{"width":1280,"height":720,"span":{"width":1280,"height":720}}}`,
			wantCapture: `{"width":1920,"height":1080}`,
		},
		{
			name:     "extended capture mismatch stops without emitting partial calls",
			monitors: []any{monitor("HDMI-1", mode(1920, 1080, true)), builtin},
			logical:  []any{logical(0, 0, 1, 0, true, "HDMI-1"), logical(1920, 0, 1, 0, false, "eDP-1")},
			reject:   true,
		},
	}
	for _, transform := range []int{1, 3, 5, 7} {
		tests = append(tests, testCase{
			name:       fmt.Sprintf("physical layout ignores scale and swaps transform %d", transform),
			monitors:   []any{capture, builtin},
			logical:    []any{logical(0, 0, 2, 0, true, "HDMI-1"), logical(-1080, -480, 2, transform, false, "eDP-1")},
			layoutMode: 2,
			want:       `{"geometry":{"width":2560,"height":1440,"span":{"x":-1080,"y":-480,"width":3640,"height":1920}}}`,
		})
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			properties := map[string]any{}
			if test.layoutMode != 0 {
				properties["layout-mode"] = map[string]any{"type": "u", "data": test.layoutMode}
			}
			input, err := json.Marshal(map[string]any{
				"type": "ua((ssss)a(siiddada{sv})a{sv})a(iiduba(ssss)a{sv})a{sv}",
				"data": []any{1, test.monitors, test.logical, properties},
			})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), python, "-I", "-c", script)
			cmd.Stdin = strings.NewReader(string(input))
			out, err := cmd.CombinedOutput()
			if test.reject {
				if err == nil || strings.Contains(string(out), "set_mouse_mapping(") || strings.Contains(string(out), "set_capture_resolution(") || strings.Contains(string(out), "\x1b[2J") {
					t.Fatalf("invalid display state emitted a mapping or cleared the terminal: err=%v\n%s", err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("display query: %v\n%s", err, out)
			}
			output, ok := strings.CutPrefix(strings.ReplaceAll(string(out), "\r\n", "\n"), clear)
			if !ok {
				t.Fatalf("mapping output must begin with the terminal clear sequence: %q", out)
			}
			for _, line := range strings.Split(output, "\n") {
				if len(line) > 110 {
					t.Fatalf("display output exceeds terminal width: %q", line)
				}
			}
			output = strings.TrimSuffix(output, "\n")
			if test.wantCapture != "" {
				capture, remaining, ok := strings.Cut(output, "\n")
				if !ok || capture != "set_capture_resolution("+test.wantCapture+")" {
					t.Fatalf("capture correction must precede mapping: %q", output)
				}
				output = remaining
			} else if strings.Contains(output, "set_capture_resolution(") {
				t.Fatalf("matching native pixels must not emit capture correction: %q", output)
			}
			call, ok := strings.CutPrefix(output, "set_mouse_mapping(")
			if !ok || !strings.HasSuffix(call, ")") {
				t.Fatalf("expected only a ready MCP call: %q", output)
			}
			var got, want any
			if err := json.Unmarshal([]byte(strings.TrimSuffix(call, ")")), &got); err != nil {
				t.Fatalf("invalid MCP arguments: %v", err)
			}
			compact, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if len("set_mouse_mapping(")+len(compact)+1 <= 110 {
				if strings.Contains(call, "\n") {
					t.Fatalf("short MCP call must stay on one line: %s", call)
				}
			} else if !strings.HasPrefix(call, "{\n \"geometry\":") {
				t.Fatalf("long MCP call must use one-space indentation: %s", call)
			}
			if err := json.Unmarshal([]byte(test.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("mapping = %s; want %s", call, test.want)
			}
		})
	}
}
