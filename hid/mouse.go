package hid

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"time"

	"github.com/linkdata/autopaws/ch9329"
)

var (
	ErrScreenSize  = errors.New("invalid target screen size")
	ErrCoordinates = errors.New("mouse coordinates out of range")
	ErrButton      = errors.New("unknown mouse button")
	ErrButtonMode  = errors.New("unknown mouse button mode")
	ErrMovement    = errors.New("relative mouse movement out of range")
)

// Point is an X/Y coordinate pair.
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// MouseOptions defines the target size and default button-report mode.
//
// Each zero dimension uses the corresponding size last bound by
// [Mouse.SetMappingCapture]. Until both are known, positioned pixel input returns
// [ErrMappingUnavailable].
// ButtonMode is "relative" (also the empty default) or "absolute".
type MouseOptions struct {
	Width, Height int
	ButtonMode    string
	MappingMode   string // Empty or "legacy" uses identity; "extended" requires geometry.
	// AbsoluteRefresh refreshes cached axes before positioning and new presses.
	AbsoluteRefresh bool
}

// ButtonOptions optionally positions a button action and overrides its mode.
//
// A nil Position omits explicit positioning. Empty Mode uses the configured
// default. The point is copied before admission.
type ButtonOptions struct {
	Position *Point
	Mode     string
}

// Mouse shares its controller's held input and complete-action gate.
type Mouse struct {
	controller      *Controller
	width, height   int
	relative        bool
	absoluteRefresh bool
	mapping         *mouseMapping
}

// NewMouse validates target dimensions and mode without opening hardware.
func NewMouse(controller *Controller, options MouseOptions) (*Mouse, error) {
	if controller == nil {
		panic("hid: nil mouse controller")
	}
	if options.Width < 0 || options.Height < 0 {
		return nil, fmt.Errorf("%w: %dx%d", ErrScreenSize, options.Width, options.Height)
	}
	relative, err := buttonMode(options.ButtonMode)
	if err != nil {
		return nil, err
	}
	if options.MappingMode != "" && options.MappingMode != "legacy" && options.MappingMode != "extended" {
		return nil, ErrMapping
	}
	mapping := newMouseMapping()
	if options.MappingMode == "extended" {
		mapping.state.Mode = "extended"
		mapping.state.Ready = false
		mapping.state.Transform = nil
		mapping.state.Message = "apply display geometry"
	}
	return &Mouse{controller: controller, width: options.Width, height: options.Height, relative: relative, absoluteRefresh: options.AbsoluteRefresh, mapping: mapping}, nil
}

// ButtonMode reports the configured default for mouse button actions.
func (mouse *Mouse) ButtonMode() string {
	if mouse.relative {
		return "relative"
	}
	return "absolute"
}

func buttonMode(mode string) (bool, error) {
	switch mode {
	case "", "relative":
		return true, nil
	case "absolute":
		return false, nil
	default:
		return false, fmt.Errorf("%w: %q", ErrButtonMode, mode)
	}
}

func (mouse *Mouse) relativeButtonMode(override string) (bool, error) {
	if override == "" {
		return mouse.relative, nil
	}
	return buttonMode(override)
}

func pixelPosition(point Point, width, height int) (Point, error) {
	if point.X < 0 || point.X >= width || point.Y < 0 || point.Y >= height {
		return Point{}, fmt.Errorf("%w: (%d,%d) in %dx%d", ErrCoordinates, point.X, point.Y, width, height)
	}
	return Point{pixelToHID(point.X, width), pixelToHID(point.Y, height)}, nil
}

func pixelToHID(pixel, dimension int) int {
	if dimension == 1 {
		return 0
	}
	denominator := uint64(dimension - 1)
	high, low := bits.Mul64(uint64(pixel), 4095)
	low, carry := bits.Add64(low, denominator/2, 0)
	value, _ := bits.Div64(high+carry, low, denominator)
	return int(value)
}

type buttonPlan struct {
	bit        byte
	position   Point
	positioned bool
	relative   bool
	revision   uint64
}

func (mouse *Mouse) planButton(button string, options ButtonOptions) (buttonPlan, error) {
	var plan buttonPlan
	switch button {
	case "", "left":
		plan.bit = 1
	case "right":
		plan.bit = 2
	case "middle":
		plan.bit = 4
	default:
		return plan, fmt.Errorf("%w: %q", ErrButton, button)
	}
	var err error
	plan.relative, err = mouse.relativeButtonMode(options.Mode)
	if err != nil {
		return plan, err
	}
	if options.Position != nil {
		plan.position = *options.Position
		plan.positioned = true
	}
	return plan, nil
}

// MoveAbs moves to a target-screen pixel, preserving held buttons.
func (mouse *Mouse) MoveAbs(ctx context.Context, x, y int) error {
	points, revision, err := mouse.prepareMapping(ctx, true, Point{x, y})
	if err != nil {
		return err
	}
	return mouse.runMapped(ctx, revision, func(current *action) error {
		return mouse.moveAbs(current, points[0])
	})
}

func (mouse *Mouse) mappedButton(ctx context.Context, button string, options ButtonOptions) (buttonPlan, error) {
	plan, err := mouse.planButton(button, options)
	if err != nil || !plan.positioned {
		return plan, err
	}
	points, revision, err := mouse.prepareMapping(ctx, true, plan.position)
	if err != nil {
		return buttonPlan{}, err
	}
	plan.position, plan.revision = points[0], revision
	return plan, nil
}

func (mouse *Mouse) runButton(ctx context.Context, plan buttonPlan, execute func(*action) error) error {
	if plan.positioned {
		return mouse.runMapped(ctx, plan.revision, execute)
	}
	return mouse.controller.run(ctx, releaseMouse, execute)
}

