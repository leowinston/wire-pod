// Package sdkbody is a real Vector with the firmware he shipped with, reached
// through the same SDK calls that the rest of wire-pod uses.
//
// What he does by himself, how deeply he sleeps and what wakes him are decided
// inside his own software, which these calls can't change. Where that makes a
// command do less than it says, its Capability carries a note.
package sdkbody

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fforchino/vector-go-sdk/pkg/vectorpb"
	"github.com/kercre123/wire-pod/chipper/pkg/lab"
)

// tapWindow is how long another tap still counts towards the same event.
const tapWindow = 400 * time.Millisecond

const (
	liftDownMM = 32
	liftUpMM   = 92
)

var errAway = errors.New("Vector isn't connected")

// Dial returns the robot's SDK client. It is called again after a lost
// connection.
type Dial func() (vectorpb.ExternalInterfaceClient, error)

// Body is the lab.Robot.
type Body struct {
	name string
	dial Dial
	logf func(string)

	mu     sync.Mutex
	client vectorpb.ExternalInterfaceClient // nil while he is away
	tag    int32

	cubeMu sync.Mutex
	cube   *uint32
}

func New(name string, dial Dial, logf func(string)) *Body {
	return &Body{name: name, dial: dial, logf: logf, tag: 2000000}
}

func (b *Body) Kind() string { return "stock" }

func (b *Body) Capabilities() []lab.Capability {
	if b.sdk() == nil {
		return nil
	}
	return []lab.Capability{
		{Command: "say"},
		{Command: "drive"},
		{Command: "turn"},
		{Command: "go_to", Note: "only the cube, and only when he has seen it. Use dock for the charger."},
		{Command: "dock"},
		{Command: "undock"},
		{Command: "lift"},
		{Command: "head"},
		{Command: "cube_lights"},
		{Command: "fetch_cube", Note: "this starts his own fetch and returns at once."},
		{Command: "sleep", Note: "light sleep only. deep and until are refused, because sound and touch can still wake him."},
		{Command: "wake"},
	}
}

func (b *Body) sdk() vectorpb.ExternalInterfaceClient {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client
}

// Run connects, listens, and tries again when he goes away.
func (b *Body) Run(ctx context.Context, host lab.Host) {
	wait := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := b.session(ctx, host)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			wait = time.Second
		}
		b.logf(fmt.Sprintf("lab: lost Vector, trying again in %s: %v", wait, err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, time.Minute)
	}
}

func (b *Body) session(ctx context.Context, host lab.Host) error {
	client, err := b.dial()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.EventStream(ctx, &vectorpb.EventRequest{
		ListType: &vectorpb.EventRequest_WhiteList{
			WhiteList: &vectorpb.FilterList{List: []string{"object_event", "robot_state"}},
		},
		ConnectionId: "wirepod-lab",
	})
	if err != nil {
		return err
	}
	// a stream opens before the robot has answered, so wait for his first word
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.client = client
	b.mu.Unlock()
	host.Connection(true, b.name)
	defer func() {
		b.mu.Lock()
		b.client = nil
		b.mu.Unlock()
		b.setCube(nil)
		host.Connection(false, b.name)
	}()
	go b.keepCube(ctx, client)

	l := &listener{host: host}
	defer l.close()
	for m := first; ; {
		l.handle(m.GetEvent())
		if e := m.GetEvent().GetObjectEvent(); e.GetCubeConnectionLost() != nil {
			b.setCube(nil)
		}
		if m, err = stream.Recv(); err != nil {
			return err
		}
	}
}

