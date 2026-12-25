package sdkbody

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fforchino/vector-go-sdk/pkg/vectorpb"
	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// fakeVector is a robot's SDK server. It never was a robot: it shows that the
// right calls go out, not that a real Vector acts on them.
type fakeVector struct {
	vectorpb.UnimplementedExternalInterfaceServer
	events chan *vectorpb.Event
	hold   chan struct{}

	mu    sync.Mutex
	calls []string
}

func (v *fakeVector) note(format string, a ...any) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, fmt.Sprintf(format, a...))
}

func (v *fakeVector) log() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.Join(v.calls, "; ")
}

func (v *fakeVector) EventStream(_ *vectorpb.EventRequest, s vectorpb.ExternalInterface_EventStreamServer) error {
	for {
		select {
		case <-s.Context().Done():
			return nil
		case e, ok := <-v.events:
			if !ok {
				return errors.New("switched off")
			}
			if err := s.Send(&vectorpb.EventResponse{Event: e}); err != nil {
				return err
			}
		}
	}
}

func (v *fakeVector) BehaviorControl(s vectorpb.ExternalInterface_BehaviorControlServer) error {
	for {
		m, err := s.Recv()
		if err != nil {
			return nil
		}
		if c := m.GetControlRequest(); c != nil {
			v.note("control %s", c.GetPriority())
			s.Send(&vectorpb.BehaviorControlResponse{ResponseType: &vectorpb.BehaviorControlResponse_ControlGrantedResponse{
				ControlGrantedResponse: &vectorpb.ControlGrantedResponse{}}})
		}
		if m.GetControlRelease() != nil {
			v.note("release")
		}
	}
}

func (v *fakeVector) ConnectCube(context.Context, *vectorpb.ConnectCubeRequest) (*vectorpb.ConnectCubeResponse, error) {
	return &vectorpb.ConnectCubeResponse{Success: true, ObjectId: 7}, nil
}

func (v *fakeVector) SayText(_ context.Context, r *vectorpb.SayTextRequest) (*vectorpb.SayTextResponse, error) {
	v.note("say %s", r.GetText())
	return &vectorpb.SayTextResponse{}, nil
}

func (v *fakeVector) DriveStraight(ctx context.Context, r *vectorpb.DriveStraightRequest) (*vectorpb.DriveStraightResponse, error) {
	v.note("drive %v at %v", r.GetDistMm(), r.GetSpeedMmps())
	if r.GetDistMm() > 200 { // a long way: goes on until it is cancelled
		select {
		case <-v.hold:
		case <-ctx.Done():
		}
		return &vectorpb.DriveStraightResponse{Result: &vectorpb.ActionResult{Code: vectorpb.ActionResult_ACTION_RESULT_CANCELLED_WHILE_RUNNING}}, nil
	}
	return &vectorpb.DriveStraightResponse{Result: &vectorpb.ActionResult{}}, nil
}

func (v *fakeVector) CancelActionByIdTag(context.Context, *vectorpb.CancelActionByIdTagRequest) (*vectorpb.CancelActionByIdTagResponse, error) {
	v.note("cancel")
	return &vectorpb.CancelActionByIdTagResponse{}, nil
}

func (v *fakeVector) StopAllMotors(context.Context, *vectorpb.StopAllMotorsRequest) (*vectorpb.StopAllMotorsResponse, error) {
	v.note("stop motors")
	return &vectorpb.StopAllMotorsResponse{}, nil
}

func (v *fakeVector) SetCubeLights(_ context.Context, r *vectorpb.SetCubeLightsRequest) (*vectorpb.SetCubeLightsResponse, error) {
	v.note("cube %d %08x", r.GetObjectId(), r.GetOnColor())
	return &vectorpb.SetCubeLightsResponse{}, nil
}

func (v *fakeVector) AppIntent(_ context.Context, r *vectorpb.AppIntentRequest) (*vectorpb.AppIntentResponse, error) {
	v.note("intent %s", r.GetIntent())
	return &vectorpb.AppIntentResponse{}, nil
}

func robotState(status vectorpb.RobotStatus, touched bool) *vectorpb.Event {
	return &vectorpb.Event{EventType: &vectorpb.Event_RobotState{RobotState: &vectorpb.RobotState{
		Status: uint32(status), Pose: &vectorpb.PoseStruct{X: 10.4},
		TouchData: &vectorpb.TouchData{IsBeingTouched: touched}}}}
}

func object(e *vectorpb.ObjectEvent) *vectorpb.Event {
	return &vectorpb.Event{EventType: &vectorpb.Event_ObjectEvent{ObjectEvent: e}}
}

func tapped() *vectorpb.Event {
	return object(&vectorpb.ObjectEvent{ObjectEventType: &vectorpb.ObjectEvent_ObjectTapped{ObjectTapped: &vectorpb.ObjectTapped{ObjectId: 7}}})
}