func (mouse *Mouse) moveAbs(current *action, position Point) error {
	controller := mouse.controller
	if mouse.absoluteRefresh && position != (Point{}) && controller.buttons|controller.absolutePending|controller.relativePending == 0 {
		// Some targets cache absolute axes even after relative or physical motion.
		neighbor := Point{position.X, position.Y ^ 1}
		if neighbor == (Point{}) {
			neighbor.X = 1
		}
		if err := current.write(ch9329.MouseAbsolute(0, neighbor.X, neighbor.Y, 0)); err != nil {
			return err
		}
	}
	return current.write(ch9329.MouseAbsolute(controller.absoluteButtons, position.X, position.Y, 0))
}

// MoveRel moves by -127..127 on each axis, preserving held buttons.
func (mouse *Mouse) MoveRel(ctx context.Context, dx, dy int) error {
	if dx < -127 || dx > 127 || dy < -127 || dy > 127 {
		return fmt.Errorf("%w: (%d,%d)", ErrMovement, dx, dy)
	}
	return mouse.controller.run(ctx, releaseMouse, func(current *action) error {
		return current.write(ch9329.MouseRelative(mouse.controller.relativeButtons, dx, dy, 0))
	})
}

// Scroll preserves held buttons and clamps wheel movement to -127..127.
func (mouse *Mouse) Scroll(ctx context.Context, amount int) error {
	return mouse.controller.run(ctx, releaseMouse, func(current *action) error {
		return current.write(ch9329.MouseRelative(mouse.controller.relativeButtons, 0, 0, amount))
	})
}

func (mouse *Mouse) setButtons(current *action, buttons byte, plan buttonPlan) error {
	controller := mouse.controller
	write := current.write
	if mouse.absoluteRefresh {
		write = current.writeExact
	}
	absOld := controller.absoluteButtons | controller.absolutePending
	relOld := controller.relativeButtons | controller.relativePending
	absNew, relNew := absOld&buttons, relOld&buttons
	newButtons := buttons &^ (absOld | relOld)
	if plan.positioned && !plan.relative {
		absNew |= newButtons
	} else {
		relNew |= newButtons
	}
	absSent := false
	if plan.positioned {
		// Position before new presses; release-only updates must stay exact.
		if mouse.absoluteRefresh && (absNew == absOld || absNew&^absOld != 0) {
			if err := mouse.moveAbs(current, plan.position); err != nil {
				return err
			}
		}
		// A possible hold can differ from the mask successfully positioned above.
		if !mouse.absoluteRefresh || absNew != absOld || absNew != controller.absoluteButtons {
			if err := write(ch9329.MouseAbsolute(absNew, plan.position.X, plan.position.Y, 0)); err != nil {
				return err
			}
		}
		absSent = true
	} else if absNew != absOld {
		// No target cursor feedback exists: release at the last absolute report.
		// Raw relative or external movement can make that position stale.
		point := controller.absolutePosition
		if err := write(ch9329.MouseAbsolute(absNew, point.X, point.Y, 0)); err != nil {
			return err
		}
		absSent = true
	}
	if !absSent || plan.relative || relNew != relOld {
		return write(ch9329.MouseRelative(relNew, 0, 0, 0))
	}
	return nil
}

// Down holds button, optionally moving first. Empty button means left.
func (mouse *Mouse) Down(ctx context.Context, button string, options ButtonOptions) error {
	plan, err := mouse.mappedButton(ctx, button, options)
	if err != nil {
		return err
	}
	return mouse.runButton(ctx, plan, func(current *action) error {
		return mouse.setButtons(current, mouse.controller.buttons|plan.bit, plan)
	})
}

// Up releases only button, preserving any other held buttons.
func (mouse *Mouse) Up(ctx context.Context, button string, options ButtonOptions) error {
	plan, err := mouse.mappedButton(ctx, button, options)
	if err != nil {
		return err
	}
	return mouse.runButton(ctx, plan, func(current *action) error {
		return mouse.setButtons(current, mouse.controller.buttons&^plan.bit, plan)
	})
}

// Click presses, holds for 10ms and releases button as one action.
//
// Other held buttons are preserved. Clicking an already held button ends with
// it released.
func (mouse *Mouse) Click(ctx context.Context, button string, options ButtonOptions) error {
	plan, err := mouse.mappedButton(ctx, button, options)
	if err != nil {
		return err
	}
	return mouse.runButton(ctx, plan, func(current *action) error {
		if err := mouse.setButtons(current, mouse.controller.buttons|plan.bit, plan); err != nil {
			return err
		}
		if err := wait(current.ctx, 10*time.Millisecond); err != nil {
			return err
		}
		return mouse.setButtons(current, mouse.controller.buttons&^plan.bit, plan)
	})
}

// Drag holds button from start to end with 50ms pauses before and after the move.
//
// The complete request is validated before preparing or emitting input.
func (mouse *Mouse) Drag(ctx context.Context, start, end Point, button, mode string) error {
	plan, err := mouse.planButton(button, ButtonOptions{Position: &start, Mode: mode})
	if err != nil {
		return err
	}
	points, revision, err := mouse.prepareMapping(ctx, true, plan.position, end)
	if err != nil {
		return err
	}
	plan.position, end = points[0], points[1]
	return mouse.runMapped(ctx, revision, func(current *action) error {
		if err := mouse.setButtons(current, mouse.controller.buttons|plan.bit, plan); err != nil {
			return err
		}
		if err := wait(current.ctx, 50*time.Millisecond); err != nil {
			return err
		}
		if err := mouse.moveAbs(current, end); err != nil {
			return err
		}
		if err := wait(current.ctx, 50*time.Millisecond); err != nil {
			return err
		}
		plan.position = end
		return mouse.setButtons(current, mouse.controller.buttons&^plan.bit, plan)
	})
}