// keepCube keeps the cube connected: it reports nothing otherwise.
func (b *Body) keepCube(ctx context.Context, client vectorpb.ExternalInterfaceClient) {
	wait := 5 * time.Second
	for {
		if b.cubeID() == nil {
			resp, err := client.ConnectCube(ctx, &vectorpb.ConnectCubeRequest{})
			if err == nil && resp.GetSuccess() {
				id := resp.GetObjectId()
				b.setCube(&id)
				wait = 5 * time.Second
			} else {
				wait = min(wait*2, 5*time.Minute)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (b *Body) cubeID() *uint32 {
	b.cubeMu.Lock()
	defer b.cubeMu.Unlock()
	return b.cube
}

func (b *Body) setCube(id *uint32) {
	b.cubeMu.Lock()
	defer b.cubeMu.Unlock()
	b.cube = id
}

// listener turns the robot's own events into the lab's.
type listener struct {
	host lab.Host

	touched, docked, known bool
	lastState              time.Time

	mu    sync.Mutex
	taps  int
	timer *time.Timer
}

func (l *listener) handle(e *vectorpb.Event) {
	if s := e.GetRobotState(); s != nil {
		l.state(s)
	}
	o := e.GetObjectEvent()
	switch {
	case o.GetObjectTapped() != nil:
		l.tap()
	case o.GetObjectMoved() != nil:
		l.host.Event("cube.moved", nil)
	case o.GetObjectUpAxisChanged() != nil:
		if axis := axisName(o.GetObjectUpAxisChanged().GetUpAxis()); axis != "" {
			l.host.Event("cube.up_axis", map[string]any{"axis": axis})
		}
	}
}

// tap counts taps that follow each other quickly as one event.
func (l *listener) tap() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.taps++
	if l.timer != nil {
		l.timer.Stop()
	}
	n := l.taps
	l.timer = time.AfterFunc(tapWindow, func() {
		l.mu.Lock()
		if l.taps != n { // another tap came in just before this ran
			l.mu.Unlock()
			return
		}
		l.taps = 0
		l.mu.Unlock()
		l.host.Event("cube.tapped", map[string]any{"count": n})
	})
}

func (l *listener) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.timer != nil {
		l.timer.Stop()
	}
}

func (l *listener) state(s *vectorpb.RobotState) {
	touched := s.GetTouchData().GetIsBeingTouched()
	if touched && !l.touched {
		l.host.Event("touched", nil)
	}
	l.touched = touched

	docked := s.GetStatus()&uint32(vectorpb.RobotStatus_ROBOT_STATUS_IS_ON_CHARGER) != 0
	if l.known && docked != l.docked {
		name := "undocked"
		if docked {
			name = "docked"
		}
		l.host.State(map[string]any{"docked": docked})
		l.host.Event(name, nil)
	}
	l.docked, l.known = docked, true

	// he reports many times a second, and nothing here needs that
	if time.Since(l.lastState) < 200*time.Millisecond {
		return
	}
	l.lastState = time.Now()
	l.host.State(map[string]any{
		"docked":        docked,
		"carrying_cube": s.GetStatus()&uint32(vectorpb.RobotStatus_ROBOT_STATUS_IS_CARRYING_BLOCK) != 0,
		"x_mm":          math.Round(float64(s.GetPose().GetX())),
		"y_mm":          math.Round(float64(s.GetPose().GetY())),
		"heading_deg":   math.Round(float64(s.GetPoseAngleRad()) * 180 / math.Pi),
	})
}

func axisName(a vectorpb.UpAxis) string {
	switch a {
	case vectorpb.UpAxis_X_NEGATIVE:
		return "-x"
	case vectorpb.UpAxis_X_POSITIVE:
		return "+x"
	case vectorpb.UpAxis_Y_NEGATIVE:
		return "-y"
	case vectorpb.UpAxis_Y_POSITIVE:
		return "+y"
	case vectorpb.UpAxis_Z_NEGATIVE:
		return "-z"
	case vectorpb.UpAxis_Z_POSITIVE:
		return "+z"
	}
	return ""
}

func (b *Body) Do(ctx context.Context, name string, raw json.RawMessage) error {
	client := b.sdk()
	if client == nil {
		return errAway
	}
	var args struct {
		Text   string
		MM     float64
		MMS    float64 `json:"mm_s"`
		Deg    float64
		Target string
		Up     bool
		Colors []string
		Until  string
		Deep   bool
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return err
	}
	switch name {
	case "say":
		return b.withControl(ctx, client, func() error {
			_, err := client.SayText(ctx, &vectorpb.SayTextRequest{Text: args.Text, UseVectorVoice: true, DurationScalar: 1})
			return err
		})
	case "drive":
		if args.MMS == 0 {
			args.MMS = 60
		}
		return b.move(ctx, client, func(tag int32) (*vectorpb.ActionResult, error) {
			r, err := client.DriveStraight(ctx, &vectorpb.DriveStraightRequest{
				DistMm: float32(args.MM), SpeedMmps: float32(args.MMS), IdTag: tag})
			return r.GetResult(), err
		})
	case "turn":
		return b.move(ctx, client, func(tag int32) (*vectorpb.ActionResult, error) {
			r, err := client.TurnInPlace(ctx, &vectorpb.TurnInPlaceRequest{AngleRad: rad(args.Deg), IdTag: tag})
			return r.GetResult(), err
		})
	case "go_to":
		if args.Target != "cube" {
			return errors.New("he can only go to the cube this way: use dock for the charger")
		}
		cube := b.cubeID()
		if cube == nil {
			return errors.New("the cube isn't connected")
		}
		return b.move(ctx, client, func(tag int32) (*vectorpb.ActionResult, error) {
			r, err := client.GoToObject(ctx, &vectorpb.GoToObjectRequest{
				ObjectId: int32(*cube), DistanceFromObjectOriginMm: 80, IdTag: tag})
			return r.GetResult(), err
		})
	case "lift":
		height := float32(liftDownMM)
		if args.Up {
			height = liftUpMM
		}
		return b.move(ctx, client, func(tag int32) (*vectorpb.ActionResult, error) {
			r, err := client.SetLiftHeight(ctx, &vectorpb.SetLiftHeightRequest{
				HeightMm: height, MaxSpeedRadPerSec: 10, AccelRadPerSec2: 10, IdTag: tag})
			return r.GetResult(), err
		})
	case "head":
		return b.move(ctx, client, func(tag int32) (*vectorpb.ActionResult, error) {
			r, err := client.SetHeadAngle(ctx, &vectorpb.SetHeadAngleRequest{
				AngleRad: rad(args.Deg), MaxSpeedRadPerSec: 10, AccelRadPerSec2: 10, IdTag: tag})
			return r.GetResult(), err
		})
	case "dock":
		return b.withControl(ctx, client, func() error {
			r, err := client.DriveOnCharger(ctx, &vectorpb.DriveOnChargerRequest{})
			return behaviorError(r.GetResult(), err)
		})
	case "undock":
		return b.withControl(ctx, client, func() error {
			r, err := client.DriveOffCharger(ctx, &vectorpb.DriveOffChargerRequest{})
			return behaviorError(r.GetResult(), err)
		})
	case "cube_lights":
		return b.lights(ctx, client, args.Colors)
	case "fetch_cube":
		// asking the way a voice command does keeps his own way of doing it
		return intent(ctx, client, "intent_imperative_fetchcube")
	case "sleep":
		if args.Deep || args.Until != "" {
			return errors.New("this Vector's own software decides what wakes him, so he can only sleep lightly and with no set time")
		}
		return intent(ctx, client, "intent_system_sleep")
	case "wake":
		return b.withControl(ctx, client, func() error { return nil })
	}
	return fmt.Errorf("he can't do %s", name)
}

// Stop stops the motors. The movement under way was given up on by then, and
// move cancels it.
func (b *Body) Stop(ctx context.Context) error {
	client := b.sdk()
	if client == nil {
		return errAway
	}
	_, err := client.StopAllMotors(ctx, &vectorpb.StopAllMotorsRequest{})
	return err
}

func (b *Body) move(ctx context.Context, client vectorpb.ExternalInterfaceClient, f func(tag int32) (*vectorpb.ActionResult, error)) error {
	return b.withControl(ctx, client, func() error {
		b.mu.Lock()
		b.tag++
		tag := b.tag
		b.mu.Unlock()
		r, err := f(tag)
		if ctx.Err() != nil {
			// giving up on the answer doesn't end what he is doing
			cancelCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer done()
			client.CancelActionByIdTag(cancelCtx, &vectorpb.CancelActionByIdTagRequest{IdTag: uint32(tag)})
		}
		if err != nil {
			return err
		}
		if code := r.GetCode(); code != vectorpb.ActionResult_ACTION_RESULT_SUCCESS {
			return fmt.Errorf("he couldn't finish: %s", strings.ToLower(strings.ReplaceAll(code.String(), "_", " ")))
		}
		return nil
	})
}

// withControl runs f while his own behaviour is paused. It asks at the default
// priority, never the one that overrides everything: that one also switches
// off his cliff detection.
func (b *Body) withControl(ctx context.Context, client vectorpb.ExternalInterfaceClient, f func() error) error {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := client.BehaviorControl(streamCtx)
	if err != nil {
		return err
	}
	err = stream.Send(&vectorpb.BehaviorControlRequest{
		RequestType: &vectorpb.BehaviorControlRequest_ControlRequest{
			ControlRequest: &vectorpb.ControlRequest{Priority: vectorpb.ControlRequest_DEFAULT},
		},
	})
	if err != nil {
		return err
	}
	granted := make(chan error, 1)
	go func() {
		for {
			m, err := stream.Recv()
			if err != nil {
				granted <- err
				return
			}
			if m.GetControlGrantedResponse() != nil {
				granted <- nil
				return
			}
		}
	}()
	select {
	case err := <-granted:
		if err != nil {
			return err
		}
	case <-time.After(10 * time.Second):
		return errors.New("he is busy with something he won't put down")
	case <-ctx.Done():
		return ctx.Err()
	}
	err = f()
	stream.Send(&vectorpb.BehaviorControlRequest{
		RequestType: &vectorpb.BehaviorControlRequest_ControlRelease{ControlRelease: &vectorpb.ControlRelease{}},
	})
	stream.CloseSend()
	return err
}

func (b *Body) lights(ctx context.Context, client vectorpb.ExternalInterfaceClient, colors []string) error {
	cube := b.cubeID()
	if cube == nil {
		return errors.New("the cube isn't connected")
	}
	rgba := make([]uint32, 4)
	for i := range rgba {
		n, err := strconv.ParseUint(strings.TrimPrefix(colors[i], "#"), 16, 32)
		if err != nil {
			return err
		}
		rgba[i] = uint32(n)<<8 | 0xff
	}
	same := func(v uint32) []uint32 { return []uint32{v, v, v, v} }
	_, err := client.SetCubeLights(ctx, &vectorpb.SetCubeLightsRequest{
		ObjectId: *cube, OnColor: rgba, OffColor: rgba,
		OnPeriodMs: same(250), OffPeriodMs: same(0),
		TransitionOnPeriodMs: same(0), TransitionOffPeriodMs: same(0),
		Offset: []int32{0, 0, 0, 0}, MakeRelative: vectorpb.SetCubeLightsRequest_OFF,
	})
	return err
}

func intent(ctx context.Context, client vectorpb.ExternalInterfaceClient, name string) error {
	_, err := client.AppIntent(ctx, &vectorpb.AppIntentRequest{Intent: name})
	return err
}

func behaviorError(r vectorpb.BehaviorResults, err error) error {
	if err != nil {
		return err
	}
	if r != vectorpb.BehaviorResults_BEHAVIOR_COMPLETE_STATE {
		return errors.New("he couldn't finish")
	}
	return nil
}

func rad(deg float64) float32 { return float32(deg * math.Pi / 180) }
