package hid

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/linkdata/autopaws/ch9329"
)

func TestMouseAutomaticDimensions(t *testing.T) {
	for _, test := range []struct {
		name    string
		options MouseOptions
		capture Point
		size    Point
		want    Point
	}{
		{"both automatic", MouseOptions{}, Point{641, 481}, Point{641, 481}, Point{4095, 4095}},
		{"fixed width", MouseOptions{Width: 321}, Point{641, 481}, Point{321, 481}, Point{4095, 4095}},
		{"fixed height", MouseOptions{Height: 241}, Point{641, 481}, Point{641, 241}, Point{4095, 4095}},
		{"both fixed", MouseOptions{Width: 321, Height: 241}, Point{641, 481}, Point{321, 241}, Point{4095, 4095}},
		{"one pixel width", MouseOptions{}, Point{1, 481}, Point{1, 481}, Point{0, 4095}},
		{"one pixel height", MouseOptions{}, Point{641, 1}, Point{641, 1}, Point{4095, 0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, mouse, transport := mouseFixture(t, test.options)
			if err := mouse.SetMappingCapture(t.Context(), MappingCapture{Device: "fixture", Width: test.capture.X, Height: test.capture.Y, Generation: 1, Sequence: 1}); err != nil {
				t.Fatal(err)
			}
			if err := mouse.MoveAbs(t.Context(), test.size.X-1, test.size.Y-1); err != nil {
				t.Fatal(err)
			}
			frames := browserFrames(transport)
			if len(frames) != 1 || !bytes.Equal(frames[0], ch9329.MouseAbsolute(0, test.want.X, test.want.Y, 0)) {
				t.Fatalf("resolved endpoint reports = %x", frames)
			}
			for _, point := range []Point{{test.size.X, 0}, {0, test.size.Y}} {
				if err := mouse.MoveAbs(t.Context(), point.X, point.Y); !errors.Is(err, ErrCoordinates) {
					t.Fatalf("out-of-bounds point %v: %v", point, err)
				}
			}
			if len(browserFrames(transport)) != 1 {
				t.Fatal("out-of-bounds point emitted input")
			}
		})
	}
}

func TestMouseAutomaticDimensionsBeforeCapture(t *testing.T) {
	_, mouse, transport := mouseFixture(t, MouseOptions{})
	for _, call := range []func() error{
		func() error { return mouse.MoveAbs(t.Context(), 0, 0) },
		func() error { return mouse.Down(t.Context(), "left", ButtonOptions{Position: &Point{}}) },
		func() error { return mouse.Up(t.Context(), "left", ButtonOptions{Position: &Point{}}) },
		func() error { return mouse.Click(t.Context(), "left", ButtonOptions{Position: &Point{}}) },
		func() error { return mouse.Drag(t.Context(), Point{}, Point{}, "left", "") },
	} {
		if err := call(); !errors.Is(err, ErrMappingUnavailable) {
			t.Fatalf("positioned input without capture = %v", err)
		}
	}
	if prepares, writes, _, _ := transport.snapshot(); prepares != 0 || writes != 0 {
		t.Fatal("unresolved pixel dimensions opened hardware")
	}
	if err := mouse.MoveRel(t.Context(), 1, -2); err != nil {
		t.Fatal(err)
	}
	if err := mouse.Down(t.Context(), "left", ButtonOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := mouse.Up(t.Context(), "left", ButtonOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, frame := range browserFrames(transport) {
		if frame[3] != 5 {
			t.Fatalf("unpositioned input emitted absolute report: %x", frame)
		}
	}
}

func TestMouseAutomaticPositionedActions(t *testing.T) {
	for _, test := range []struct {
		name string
		call func(*testing.T, *Mouse) error
		want [][]byte
	}{
		{"down", func(t *testing.T, mouse *Mouse) error {
			return mouse.Down(t.Context(), "left", ButtonOptions{Position: &Point{2, 4}})
		}, [][]byte{ch9329.MouseAbsolute(1, 4095, 4095, 0)}},
		{"up", func(t *testing.T, mouse *Mouse) error {
			return mouse.Up(t.Context(), "left", ButtonOptions{Position: &Point{2, 4}})
		}, [][]byte{ch9329.MouseAbsolute(0, 4095, 4095, 0)}},
		{"click", func(t *testing.T, mouse *Mouse) error {
			return mouse.Click(t.Context(), "left", ButtonOptions{Position: &Point{2, 4}})
		}, [][]byte{ch9329.MouseAbsolute(1, 4095, 4095, 0), ch9329.MouseAbsolute(0, 4095, 4095, 0)}},
		{"drag", func(t *testing.T, mouse *Mouse) error {
			return mouse.Drag(t.Context(), Point{1, 2}, Point{2, 4}, "left", "")
		}, [][]byte{ch9329.MouseAbsolute(1, 2048, 2048, 0), ch9329.MouseAbsolute(1, 4095, 4095, 0), ch9329.MouseAbsolute(0, 4095, 4095, 0)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				_, mouse, transport := mouseFixture(t, MouseOptions{ButtonMode: "absolute"})
				if err := mouse.SetMappingCapture(t.Context(), MappingCapture{Device: "fixture", Width: 3, Height: 5, Generation: 1, Sequence: 1}); err != nil {
					t.Fatal(err)
				}
				if err := test.call(t, mouse); err != nil {
					t.Fatal(err)
				}
				frames := browserFrames(transport)
				if !slices.EqualFunc(frames, test.want, bytes.Equal) {
					t.Fatalf("reports = %x; want %x", frames, test.want)
				}
			})
		})
	}
}

