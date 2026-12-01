package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/linkdata/autopaws/apiwire"
	"github.com/linkdata/autopaws/hid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMappingInputNormalizesOriginsBeforeForwarding(t *testing.T) {
	for _, test := range []struct {
		name, args string
		want       hid.MappingSet
		rejected   bool
	}{
		{
			name: "omitted origins",
			args: `{"geometry":{"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`,
			want: hid.MappingSet{Geometry: &hid.MappingGeometry{Width: 2560, Height: 1440, Span: hid.MappingSpan{Width: 4480, Height: 1440}}},
		},
		{
			name: "empty offset",
			args: `{"geometry":{"offset":{},"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`,
			want: hid.MappingSet{Geometry: &hid.MappingGeometry{Width: 2560, Height: 1440, Span: hid.MappingSpan{Width: 4480, Height: 1440}}},
		},
		{
			name: "signed horizontal origins",
			args: `{"mode":"extended","geometry":{"offset":{"x":-1920},"width":1920,"height":1080,"span":{"x":-1920,"width":4480,"height":1440}}}`,
			want: hid.MappingSet{Mode: "extended", Geometry: &hid.MappingGeometry{Offset: hid.Point{X: -1920}, Width: 1920, Height: 1080, Span: hid.MappingSpan{X: -1920, Width: 4480, Height: 1440}}},
		},
		{
			name: "signed vertical origins",
			args: `{"geometry":{"offset":{"y":-1080},"width":1920,"height":1080,"span":{"y":-1080,"width":2560,"height":2520}}}`,
			want: hid.MappingSet{Geometry: &hid.MappingGeometry{Offset: hid.Point{Y: -1080}, Width: 1920, Height: 1080, Span: hid.MappingSpan{Y: -1080, Width: 2560, Height: 2520}}},
		},
		{name: "mode only", args: `{"mode":"extended"}`, want: hid.MappingSet{Mode: "extended"}},
		{name: "null geometry with mode", args: `{"mode":"legacy","geometry":null}`, want: hid.MappingSet{Mode: "legacy"}},
		{
			name:     "explicit zero geometry reaches backend validation",
			args:     `{"mode":"extended","geometry":{"width":0,"height":0,"span":{"width":0,"height":0}}}`,
			want:     hid.MappingSet{Mode: "extended", Geometry: &hid.MappingGeometry{}},
			rejected: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var forwarded []byte
			calls := 0
			session := sdkConnect(t, newServer(t.Context(), mcpOptions{}, unitCaller(func(_ context.Context, method string, input, output any) error {
				calls++
				if method != "set_mouse_mapping" {
					t.Errorf("API method=%s", method)
				}
				var err error
				forwarded, err = json.Marshal(input)
				if err != nil {
					return err
				}
				if test.rejected {
					return apiwire.ErrInvalidParams
				}
				return unitAssign(output, map[string]bool{"ready": true})
			})))
			sdkTool(t, session, "set_mouse_mapping", json.RawMessage(test.args), test.rejected)
			if calls != 1 {
				t.Fatalf("API calls=%d, want 1", calls)
			}
			var got hid.MappingSet
			if err := json.Unmarshal(forwarded, &got); err != nil {
				t.Fatalf("forwarded geometry is incomplete: %s: %v", forwarded, err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("forwarded mapping=%+v; want %+v", got, test.want)
			}
		})
	}
}

func TestMappingInputRejectsMalformedGeometryBeforeAPI(t *testing.T) {
	calls := 0
	session := sdkConnect(t, newServer(t.Context(), mcpOptions{}, unitCaller(func(context.Context, string, any, any) error {
		calls++
		return apiwire.ErrInvalidParams
	})))
	for _, args := range []string{
		`{"geometry":{"height":1440,"span":{"width":4480,"height":1440}}}`,
		`{"geometry":{"width":2560,"span":{"width":4480,"height":1440}}}`,
		`{"geometry":{"width":2560,"height":1440}}`,
		`{"geometry":{"width":2560,"height":1440,"span":{"height":1440}}}`,
		`{"geometry":{"width":2560,"height":1440,"span":{"width":4480}}}`,
		`{"geometry":{"width":null,"height":1440,"span":{"width":4480,"height":1440}}}`,
		`{"geometry":{"offset":null,"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`,
		`{"geometry":{"offset":{"x":null},"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`,
		`{"geometry":{"width":2560,"height":1440,"span":null}}`,
		`{"geometry":{"width":2560,"height":1440,"span":{"y":null,"width":4480,"height":1440}}}`,
		`{"geometry":{"width":2560,"height":1440,"span":{"width":4480,"height":1440,"depth":1}}}`,
		`{"geometry":{"offset":{"z":1},"width":2560,"height":1440,"span":{"width":4480,"height":1440}}}`,
	} {
		result, err := session.client.CallTool(sdkContext(t), &mcp.CallToolParams{Name: "set_mouse_mapping", Arguments: json.RawMessage(args)})
		if err == nil && (result == nil || !result.IsError) {
			t.Fatalf("malformed mapping accepted: %s", args)
		}
	}
	if calls != 0 {
		t.Fatalf("malformed mapping reached API %d times", calls)
	}
}
