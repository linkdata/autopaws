package main

import (
	"strings"
	"testing"
)

func TestSetupWindowsQueryUsesPhysicalPixels(t *testing.T) {
	guide := renderSetup(setupWindowsDisplays, true, true, "powershell")
	inputs := setupTextInputs(t, guide)
	if len(inputs) != 1 || !inputs[0].Raw {
		t.Fatalf("expected one raw physical display query: %+v", inputs)
	}
	query := inputs[0].Text
	for _, required := range []string{
		`EnumDisplaySettings($_.DeviceName,-1,$b)`, `$b=New-Object byte[] 156;$b[36]=156`,
		`Primary=$_.Primary`, `X=[BitConverter]::ToInt32($b,44)`, `Y=[BitConverter]::ToInt32($b,48)`,
		`Width=[BitConverter]::ToInt32($b,108)`, `Height=[BitConverter]::ToInt32($b,112)`,
		`throw 'Display mode unavailable'`, `Clear-Host;$r|Format-Table Primary,X,Y,Width,Height -AutoSize`,
	} {
		if !strings.Contains(query, required) {
			t.Errorf("physical display query missing %q", required)
		}
	}
	if strings.Contains(query, ".Bounds") || strings.Contains(guide, "below the command line") || !strings.Contains(guide, `"wait_for":"A physical display table (Primary, X, Y, Width, Height) is visible at the top of the terminal."`) {
		t.Fatal("Windows must read physical mode values and wait for the cleared-screen table")
	}
}
