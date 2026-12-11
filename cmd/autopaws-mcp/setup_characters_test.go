package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/linkdata/autopaws/hid"
)

func TestSetupKeyboardProbeDistinguishesBuiltinLayouts(t *testing.T) {
	var input sequenceInput
	probe := strings.TrimSuffix(strings.TrimPrefix(setupKeyboardProbe, "send_key_sequence("), ")")
	if err := json.Unmarshal([]byte(probe), &input); err != nil {
		t.Fatal(err)
	}
	var strokes []hid.Stroke
	for _, step := range input.Steps {
		keycode, ok := hid.SpecialKey(step.Key)
		if !ok || !strings.HasPrefix(step.Key, "0x") || len(step.Modifiers) > 1 || (len(step.Modifiers) == 1 && step.Modifiers[0] != "shift") {
			t.Fatalf("probe must use physical keys with only optional Shift: %+v", step)
		}
		var modifier byte
		if len(step.Modifiers) != 0 {
			modifier, _ = hid.Modifier(step.Modifiers[0])
		}
		strokes = append(strokes, hid.Stroke{Keycode: keycode, Modifier: modifier})
	}

	// These printable XKB labels are outside the German and British text maps' ASCII repertoire.
	extra := map[string]map[rune]hid.Stroke{
		"de105": {'§': {Keycode: 0x20, Modifier: 0x02}, 'ß': {Keycode: 0x2d}},
		"uk105": {'£': {Keycode: 0x20, Modifier: 0x02}},
	}
	seen := make(map[string][]rune)
	for line := range strings.SplitSeq(setupKeyboardSignatures, "\n") {
		cells := strings.Split(line, "`")
		if len(cells) == 1 {
			continue
		}
		if len(cells) != 5 {
			t.Fatalf("invalid keyboard signature row: %s", line)
		}
		signature, name := []rune(cells[1]), cells[3]
		layout, err := hid.LoadLayout(name, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(signature) != len(strokes) {
			t.Fatalf("%s signature %q must have one glyph per physical key", name, signature)
		}
		for i, glyph := range signature {
			keys, ok := layout.Lookup(glyph)
			if !ok {
				if key, found := extra[name][glyph]; found {
					keys = []hid.Stroke{key}
				}
			}
			if len(keys) != 1 || keys[0] != strokes[i] {
				t.Errorf("%s glyph %q uses %v, want the single stroke %v", name, glyph, keys, strokes[i])
			}
		}
		for previous, other := range seen {
			differences := 0
			for i, glyph := range signature {
				if glyph != other[i] {
					differences++
				}
			}
			if differences < 2 || previous == name {
				t.Errorf("%s and %s need distinct signatures with at least two differing glyphs", name, previous)
			}
		}
		seen[name] = signature
	}
	layouts, err := hid.ListLayouts("")
	if err != nil {
		t.Fatal(err)
	}
	for _, layout := range layouts {
		if seen[layout.Name] == nil {
			t.Errorf("missing keyboard signature for %s", layout.Name)
		}
	}
}

func TestSetupQueryCallsAreRaw(t *testing.T) {
	for name, options := range setupTestOptions() {
		t.Run(name, func(t *testing.T) { checkSetupQueryCalls(t, options) })
	}
}

func checkSetupQueryCalls(t *testing.T, options mcpOptions) {
	t.Helper()
	session := setupTestSession(t, options)
	for name, route := range map[string][]string{
		"windows":             {"setup_windows", "setup_windows_displays"},
		"macos":               {"setup_macos", "setup_macos_displays"},
		"linux_gnome_wayland": {"setup_linux", "setup_linux_wayland", "setup_linux_gnome_wayland"},
		"linux_x11":           {"setup_linux", "setup_linux_x11"},
	} {
		t.Run(name, func(t *testing.T) {
			var guide strings.Builder
			for _, tool := range route {
				guide.WriteString(sdkText(sdkTool(t, session, tool, map[string]any{}, false)))
			}
			inputs := setupTextInputs(t, guide.String())
			commands := 0
			for _, input := range inputs {
				if !input.Raw || input.Text == "" || input.Text == "COMMAND" {
					t.Fatalf("setup requires literal raw text, got %+v", input)
				}
				if !input.isQuery() {
					continue
				}
				commands++
			}
			if commands == 0 {
				t.Fatal("missing inspection commands")
			}
		})
	}
}

type setupTextInput struct {
	Text    string `json:"text"`
	Raw     bool   `json:"raw"`
	WaitFor string `json:"wait_for"`
	at      int
}

func (input setupTextInput) isQuery() bool {
	return input.Text != "powershell" && input.Text != "Terminal"
}

func setupTextInputs(t *testing.T, guide string) (inputs []setupTextInput) {
	t.Helper()
	const prefix = "type_text("
	for cursor := 0; cursor < len(guide); {
		start := strings.Index(guide[cursor:], prefix)
		if start < 0 {
			break
		}
		start += cursor
		decoder := json.NewDecoder(strings.NewReader(guide[start+len(prefix):]))
		var input setupTextInput
		if err := decoder.Decode(&input); err != nil {
			t.Fatalf("invalid setup type_text JSON at %d: %v", start, err)
		}
		cursor = start + len(prefix) + int(decoder.InputOffset())
		if !strings.HasPrefix(strings.TrimLeft(guide[cursor:], " \t"), ")") {
			t.Fatalf("setup type_text at %d has no closing parenthesis", start)
		}
		input.at = start
		inputs = append(inputs, input)
	}
	return inputs
}
