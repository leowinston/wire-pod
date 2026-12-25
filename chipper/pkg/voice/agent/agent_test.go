package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeActions struct {
	ran   []string
	fail  map[string]error
	panic bool
	hang  bool
}

func (f *fakeActions) List(context.Context) []Action {
	return []Action{
		{Name: "lamp", Description: "Turns the lamp on or off", Parameters: json.RawMessage(`{"type":"object","properties":{"on":{"type":"boolean"}}}`)},
		{Name: "sleep", Description: "Sleeps"},
	}
}

func (f *fakeActions) Run(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if f.panic {
		panic("boom")
	}
	if f.hang {
		<-ctx.Done()
		return "", ctx.Err()
	}
	f.ran = append(f.ran, name+string(args))
	return name + " ok", f.fail[name]
}

// scripted plays back answers and records what it was asked.
type scripted struct {
	answers []Message
	asked   [][]Message
	must    []bool
	err     error
}

func (s *scripted) Next(_ context.Context, messages []Message, _ []Action, mustAnswer bool) (Message, error) {
	s.asked = append(s.asked, append([]Message(nil), messages...))
	s.must = append(s.must, mustAnswer)
	if s.err != nil {
		return Message{}, s.err
	}
	i := min(len(s.asked), len(s.answers)) - 1
	return s.answers[i], nil
}

func calls(cs ...Call) Message { return Message{Calls: cs} }

var request = []Message{{Role: RoleSystem, Text: "rules"}, {Role: RoleUser, Text: "turn the lights back on and go to sleep until nine"}}

func TestDoesSeveralStepsInOrder(t *testing.T) {
	acts := &fakeActions{}
	model := &scripted{answers: []Message{
		calls(Call{ID: "1", Name: "lamp", Args: `{"on":true}`}),
		calls(Call{ID: "2", Name: "lamp", Args: `{"on":false}`}, Call{ID: "3", Name: "sleep"}),
		{Text: " Good night. "},
	}}
	started := 0
	a := Agent{Model: model, Actions: acts, OnStart: func() {
		started++
		if len(acts.ran) != 0 {
			t.Error("OnStart came after an action")
		}
	}}
	reply, err := a.Do(context.Background(), request)
	if err != nil || reply.Text != "Good night." || len(reply.Steps) != 3 || started != 1 {
		t.Fatalf("%+v %v started=%d", reply, err, started)
	}
	if got := strings.Join(acts.ran, " "); got != `lamp{"on":true} lamp{"on":false} sleep{}` {
		t.Errorf("ran %s", got)
	}
	last := model.asked[2]
	if len(last) != 7 || last[3].CallID != "1" || last[3].Text != "lamp ok" || last[6].CallID != "3" {
		t.Errorf("history: %+v", last)
	}
	if len(request) != 2 {
		t.Error("changed the caller's messages")
	}
}

func TestFailuresGoBackToTheModel(t *testing.T) {
	for name, c := range map[string]struct {
		acts *fakeActions
		call Call
		want string
	}{
		"action fails":   {&fakeActions{fail: map[string]error{"lamp": errors.New("lamp is unplugged")}}, Call{Name: "lamp"}, "unplugged"},
		"unknown action": {&fakeActions{}, Call{Name: "rm"}, "no action called"},
		"bad json":       {&fakeActions{}, Call{Name: "lamp", Args: `{"on":`}, "JSON object"},
		"not an object":  {&fakeActions{}, Call{Name: "lamp", Args: `[1]`}, "JSON object"},
		"crash":          {&fakeActions{panic: true}, Call{Name: "lamp"}, "crashed"},
		"hang":           {&fakeActions{hang: true}, Call{Name: "lamp"}, "deadline"},
	} {
		t.Run(name, func(t *testing.T) {
			model := &scripted{answers: []Message{calls(c.call), {Text: "Sorry."}}}
			a := Agent{Model: model, Actions: c.acts, ActionTimeout: 20 * time.Millisecond}
			reply, err := a.Do(context.Background(), request)
			if err != nil || reply.Text != "Sorry." || reply.Steps[0].Err == nil {
				t.Fatalf("%+v %v", reply, err)
			}
			if told := model.asked[1][3].Text; !strings.HasPrefix(told, "FAILED") || !strings.Contains(told, c.want) {
				t.Errorf("model was told %q", told)
			}
		})
	}
}

func TestStopsAfterMaxSteps(t *testing.T) {
	acts := &fakeActions{}
	model := &scripted{answers: []Message{{Text: "still going", Calls: []Call{{Name: "lamp"}}}}}
	a := Agent{Model: model, Actions: acts, MaxSteps: 3}
	reply, err := a.Do(context.Background(), request)
	if err != nil || reply.Text != "still going" || len(acts.ran) != 2 || len(model.asked) != 3 {
		t.Fatalf("%+v %v ran=%v", reply, err, acts.ran)
	}
	if model.must[0] || model.must[1] || !model.must[2] {
		t.Errorf("mustAnswer was %v", model.must)
	}
}

func TestTooManyCallsAtOnce(t *testing.T) {
	acts := &fakeActions{}
	many := make([]Call, 50)
	for i := range many {
		many[i] = Call{Name: "lamp"}
	}
	a := Agent{Model: &scripted{answers: []Message{calls(many...), {Text: "ok"}}}, Actions: acts}
	if _, err := a.Do(context.Background(), request); err != nil || len(acts.ran) != maxCallsPerStep {
		t.Fatalf("ran %d, %v", len(acts.ran), err)
	}
}

func TestEndings(t *testing.T) {
	ctx := context.Background()
	if _, err := (&Agent{Model: &scripted{answers: []Message{{}}}}).Do(ctx, request); !errors.Is(err, ErrNoReply) {
		t.Errorf("empty answer: %v", err)
	}
	// silence after doing something is fine
	quiet := &Agent{Model: &scripted{answers: []Message{calls(Call{Name: "sleep"}), {}}}, Actions: &fakeActions{}}
	if reply, err := quiet.Do(ctx, request); err != nil || len(reply.Steps) != 1 || reply.Text != "" {
		t.Errorf("%+v %v", reply, err)
	}
	// no actions: it only talks
	talk := &scripted{answers: []Message{{Text: "hi"}}}
	if reply, err := (&Agent{Model: talk}).Do(ctx, request); err != nil || reply.Text != "hi" || !talk.must[0] {
		t.Errorf("%+v %v", reply, err)
	}
	started := false
	broken := &Agent{Model: &scripted{err: errors.New("no network")}, OnStart: func() { started = true }}
	if _, err := broken.Do(ctx, request); err == nil || started {
		t.Errorf("err=%v started=%v", err, started)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	stop := &Agent{Model: &scripted{answers: []Message{calls(Call{Name: "sleep"}, Call{Name: "sleep"})}}, Actions: &fakeActions{}}
	if reply, err := stop.Do(cancelled, request); !errors.Is(err, context.Canceled) || len(reply.Steps) != 1 {
		t.Errorf("%+v %v", reply, err)
	}
}
