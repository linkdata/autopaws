package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestSetupLinuxSessionQueryUsesShellBuiltins(t *testing.T) {
	const expected = `printf '%s\n' "$XDG_SESSION_TYPE" "$XDG_CURRENT_DESKTOP"`
	var query string
	for _, input := range setupTextInputs(t, renderSetup(setupLinux, false)) {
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