func start(t *testing.T) (*lab.Lab, *Body, *fakeVector) {
	t.Helper()
	v := &fakeVector{events: make(chan *vectorpb.Event), hold: make(chan struct{})}
	srv := grpc.NewServer()
	vectorpb.RegisterExternalInterfaceServer(srv, v)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	cc, err := grpc.Dial(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	b := New("test", func() (vectorpb.ExternalInterfaceClient, error) {
		return vectorpb.NewExternalInterfaceClient(cc), nil
	}, func(string) {})
	l, err := lab.New(lab.Settings{Mode: lab.ModeReal, Robot: "test"}, b, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go l.Run(ctx)
	v.events <- robotState(vectorpb.RobotStatus_ROBOT_STATUS_IS_ON_CHARGER, false)
	waitFor(t, "the connection", func() bool { return l.Robot().Connected && b.cubeID() != nil })
	return l, b, v
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited too long for %s", what)
}

func run(l *lab.Lab, action, args string) error {
	_, err := l.Actions.Run(context.Background(), action, json.RawMessage(args))
	return err
}

func TestCommandsBecomeSDKCalls(t *testing.T) {
	l, _, v := start(t)
	for _, c := range [][2]string{
		{"robot_say", `{"text":"hi"}`},
		{"robot_drive", `{"mm":-50}`},
		{"robot_cube_lights", `{"colors":["#ff0000","#00ff00","#0000ff","#000000"]}`},
		{"robot_fetch_cube", ``},
		{"robot_sleep", `{}`},
	} {
		if err := run(l, c[0], c[1]); err != nil {
			t.Errorf("%s: %v", c[0], err)
		}
	}
	waitFor(t, "every call", func() bool { return strings.Count(v.log(), "release") == 2 })
	for _, want := range []string{"say hi", "drive -50 at 60", "cube 7 [ff0000ff 00ff00ff 0000ffff 000000ff]",
		"intent intent_imperative_fetchcube", "intent intent_system_sleep"} {
		if !strings.Contains(v.log(), want) {
			t.Errorf("%q is missing from: %s", want, v.log())
		}
	}
	if strings.Contains(v.log(), "OVERRIDE") {
		t.Error("the priority that switches off cliff detection was used")
	}
}

func TestDeepSleepIsRefusedAndSaidSo(t *testing.T) {
	l, _, v := start(t)
	if err := run(l, "robot_sleep", `{"deep":true}`); err == nil || strings.Contains(v.log(), "intent") {
		t.Errorf("got %v and %s", err, v.log())
	}
	for _, a := range l.Actions.List() {
		if a.Name == "robot_sleep" && !strings.Contains(a.Description, "light sleep only") {
			t.Errorf("an agent wouldn't know: %s", a.Description)
		}
	}
}

func TestStopCancelsTheDrive(t *testing.T) {
	l, _, v := start(t)
	defer close(v.hold)
	result := make(chan error, 1)
	go func() { result <- run(l, "robot_drive", `{"mm":400}`) }()
	waitFor(t, "the drive", func() bool { return strings.Contains(v.log(), "drive 400") })
	if err := l.Stop(context.Background()); err != nil {
		t.Error(err)
	}
	if err := <-result; err == nil {
		t.Error("a stopped drive can't have worked")
	}
	if !strings.Contains(v.log(), "stop motors") || !strings.Contains(v.log(), "cancel") {
		t.Error(v.log())
	}
}

func TestEventsAndLosingHim(t *testing.T) {
	l, _, v := start(t)
	v.events <- robotState(0, true)
	v.events <- robotState(0, true)
	v.events <- tapped()
	v.events <- tapped()
	v.events <- object(&vectorpb.ObjectEvent{ObjectEventType: &vectorpb.ObjectEvent_ObjectUpAxisChanged{
		ObjectUpAxisChanged: &vectorpb.ObjectUpAxisChanged{UpAxis: vectorpb.UpAxis_Y_NEGATIVE}}})
	find := func(name string) []lab.Event {
		var out []lab.Event
		for _, e := range l.Events.Recent() {
			if e.Name == name {
				out = append(out, e)
			}
		}
		return out
	}
	waitFor(t, "the taps", func() bool { return len(find("cube.tapped")) == 1 })
	if n := find("cube.tapped")[0].Data["count"]; n != 2 {
		t.Errorf("two quick taps counted as %v", n)
	}
	if len(find("touched")) != 1 || len(find("undocked")) != 1 {
		t.Errorf("one touch and one undocking expected: %v", l.Events.Recent())
	}
	if s := l.Robot().State; s["cube.up_axis"] != "-y" || s["docked"] != false {
		t.Errorf("state is %v", s)
	}
	close(v.events)
	waitFor(t, "him to be gone", func() bool { return !l.Robot().Connected && len(l.Robot().Capabilities) == 0 })
}