func TestMouseAutomaticCaptureChangeRejectsQueuedAction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		controller, mouse, transport := mouseFixture(t, MouseOptions{})
		capture := MappingCapture{Device: "fixture", Width: 3, Height: 5, Generation: 1, Sequence: 1}
		if err := mouse.SetMappingCapture(t.Context(), capture); err != nil {
			t.Fatal(err)
		}
		if err := controller.acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- mouse.MoveAbs(t.Context(), 2, 4) }()
		synctest.Wait()
		capture.Width, capture.Height, capture.Sequence = 5, 9, 2
		changed := make(chan error, 1)
		go func() { changed <- mouse.SetMappingCapture(t.Context(), capture) }()
		synctest.Wait()
		<-controller.gate
		if err := <-done; !errors.Is(err, ErrMappingChanged) {
			t.Fatalf("queued old-size action = %v", err)
		}
		if err := <-changed; err != nil {
			t.Fatal(err)
		}
		if prepares, writes, _, _ := transport.snapshot(); prepares != 0 || writes != 0 {
			t.Fatal("queued old-size action touched hardware")
		}
		if err := mouse.MoveAbs(t.Context(), 2, 4); err != nil {
			t.Fatal(err)
		}
		frames := browserFrames(transport)
		if len(frames) != 1 || !bytes.Equal(frames[0], ch9329.MouseAbsolute(0, 2048, 2048, 0)) {
			t.Fatalf("new-size midpoint reports = %x", frames)
		}
	})
}

func TestBrowserNormalizedCoordinatesIgnoreAutomaticDimensions(t *testing.T) {
	controller, mouse, transport := mouseFixture(t, MouseOptions{})
	browser := NewBrowser(controller, mouse)
	for _, capture := range []MappingCapture{{}, {Device: "fixture", Width: 3, Height: 5, Generation: 1, Sequence: 1}} {
		if err := mouse.SetMappingCapture(t.Context(), capture); err != nil {
			t.Fatal(err)
		}
		if err := browser.Move(t.Context(), 1234, 3456); err != nil {
			t.Fatal(err)
		}
		frames := browserFrames(transport)
		if !bytes.Equal(frames[len(frames)-1], ch9329.MouseAbsolute(0, 1234, 3456, 0)) {
			t.Fatalf("browser normalized input changed: %x", frames)
		}
	}
}
