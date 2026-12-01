package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestMappingToolsOmitOnlyInternalTransform(t *testing.T) {
	for _, state := range []struct{ name, reply string }{
		{
			name:  "configured",
			reply: `{"mode":"extended","revision":18446744073709551614,"ready":true,"geometry":{"offset":{"x":0,"y":0},"width":2560,"height":1440,"span":{"x":0,"y":0,"width":4480,"height":1440}},"transform":{"scale_x":0.5713328868050904,"scale_y":1,"translate_x":0,"translate_y":0},"capture":{"device":"capture","width":2560,"height":1440,"crop":{"Min":{"X":0,"Y":0},"Max":{"X":2560,"Y":1440}},"generation":1,"sequence":18446744073709551613},"future":{"transform":{"note":"preserve nested fields"},"counter":18446744073709551612}}`,
		},
		{
			name:  "not ready",
			reply: `{"mode":"extended","revision":17,"ready":false,"capture":{"device":"capture","width":2560,"height":1440,"crop":{"Min":{"X":0,"Y":0},"Max":{"X":2560,"Y":1440}},"generation":2,"sequence":3},"message":"display geometry is required"}`,
		},
		{
			name:  "legacy without optional fields",
			reply: `{"mode":"legacy","revision":1,"ready":true,"capture":{"device":"capture","width":2560,"height":1440,"crop":{"Min":{"X":0,"Y":0},"Max":{"X":2560,"Y":1440}},"generation":1,"sequence":1}}`,
		},
	} {
		for _, method := range []string{"get_mouse_mapping", "set_mouse_mapping", "reset_mouse_mapping"} {
			t.Run(state.name+"/"+method, func(t *testing.T) {
				calls := 0
				session := sdkConnect(t, newServer(t.Context(), mcpOptions{}, unitCaller(func(_ context.Context, actual string, _ any, output any) error {
					calls++
					if actual != method {
						t.Errorf("API method = %s, want %s", actual, method)
					}
					return json.Unmarshal([]byte(state.reply), output)
				})))
				result := sdkTool(t, session, method, map[string]any{}, false)
				if calls != 1 {
					t.Fatalf("API calls = %d, want 1", calls)
				}
				var got, want map[string]json.RawMessage
				if err := json.Unmarshal([]byte(sdkText(result)), &got); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(state.reply), &want); err != nil {
					t.Fatal(err)
				}
				delete(want, "transform")
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("mapping reply changed beyond omitting transform:\ngot  %s\nwant %s", sdkText(result), state.reply)
				}
			})
		}
	}
}
