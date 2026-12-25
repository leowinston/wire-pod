package lab

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRobot carries out everything at once, except "drive", which goes on until
// it is given up on.
type fakeRobot struct {
	caps []Capability
	mu   sync.Mutex
	did  []string
	host Host
	up   chan struct{}
}

func newFakeRobot(commands ...string) *fakeRobot {
	r := &fakeRobot{up: make(chan struct{})}
	for _, c := range commands {
		r.caps = append(r.caps, Capability{Command: c})
	}
	return r
}

func (r *fakeRobot) Kind() string { return "fake" }
func (r *fakeRobot) Run(ctx context.Context, host Host) {
	r.host = host
	host.Connection(true, "test")
	close(r.up)
	<-ctx.Done()
}
func (r *fakeRobot) Capabilities() []Capability { return r.caps }
func (r *fakeRobot) note(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.did = append(r.did, s)
}
func (r *fakeRobot) log() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.did, " ")
}
func (r *fakeRobot) Do(ctx context.Context, command string, args json.RawMessage) error {
	r.note(command + string(args))
	if command == "drive" {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}
func (r *fakeRobot) Stop(context.Context) error { r.note("STOP"); return nil }

func startLab(t *testing.T, robot Robot, dir string) *Lab {
	t.Helper()
	l, err := New(Settings{Mode: ModeSimulator}, robot, dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go l.Run(ctx)
	if f, ok := robot.(*fakeRobot); ok {
		<-f.up
	}
	waitFor(t, "the rules to listen", func() bool {
		l.Events.mu.Lock()
		defer l.Events.mu.Unlock()
		return len(l.Events.subs) > 0
	})
	return l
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

func count(l *Lab, event string) int {
	n := 0
	for _, e := range l.Events.Recent() {
		if e.Name == event {
			n++
		}
	}
	return n
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func TestBusKeepsNewestForSlowSubscriber(t *testing.T) {
	b := NewBus(3)
	ch, cancel := b.Subscribe(2)
	for range 5 {
		b.Publish("touched", "test", nil)
	}
	if a, c := (<-ch).Seq, (<-ch).Seq; a != 4 || c != 5 {
		t.Errorf("got events %d and %d, want the newest two, 4 and 5", a, c)
	}
	if h := b.Recent(); len(h) != 3 || h[0].Seq != 3 {
		t.Errorf("history is %v", h)
	}
	cancel()
	cancel()
	if _, open := <-ch; open {
		t.Error("the channel should be closed")
	}
}

func TestEveryCommandHasAUsableSchema(t *testing.T) {
	var names []string
	for name := range commands {
		names = append(names, name)
	}
	r := newFakeRobot(names...)
	a := newRobotAddon(r, NewBus(1))
	acts := a.Actions()
	if len(acts) != len(commands)+1 {
		t.Fatalf("%d actions for %d commands and stop", len(acts), len(commands))
	}
	for _, act := range acts {
		if err := checkAction(act); err != nil {
			t.Error(err)
		}
		if act.Description == "" {
			t.Errorf("%s has no description", act.Name)
		}
	}
}

func TestArgumentsAreChecked(t *testing.T) {
	r := newFakeRobot("say", "turn", "head", "cube_lights", "go_to", "sleep", "lift")
	l := startLab(t, r, t.TempDir())
	bad := map[string][]string{
		"robot_say":         {`{}`, `{"text":5}`, `{"text":"hi","volume":9}`, `{"text":"` + strings.Repeat("a", 601) + `"}`, `nope`, `[]`},
		"robot_turn":        {`{"deg":361}`, `{"deg":"90"}`},
		"robot_head":        {`{"deg":46}`, `{"deg":-23}`},
		"robot_cube_lights": {`{"colors":["#ffffff"]}`, `{"colors":["red","red","red","red"]}`},
		"robot_go_to":       {`{"target":"moon"}`},
		"robot_sleep":       {`{"until":"tomorrow"}`, `{"until":"2001-01-01T00:00:00Z"}`, `{"deep":"yes"}`},
		"robot_lift":        {`{"up":1}`},
	}
	for action, all := range bad {
		for _, args := range all {
			if _, err := l.Actions.Run(context.Background(), action, raw(args)); err == nil {
				t.Errorf("%s accepted %.60s", action, args)
			}
		}
	}
	if r.log() != "" {
		t.Errorf("refused commands reached the robot: %s", r.log())
	}
	if _, err := l.Actions.Run(context.Background(), "robot_drive", raw(`{"mm":10}`)); !errors.Is(err, ErrUnknownAction) {
		t.Errorf("a command he can't do gave %v", err)
	}
	if msg, err := l.Actions.Run(context.Background(), "robot_say", raw(`{"text":"hi"}`)); err != nil || msg != "done" {
		t.Errorf("say: %q, %v", msg, err)
	}
}

func TestOneMovementAtATimeAndStop(t *testing.T) {
	r := newFakeRobot("say", "drive", "turn")
	l := startLab(t, r, t.TempDir())
	ctx := context.Background()
	result := make(chan error, 1)
	go func() {
		_, err := l.Actions.Run(ctx, "robot_drive", raw(`{"mm":100}`))
		result <- err
	}()
	waitFor(t, "the drive", func() bool { return l.Robot().Busy == "drive" })
	if _, err := l.Actions.Run(ctx, "robot_turn", raw(`{"deg":90}`)); err == nil || !strings.Contains(err.Error(), "busy with drive") {
		t.Errorf("a second movement gave %v", err)
	}
	if _, err := l.Actions.Run(ctx, "robot_say", raw(`{"text":"hi"}`)); err != nil {
		t.Errorf("he should be able to talk while driving: %v", err)
	}
	if _, err := l.Actions.Run(ctx, "robot_stop", nil); err != nil {
		t.Error(err)
	}
	if err := <-result; !errors.Is(err, errStopped) {
		t.Errorf("the stopped drive gave %v", err)
	}
	if _, err := l.Actions.Run(ctx, "robot_turn", raw(`{"deg":90}`)); err != nil {
		t.Errorf("he should be free again: %v", err)
	}
}

func TestAbandonedMovementIsStopped(t *testing.T) {
	r := newFakeRobot("drive")
	l := startLab(t, r, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := l.Actions.Run(ctx, "robot_drive", raw(`{"mm":100}`)); err == nil {
		t.Error("the drive should have been given up")
	}
	if !strings.HasSuffix(r.log(), "STOP") {
		t.Errorf("he was left moving: %s", r.log())
	}
}

func TestLosingTheRobotEndsMovement(t *testing.T) {
	r := newFakeRobot("drive")
	l := startLab(t, r, t.TempDir())
	r.host.State(map[string]any{"docked": true})
	result := make(chan error, 1)
	go func() {
		_, err := l.Actions.Run(context.Background(), "robot_drive", raw(`{"mm":100}`))
		result <- err
	}()
	waitFor(t, "the drive", func() bool { return l.Robot().Busy != "" })
	r.host.Connection(false, "test")
	if err := <-result; !errors.Is(err, errAway) {
		t.Errorf("got %v", err)
	}
	if s := l.Robot(); s.Connected || len(s.State) != 0 {
		t.Errorf("old knowledge was kept: %+v", s)
	}
}

func TestRuleFiresOnMatchAndState(t *testing.T) {
	r := newFakeRobot("say")
	l := startLab(t, r, t.TempDir())
	_, err := l.Rules.Put(Rule{
		Name: "Side tap", Enabled: true, On: "cube.tapped",
		Match: map[string]any{"count": 2.0},
		While: map[string]any{"cube.up_axis": []any{"+x", "-x"}},
		Do:    []Step{{Action: "robot_say", Args: raw(`{"text":"side"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tap := func(n int) { r.host.Event("cube.tapped", map[string]any{"count": n}) }
	tap(2) // which side is up isn't known yet
	r.host.Event("cube.up_axis", map[string]any{"axis": "+z"})
	tap(2) // wrong side
	r.host.Event("cube.up_axis", map[string]any{"axis": "-x"})
	tap(1) // wrong count
	time.Sleep(50 * time.Millisecond)
	if r.log() != "" {
		t.Fatalf("it fired too early: %s", r.log())
	}
	tap(2)
	waitFor(t, "the rule", func() bool { return r.log() == `say{"text":"side"}` })
	tap(2) // within the cooldown
	time.Sleep(50 * time.Millisecond)
	if n := count(l, EventRuleFired); n != 1 {
		t.Errorf("fired %d times", n)
	}
}

func TestStopEndsRunningRule(t *testing.T) {
	r := newFakeRobot("drive", "say")
	l := startLab(t, r, t.TempDir())
	if _, err := l.Rules.Put(Rule{Name: "go", Enabled: true, On: "touched", Do: []Step{
		{Action: "robot_drive", Args: raw(`{"mm":100}`)},
		{Action: "robot_say", Args: raw(`{"text":"never"}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	r.host.Event("touched", nil)
	waitFor(t, "the drive", func() bool { return l.Robot().Busy == "drive" })
	l.Stop(context.Background())
	waitFor(t, "the rule to end", func() bool { return count(l, EventRuleFailed) == 1 })
	if strings.Contains(r.log(), "never") {
		t.Error("the rule went on after stop")
	}
}

func TestRuleMayStopAndCarryOn(t *testing.T) {
	r := newFakeRobot("say")
	l := startLab(t, r, t.TempDir())
	if _, err := l.Rules.Put(Rule{Name: "hush", Enabled: true, On: "touched", Do: []Step{
		{Action: "robot_stop"}, {Action: "robot_say", Args: raw(`{"text":"ok"}`)},
	}}); err != nil {
		t.Fatal(err)
	}
	r.host.Event("touched", nil)
	waitFor(t, "both steps", func() bool { return r.log() == `STOP say{"text":"ok"}` })
}

func TestRulesAreKeptAndChangeLive(t *testing.T) {
	dir := t.TempDir()
	r := newFakeRobot("say")
	l := startLab(t, r, dir)
	step := []Step{{Action: "robot_say", Args: raw(`{"text":"hi"}`)}}
	first, err := l.Rules.Put(Rule{Name: "Say hi!", Enabled: true, On: "touched", Do: step})
	if err != nil || first.ID != "say-hi" {
		t.Fatalf("%+v, %v", first, err)
	}
	second, err := l.Rules.Put(Rule{Name: "Say hi!", On: "docked", Do: []Step{{Action: "lamp_on"}}})
	if err != nil || second.ID != "say-hi-2" {
		t.Fatalf("a rule for a device that is away: %+v, %v", second, err)
	}
	if err := l.Rules.Enable("say-hi", false); err != nil {
		t.Fatal(err)
	}
	r.host.Event("touched", nil)
	time.Sleep(30 * time.Millisecond)
	if r.log() != "" {
		t.Error("a rule that is off fired")
	}
	again := startLab(t, newFakeRobot("say"), dir)
	got := again.Rules.List()
	if len(got) != 2 || got[0].Enabled || got[1].ID != "say-hi-2" {
		t.Errorf("after a restart: %+v", got)
	}
	if err := again.Rules.Remove("say-hi"); err != nil {
		t.Error(err)
	}
	if err := again.Rules.Remove("say-hi"); !errors.Is(err, ErrNoRule) {
		t.Errorf("got %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*tmp*"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestBadRulesAreRefused(t *testing.T) {
	l := startLab(t, newFakeRobot("say"), t.TempDir())
	ok := []Step{{Action: "robot_say", Args: raw(`{"text":"hi"}`)}}
	for name, rule := range map[string]Rule{
		"no event":          {Do: ok},
		"starts from rules": {On: "rule.fired", Do: ok},
		"starts from acts":  {On: "action.done", Do: ok},
		"no steps":          {On: "touched"},
		"bad arguments":     {On: "touched", Do: []Step{{Action: "robot_say"}}},
		"bad action name":   {On: "touched", Do: []Step{{Action: "../x"}}},
		"bad id":            {ID: "A B", On: "touched", Do: ok},
	} {
		if _, err := l.Rules.Put(rule); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBrokenRulesFileIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RulesFile)
	os.WriteFile(path, []byte(`{"rules":[`), 0600)
	if _, err := New(Settings{Mode: ModeSimulator}, newFakeRobot(), dir); err == nil {
		t.Fatal("a broken file was accepted")
	}
	if raw, _ := os.ReadFile(path); string(raw) != `{"rules":[` {
		t.Error("the file was changed")
	}
}

type lamp struct{ on bool }

func (l *lamp) Name() string { return "lamp" }
func (l *lamp) Actions() []Action {
	return []Action{
		{Name: "on", Description: "Lamp on.", Run: func(context.Context, json.RawMessage) (string, error) { l.on = true; return "on", nil }},
		{Name: "crash", Run: func(context.Context, json.RawMessage) (string, error) { panic("oops") }},
	}
}

func TestAddons(t *testing.T) {
	l := startLab(t, newFakeRobot("say"), t.TempDir())
	device := &lamp{}
	if err := l.Actions.Register(device); err != nil {
		t.Fatal(err)
	}
	if err := l.Actions.Register(device); err == nil {
		t.Error("the same name was accepted twice")
	}
	if msg, err := l.Actions.Run(context.Background(), "lamp_on", nil); err != nil || msg != "on" || !device.on {
		t.Errorf("%q, %v", msg, err)
	}
	if _, err := l.Actions.Run(context.Background(), "lamp_crash", nil); err == nil {
		t.Error("a crash should come back as an error")
	}
	for _, a := range l.Actions.List() {
		if !fullNameRe.MatchString(a.Name) || len(a.Name) > 64 || !json.Valid(a.Parameters) {
			t.Errorf("%+v", a)
		}
	}
	l.Actions.Unregister("lamp")
	if _, err := l.Actions.Run(context.Background(), "lamp_on", nil); !errors.Is(err, ErrUnknownAction) {
		t.Errorf("got %v", err)
	}
	odd := Action{Name: "x", Parameters: raw(`{"type":"object","oneOf":[]}`), Run: device.Actions()[0].Run}
	if err := checkAction(odd); err == nil {
		t.Error("a schema keyword that isn't checked was accepted")
	}
}

// tunableRobot stands in for a robot whose own software can be changed.
type tunableRobot struct {
	*fakeRobot
	idle string
}

func (r *tunableRobot) Settings(context.Context) ([]Setting, error) {
	return []Setting{{Key: "idle", Description: "what he does when left alone", Value: raw(`"` + r.idle + `"`)}}, nil
}
func (r *tunableRobot) ChangeSetting(_ context.Context, key string, value json.RawMessage) error {
	return json.Unmarshal(value, &r.idle)
}

func TestTunableRobotOffersItsSettings(t *testing.T) {
	r := &tunableRobot{fakeRobot: newFakeRobot("say"), idle: "explore"}
	l := startLab(t, r, t.TempDir())
	<-r.up
	ctx := context.Background()
	if _, err := l.Actions.Run(ctx, "robot_change_setting", raw(`{"key":"idle","value":"\"nap\""}`)); err != nil {
		t.Fatal(err)
	}
	if msg, err := l.Actions.Run(ctx, "robot_settings", nil); err != nil || !strings.Contains(msg, `"nap"`) {
		t.Errorf("%q, %v", msg, err)
	}
	plain := startLab(t, newFakeRobot("say"), t.TempDir())
	if err := plain.Actions.Check("robot_settings", nil); !errors.Is(err, ErrUnknownAction) {
		t.Error("a robot that can't be tuned offers settings")
	}
}

func TestSettings(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	dir := t.TempDir()
	s, err := LoadSettings(dir, env())
	if err != nil || s.Mode != ModeReal || s.On() {
		t.Errorf("the default must leave wire-pod as it was: %+v, %v", s, err)
	}
	if _, err := LoadSettings(dir, env("WIREPOD_MODE", "simulater")); err == nil {
		t.Error("a misspelled mode was accepted")
	}
	for _, o := range []string{"*", "localhost:5173", "http://localhost:5173/page", "http://a b"} {
		if _, err := LoadSettings(dir, env("WIREPOD_DORM_ORIGINS", o)); err == nil {
			t.Errorf("origin %q was accepted", o)
		}
	}
	os.WriteFile(filepath.Join(dir, SettingsFile), []byte(`{"mode":"simulator","dorm_origins":["http://localhost:4000/"]}`), 0600)
	s, err = LoadSettings(dir, env())
	if err != nil || s.Mode != ModeSimulator || !s.On() || s.DormOrigins[0] != "http://localhost:4000" {
		t.Errorf("%+v, %v", s, err)
	}
	if s, _ = LoadSettings(dir, env("WIREPOD_MODE", "real")); s.Mode != ModeReal {
		t.Error("the environment should win")
	}
}

func TestClockData(t *testing.T) {
	d := clockData(time.Date(2030, 1, 4, 7, 5, 0, 0, time.UTC))
	if !matches(map[string]any{"time": "07:05", "weekday": "friday", "hour": 7.0}, d) {
		t.Errorf("%v", d)
	}
}
