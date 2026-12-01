package main

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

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
	return !strings.HasPrefix(input.Text, "aAqQyYzZ09") && input.Text != "powershell" && input.Text != "Terminal"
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

func TestSetupLinuxSessionQueryUsesShellBuiltins(t *testing.T) {
	const expected = `printf '%s\n' "$XDG_SESSION_TYPE" "$XDG_CURRENT_DESKTOP"`
	var query string
	for _, input := range setupTextInputs(t, renderSetup(setupLinux, false, false, "posix")) {
		if strings.Contains(input.Text, "XDG_SESSION_TYPE") {
			if query != "" || !input.Raw {
				t.Fatal("session query must be one raw command")
			}
			query = input.Text
		}
	}
	if query != expected {
		t.Fatalf("session query = %q, want %q", query, expected)
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("POSIX shell is not installed")
	}
	command := exec.CommandContext(t.Context(), shell, "-c", query)
	command.Env = []string{"PATH=", "XDG_SESSION_TYPE=wayland", "XDG_CURRENT_DESKTOP=ubuntu:GNOME"}
	output, err := command.CombinedOutput()
	if err != nil || string(output) != "wayland\nubuntu:GNOME\n" {
		t.Fatalf("session query with no external commands = %q, %v", output, err)
	}
}
