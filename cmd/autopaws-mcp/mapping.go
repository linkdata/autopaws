package main

import (
	"context"
	"encoding/json"

	"github.com/linkdata/autopaws/hid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mappingGuidance = " Pass screenshot pixels unchanged; the KVM applies the mapping. If movement disagrees with the image, stop positioned input and verify the target's desktop geometry and absolute HID input span."

type mappingSetInput struct {
	Mode     string                `json:"mode,omitempty" jsonschema:"legacy restores the identity mapping; extended blocks positioned input until geometry is configured. Reset preserves this mode."`
	Geometry *mappingGeometryInput `json:"geometry,omitempty" jsonschema:"Display rectangle and full absolute-input span in the same desktop units. Omitted origins default to zero."`
}

type mappingOriginInput struct {
	X int `json:"x,omitempty"`
	Y int `json:"y,omitempty"`
}

type mappingSpanInput struct {
	X      int `json:"x,omitempty"`
	Y      int `json:"y,omitempty"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type mappingGeometryInput struct {
	Offset mappingOriginInput `json:"offset,omitempty"`
	Width  int                `json:"width"`
	Height int                `json:"height"`
	Span   mappingSpanInput   `json:"span"`
}

func (input mappingSetInput) backend() hid.MappingSet {
	result := hid.MappingSet{Mode: input.Mode}
	if geometry := input.Geometry; geometry != nil {
		result.Geometry = &hid.MappingGeometry{
			Offset: hid.Point{X: geometry.Offset.X, Y: geometry.Offset.Y},
			Width:  geometry.Width, Height: geometry.Height,
			Span: hid.MappingSpan{
				X: geometry.Span.X, Y: geometry.Span.Y,
				Width: geometry.Span.Width, Height: geometry.Span.Height,
			},
		}
	}
	return result
}

func (owner *toolServer) getMouseMapping(ctx context.Context, _ *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, error) {
	return owner.callMapping(ctx, "get_mouse_mapping", input)
}

func (owner *toolServer) setMouseMapping(ctx context.Context, request *mcp.CallToolRequest, input mappingSetInput) (*mcp.CallToolResult, error) {
	state := owner.state(request.Session)
	state.invalidate()
	defer state.invalidate()
	return owner.callMapping(ctx, "set_mouse_mapping", input.backend())
}

func (owner *toolServer) resetMouseMapping(ctx context.Context, request *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, error) {
	state := owner.state(request.Session)
	state.invalidate()
	defer state.invalidate()
	return owner.callMapping(ctx, "reset_mouse_mapping", input)
}

func (owner *toolServer) callMapping(ctx context.Context, method string, input any) (*mcp.CallToolResult, error) {
	var result map[string]json.RawMessage
	if err := owner.caller.Call(ctx, method, input, &result); err != nil {
		return nil, err
	}
	// The KVM applies this transform; exposing it invites a second conversion.
	delete(result, "transform")
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return textResult(string(encoded)), nil
}
