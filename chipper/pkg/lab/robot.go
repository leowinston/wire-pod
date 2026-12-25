package lab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"
)

// Robot is one way of reaching a Vector. The rest of the lab never asks which
// one it has: it asks what the robot can do.
//
// There are two backends today. simbody is the simulated body, and sdkbody is a
// robot with the firmware it shipped with. A third belongs here later: a robot
// whose firmware the owner can change. It would offer the same commands with
// more behind them (a sleep that nothing but its time or a wake command ends),
// and implement Tunable for the settings that only his own software has, such
// as what he does when he is left alone.
type Robot interface {
	// Kind is a short name for the backend, like "simulator".
	Kind() string
	// Run keeps the connection up and reports to host until ctx ends.
	Run(ctx context.Context, host Host)
	// Capabilities lists the commands that work right now. Empty while the
	// robot is away.
	Capabilities() []Capability
	// Do carries out one command from commands.go. args has passed that
	// command's schema. It returns when the robot has finished, or an error.
	Do(ctx context.Context, command string, args json.RawMessage) error
	// Stop ends all motion at once.
	Stop(ctx context.Context) error
}

// Capability is a command that a robot can carry out.
type Capability struct {
	Command string `json:"command"`
	// Note says where this robot falls short of the command's description. It
	// is added to the description, so an agent knows it too.
	Note string `json:"note,omitempty"`
}

// Tunable is for a robot whose own settings can be changed from here. When a
// backend implements it, the actions robot_settings and robot_change_setting
// appear by themselves.
type Tunable interface {
	Settings(ctx context.Context) ([]Setting, error)
	ChangeSetting(ctx context.Context, key string, value json.RawMessage) error
}

// Setting is one thing about the robot itself that can be changed.
type Setting struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Value       json.RawMessage `json:"value"`
}

// Host is what a Robot reports to.
type Host interface {
	// Connection says that the robot came or went.
	Connection(connected bool, body string)
	// Event says that something happened.
	Event(name string, data map[string]any)
	// State changes what is known about the robot. Keys that are left out stay
	// as they were.
	State(changes map[string]any)
}

// Status is what is known about the robot now.
type Status struct {
	Kind         string         `json:"kind"`
	Connected    bool           `json:"connected"`
	Body         string         `json:"body"`
	Since        time.Time      `json:"since"`
	Busy         string         `json:"busy"`
	Capabilities []Capability   `json:"capabilities"`
	State        map[string]any `json:"state"`
}

var (
	errStopped = errors.New("stopped")
	errAway    = errors.New("the robot isn't connected")
)

// robotAddon offers a Robot's commands as actions, and is the one place where
// they are kept safe: one movement at a time, and a movement that is given up
// on is stopped.
type robotAddon struct {
	robot   Robot
	bus     *Bus
	stopAll func(ctx context.Context) error

	mu        sync.Mutex
	connected bool
	body      string
	since     time.Time
	state     map[string]any
	busy      string
	cancel    context.CancelCauseFunc
}

func newRobotAddon(robot Robot, bus *Bus) *robotAddon {
	return &robotAddon{robot: robot, bus: bus, since: time.Now(), state: map[string]any{}}
}

func (a *robotAddon) Name() string { return "robot" }

func (a *robotAddon) Actions() []Action {
	stop := a.stopAll
	if stop == nil {
		stop = a.stop
	}
	out := []Action{{
		Name:        "stop",
		Description: "Stop all of Vector's movement at once.",
		Timeout:     5 * time.Second,
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			return "stopped", stop(ctx)
		},
	}}
	for _, c := range a.robot.Capabilities() {
		cmd, ok := commands[c.Command]
		if !ok {
			continue
		}
		name, desc := c.Command, cmd.description
		if c.Note != "" {
			desc += " On this robot: " + c.Note
		}
		out = append(out, Action{
			Name:        name,
			Description: desc,
			Parameters:  cmd.parameters,
			Timeout:     cmd.timeout,
			Run: func(ctx context.Context, args json.RawMessage) (string, error) {
				return "done", a.do(ctx, name, cmd, args)
			},
		})
	}
	if t, ok := a.robot.(Tunable); ok && a.isConnected() {
		out = append(out, tuningActions(t)...)
	}
	return out
}

