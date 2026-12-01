package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSDKSetupGNOMERequiresCapture(t *testing.T) {
	server := newServer(t.Context(), mcpOptions{}, unitCaller(func(context.Context, string, any, any) error {
		t.Error("GNOME guidance called the KVM API")
		return errors.New("unexpected API call")
	}))
	session := sdkConnect(t, server)
	result := sdkTool(t, session, "setup_linux_gnome_wayland", map[string]any{}, true)
	if text := sdkText(result); !strings.Contains(text, "capture_screen must succeed") {
		t.Fatalf("missing capture error: %s", text)
	}
}

func TestSetupGNOMEUsesCapturedPixelsWithoutChangingCoordinates(t *testing.T) {
	revision := uint64(42)
	dimensions := screenDimensions{width: 5, height: 3, targetWidth: 9, targetHeight: 7, mappingRevision: &revision}
	state := &screenState{dimensions: dimensions, epoch: 11, defaultButtonMode: "relative"}
	owner := &toolServer{
		sessions: map[*mcp.ServerSession]*screenState{nil: state},
		caller: unitCaller(func(context.Context, string, any, any) error {
			t.Error("GNOME guidance called the KVM API")
			return errors.New("unexpected API call")
		}),
	}
	result, err := owner.setupLinuxGNOMEGuide(t.Context(), &mcp.CallToolRequest{}, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	text := sdkText(result)
	if !strings.Contains(text, "resize=(w,h)!=(5,3)") || strings.Contains(text, "@capture_") {
		t.Fatalf("GNOME query did not use captured JPEG pixels: %s", text)
	}
	if got, err := state.snapshot(); err != nil || got != dimensions || state.epoch != 11 || state.defaultButtonMode != "relative" {
		t.Fatalf("guidance changed capture state: dimensions=%+v error=%v epoch=%d buttonMode=%s", got, err, state.epoch, state.defaultButtonMode)
	}
}
