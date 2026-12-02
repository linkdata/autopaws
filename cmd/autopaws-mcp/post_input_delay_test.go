package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPostInputDelayAfterCompleteOperation(t *testing.T) {
	for _, test := range []struct {
		name      string
		arguments map[string]any
	}{
		{"type_text", map[string]any{"text": "a complete string", "raw": true}},
		{"send_key_sequence", map[string]any{"steps": []any{map[string]any{"key": "a", "delay_ms": 0}, map[string]any{"key": "b", "delay_ms": 0}}}},
		{"mouse_click", map[string]any{"button": "left"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const delay = 200 * time.Millisecond
				var calls []string
				var finished time.Time
				caller := unitCaller(func(_ context.Context, method string, input, output any) error {
					calls = append(calls, method)
					got, _ := json.Marshal(input)
					want, _ := json.Marshal(test.arguments)
					var gotFields, wantFields map[string]any
					_ = json.Unmarshal(got, &gotFields)
					_ = json.Unmarshal(want, &wantFields)
					if !reflect.DeepEqual(gotFields, wantFields) {
						return errors.New("operation arguments changed")
					}
					time.Sleep(30 * time.Millisecond)
					finished = time.Now()
					return unitAssign(output, map[string]bool{"sent": true})
				})
				session := sdkConnect(t, newServer(t.Context(), mcpOptions{PostInputDelay: delay}, caller))
				started := time.Now()
				sdkTool(t, session, test.name, test.arguments, false)
				if elapsed := time.Since(started); elapsed != 30*time.Millisecond+delay || time.Since(finished) != delay {
					t.Fatalf("operation elapsed %s, after API %s; want one %s delay after completion", elapsed, time.Since(finished), delay)
				}
				if !slices.Equal(calls, []string{test.name}) {
					t.Fatalf("API calls = %v", calls)
				}
			})
		})
	}
}

func TestPostInputDelaySkipped(t *testing.T) {
	for _, test := range []struct {
		name, tool string
		delay      time.Duration
		arguments  map[string]any
		apiError   bool
	}{
		{"disabled", "send_key", 0, map[string]any{"key": "enter"}, false},
		{"failed input", "send_key", time.Hour, map[string]any{"key": "enter"}, true},
		{"read only", "get_device_info", time.Hour, map[string]any{}, false},
		{"configuration", "set_keyboard_layout", time.Hour, map[string]any{"layout": "se105"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				caller := unitCaller(func(_ context.Context, _ string, _, output any) error {
					if test.apiError {
						return errors.New("input failed")
					}
					return unitAssign(output, map[string]bool{"sent": true})
				})
				session := sdkConnect(t, newServer(t.Context(), mcpOptions{PostInputDelay: test.delay}, caller))
				started := time.Now()
				sdkTool(t, session, test.tool, test.arguments, test.apiError)
				if elapsed := time.Since(started); elapsed != 0 {
					t.Fatalf("unnecessary post-input delay: %s", elapsed)
				}
			})
		})
	}
}

func TestPostInputDelayCancellation(t *testing.T) {
	for _, mode := range []string{"request", "lifetime"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				lifetime, stop := context.WithCancel(t.Context())
				defer stop()
				calls := 0
				caller := unitCaller(func(_ context.Context, _ string, _, output any) error {
					calls++
					return unitAssign(output, map[string]bool{"sent": true})
				})
				session := sdkConnect(t, newServer(lifetime, mcpOptions{PostInputDelay: time.Hour}, caller))
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					result, err := session.client.CallTool(ctx, &mcp.CallToolParams{Name: "send_key", Arguments: map[string]any{"key": "enter"}})
					if err == nil && result.IsError && strings.Contains(sdkText(result), "context canceled") {
						err = context.Canceled
					}
					done <- err
				}()
				synctest.Wait()
				if calls != 1 {
					t.Fatalf("API calls before cancellation = %d", calls)
				}
				started := time.Now()
				if mode == "request" {
					cancel()
				} else {
					stop()
				}
				if err := sdkReceive(t, done); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation = %v", err)
				}
				if time.Since(started) != 0 || calls != 1 {
					t.Fatalf("cancellation waited or replayed input: %s, %d calls", time.Since(started), calls)
				}
			})
		})
	}
}

func TestPostInputDelayHoldsSessionActionLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 200 * time.Millisecond
		calls := make(chan time.Time, 2)
		caller := unitCaller(func(_ context.Context, _ string, _, output any) error {
			calls <- time.Now()
			return unitAssign(output, map[string]bool{"sent": true})
		})
		session := sdkConnect(t, newServer(t.Context(), mcpOptions{PostInputDelay: delay}, caller))
		done := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := session.client.CallTool(t.Context(), &mcp.CallToolParams{Name: "send_key", Arguments: map[string]any{"key": "enter"}})
				done <- err
			}()
			synctest.Wait()
		}
		if len(calls) != 1 {
			t.Fatalf("second input bypassed settling action lock: %d calls", len(calls))
		}
		first := <-calls
		for range 2 {
			if err := sdkReceive(t, done); err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := sdkReceive(t, calls).Sub(first); elapsed != delay {
			t.Fatalf("API action spacing = %s, want %s", elapsed, delay)
		}
	})
}

func TestPostInputDelayPrecedesObservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const delay = 200 * time.Millisecond
		started := time.Now()
		var calls []string
		caller := unitCaller(func(_ context.Context, method string, _, output any) error {
			calls = append(calls, method)
			if method == "capture_frame" {
				if elapsed := time.Since(started); elapsed != 30*time.Millisecond+delay {
					t.Errorf("observation began after %s, want complete action then %s", elapsed, delay)
				}
				return errors.New("fixture capture error")
			}
			time.Sleep(30 * time.Millisecond)
			return unitAssign(output, map[string]bool{"sent": true})
		})
		session := sdkConnect(t, newServer(t.Context(), mcpOptions{PostInputDelay: delay, Vision: &visionClient{model: "fixture"}}, caller))
		report, _ := waitReadReport(t, sdkTool(t, session, "send_key", map[string]any{"key": "enter", "wait_for": "condition"}, false))
		if !report.Input.Sent || report.Input.DurationMS != 30 || report.Observation.Status != "capture_error" || !slices.Equal(calls, []string{"send_key", "capture_frame"}) {
			t.Fatalf("delay changed observation semantics: %+v, %v", report, calls)
		}
	})
}