func (a *robotAddon) do(ctx context.Context, name string, cmd command, args json.RawMessage) error {
	if cmd.check != nil {
		if err := cmd.check(args); err != nil {
			return err
		}
	}
	if !cmd.moves {
		return a.robot.Do(ctx, name, args)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	a.mu.Lock()
	if a.busy != "" {
		busy := a.busy
		a.mu.Unlock()
		return fmt.Errorf("Vector is still busy with %s: wait, or stop him first", busy)
	}
	a.busy, a.cancel = name, cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy, a.cancel = "", nil
		a.mu.Unlock()
	}()
	err := a.robot.Do(ctx, name, args)
	if cause := context.Cause(ctx); cause != nil {
		// timed out, or nobody is waiting any more: don't leave him moving
		if !errors.Is(cause, errStopped) {
			a.halt()
		}
		if errors.Is(cause, context.DeadlineExceeded) {
			return fmt.Errorf("%s took too long, so he was stopped", name)
		}
		return cause
	}
	return err
}

func (a *robotAddon) halt() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a.robot.Stop(ctx)
}

func (a *robotAddon) stop(ctx context.Context) error {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel(errStopped)
	}
	a.mu.Unlock()
	return a.robot.Stop(ctx)
}

func (a *robotAddon) isConnected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.connected
}

func (a *robotAddon) status() Status {
	caps := a.robot.Capabilities()
	if caps == nil {
		caps = []Capability{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return Status{
		Kind: a.robot.Kind(), Connected: a.connected, Body: a.body, Since: a.since,
		Busy: a.busy, Capabilities: caps, State: maps.Clone(a.state),
	}
}

func (a *robotAddon) stateNow() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return maps.Clone(a.state)
}

func (a *robotAddon) Connection(connected bool, body string) {
	a.mu.Lock()
	if a.connected == connected {
		a.mu.Unlock()
		return
	}
	a.connected, a.body, a.since = connected, body, time.Now()
	// what was known about him may be out of date by the time he is back
	a.state = map[string]any{}
	if !connected && a.cancel != nil {
		a.cancel(errAway)
	}
	a.mu.Unlock()
	name := EventRobotDisconnected
	if connected {
		name = EventRobotConnected
	}
	a.bus.Publish(name, a.robot.Kind(), map[string]any{"body": body})
}

func (a *robotAddon) Event(name string, data map[string]any) {
	if name == "cube.up_axis" {
		// which way up the cube lies is worth remembering: a rule can give the
		// same tap another meaning on another side
		a.State(map[string]any{"cube.up_axis": data["axis"]})
	}
	a.bus.Publish(name, a.robot.Kind(), data)
}

func (a *robotAddon) State(changes map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.Copy(a.state, changes)
}

func tuningActions(t Tunable) []Action {
	return []Action{{
		Name:        "settings",
		Description: "List the settings in Vector's own software that can be changed, with their values.",
		Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
			s, err := t.Settings(ctx)
			if err != nil {
				return "", err
			}
			out, err := json.Marshal(s)
			return string(out), err
		},
	}, {
		Name:        "change_setting",
		Description: "Change one of the settings that robot_settings lists. value is JSON, written as text.",
		Parameters: json.RawMessage(`{"type":"object","required":["key","value"],"properties":{
			"key":{"type":"string","maxLength":100},
			"value":{"type":"string","maxLength":2000}}}`),
		Run: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in struct{ Key, Value string }
			if err := json.Unmarshal(args, &in); err != nil {
				return "", err
			}
			if !json.Valid([]byte(in.Value)) {
				return "", errors.New("value must be JSON")
			}
			return "changed", t.ChangeSetting(ctx, in.Key, json.RawMessage(in.Value))
		},
	}}
}
