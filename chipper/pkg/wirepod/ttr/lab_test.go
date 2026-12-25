package wirepod_ttr

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
)

// lamp is an add-on that nothing here knows about.
type lamp struct{ log *journal }

func (lamp) Name() string { return "lamp" }
func (a lamp) Actions() []lab.Action {
	return []lab.Action{{
		Name: "set", Description: "Switches the lamp.",
		Parameters: json.RawMessage(`{"type":"object","required":["on"],"properties":{"on":{"type":"boolean"}}}`),
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			a.log.add("lamp " + string(args))
			return "it is on", nil
		},
	}}
}

func toolsOf(request map[string]any) []string {
	var out []string
	tools, _ := request["tools"].([]any)
	for _, tool := range tools {
		out = append(out, tool.(map[string]any)["function"].(map[string]any)["name"].(string))
	}
	return out
}

func lastMessage(request map[string]any) string {
	all := request["messages"].([]any)
	return all[len(all)-1].(map[string]any)["content"].(string)
}

func TestAddonsAddedLaterWorkAndTheRegistryChecks(t *testing.T) {
	log, p, _ := setup(t, &fakeRobot{},
		`{"role":"assistant","content":"I have no lamp."}`,
		call("a", "lamp_set", `{"on":"yes"}`),
		call("b", "robot_drive", `{"mm":90000}`),
		call("c", "lamp_set", `{"on":true}`),
		`{"role":"assistant","content":"The lamp is on."}`)
	ask := func() string {
		reply, err := AskAgent(context.Background(), esn, "lamp please", nil)
		if err != nil {
			t.Fatal(err)
		}
		return reply.Text
	}
	ask()
	if err := lab.Current().Actions.Register(lamp{log}); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got != "The lamp is on." {
		t.Error(got)
	}
	if slices.Contains(toolsOf(p.asked[0]), "lamp_set") || !slices.Contains(toolsOf(p.asked[1]), "lamp_set") {
		t.Errorf("before %q, after %q", toolsOf(p.asked[0]), toolsOf(p.asked[1]))
	}
	for i, want := range map[int]string{2: "FAILED: lamp_set", 3: "FAILED: robot_drive", 4: "it is on"} {
		if got := lastMessage(p.asked[i]); !strings.HasPrefix(got, want) {
			t.Errorf("request %d ends with %q, want %q", i, got, want)
		}
	}
	if got := log.all(); !slices.Equal(got, []string{`lamp {"on":true}`}) {
		t.Errorf("only the good call should have run: %q", got)
	}
}

func TestAnotherRobotCannotMoveTheLabsRobot(t *testing.T) {
	log, p, _ := setup(t, &fakeRobot{}, call("a", "robot_drive", `{"mm":50}`), `{"role":"assistant","content":"I can't."}`)
	if err := lab.Current().Actions.Register(lamp{log}); err != nil {
		t.Fatal(err)
	}
	if _, err := AskAgent(context.Background(), "11111111", "drive", nil); err != nil {
		t.Fatal(err)
	}
	if got := toolsOf(p.asked[0]); !slices.Equal(got, []string{"lamp_set"}) || len(log.all()) != 0 {
		t.Errorf("offered %q, did %q", got, log.all())
	}
}

func TestLabOffOnlyTalks(t *testing.T) {
	_, p, _ := setup(t, &fakeRobot{}, `{"role":"assistant","content":"Hi."}`)
	lab.SetCurrent(nil)
	if _, err := AskAgent(context.Background(), esn, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if len(toolsOf(p.asked[0])) != 0 || strings.Contains(p.asked[0]["messages"].([]any)[0].(map[string]any)["content"].(string), "put him to sleep") {
		t.Errorf("%v", p.asked[0])
	}
}

func TestSleepIsNotSpokenAwake(t *testing.T) {
	log, _, req := setup(t, &fakeRobot{}, call("a", "robot_sleep", "{}"), `{"role":"assistant","content":"Good night!"}`)
	AnswerWithAgent(req, esn, "have a rest for a while")
	if got := log.all(); !slices.Equal(got, []string{"intent intent_greeting_hello", "do sleep {}"}) {
		t.Errorf("%q", got)
	}
}

func TestNewRequestStopsTheOneBefore(t *testing.T) {
	log, _, req := setup(t, &fakeRobot{}, call("a", "robot_go_to", `{"target":"cube"}`))
	_, body := newLab(t, log, lab.Settings{Mode: lab.ModeReal, Robot: esn})
	body.arrive = make(chan struct{})
	over := make(chan struct{})
	go func() { AnswerWithAgent(req, esn, "visit your cube"); close(over) }()
	eventually(t, "him to leave", func() bool { return slices.Contains(log.all(), `do go_to {"target":"cube"}`) })
	// one that the agent has nothing to do with
	if !ProcessTextAll(req, "go to sleep", intents(t), true) {
		t.Error("the built-in command wasn't matched")
	}
	<-over
	got := log.all()
	if !slices.Contains(got, "stop") || !slices.Contains(got, "intent intent_system_sleep") || len(got) != 4 {
		t.Errorf("he should stop and say nothing more: %q", got)
	}
}

// simulator starts the simulator's side with these answers from the provider.
func simulator(t *testing.T, answers ...string) (*journal, *provider, *lab.Lab, *labBody) {
	t.Helper()
	log, p, _ := setup(t, &fakeRobot{}, answers...)
	l, body := newLab(t, log, lab.Settings{Mode: lab.ModeSimulator})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	AnswerSimulator(ctx, l)
	return log, p, l, body
}

func hear(l *lab.Lab, text string) { l.Events.Publish("heard", "test", map[string]any{"text": text}) }

func idle() bool {
	turnsMu.Lock()
	defer turnsMu.Unlock()
	return len(turns) == 0
}

func TestSimulatorDoesWhatItHears(t *testing.T) {
	log, _, l, _ := simulator(t, call("a", "robot_go_to", `{"target":"cube"}`), `{"role":"assistant","content":"{{playAnimation||happy}} Here it is. My cube!"}`)
	hear(l, "Vector, where is your cube")
	want := []string{`do go_to {"target":"cube"}`, `do say {"text":"Here it is. My cube!"}`}
	eventually(t, "the answer", func() bool { return len(log.all()) == 2 && idle() })
	if got := log.all(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestSimulatorNewSentenceWins(t *testing.T) {
	log, _, l, body := simulator(t, call("a", "robot_go_to", `{"target":"cube"}`), `{"role":"assistant","content":"Stopped."}`)
	body.arrive = make(chan struct{})
	hear(l, "go to your cube")
	eventually(t, "him to leave", func() bool { return len(log.all()) == 1 })
	hear(l, "stop")
	eventually(t, "the answer", func() bool { return len(log.all()) == 3 && idle() })
	want := []string{`do go_to {"target":"cube"}`, "stop", `do say {"text":"Stopped."}`}
	if got := log.all(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestSimulatorErrorIsSaid(t *testing.T) {
	log, _, l, _ := simulator(t)
	hear(l, "hello")
	eventually(t, "the answer", func() bool { return len(log.all()) == 1 && idle() })
	if !strings.Contains(log.all()[0], "Something went wrong") {
		t.Errorf("%q", log.all())
	}
	events := l.Events.Recent()
	if !slices.ContainsFunc(events, func(e lab.Event) bool {
		reason, _ := e.Data["error"].(string)
		return e.Name == "agent.failed" && strings.Contains(reason, "out of order")
	}) {
		t.Errorf("the lab page doesn't get the reason: %+v", events)
	}
}

// Groq answers like this when the model writes a call that it can't read.
const badCall = `!400 {"error":{"message":"Tool call validation failed","type":"invalid_request_error","code":"tool_use_failed","failed_generation":"x"}}`

func TestBadToolCallsAreTriedAgain(t *testing.T) {
	_, p, _ := setup(t, &fakeRobot{}, badCall, badCall, `{"role":"assistant","content":"Hi."}`, badCall, badCall, badCall)
	if reply, err := AskAgent(context.Background(), esn, "hello", nil); err != nil || reply.Text != "Hi." {
		t.Error(reply.Text, err)
	}
	if _, err := AskAgent(context.Background(), esn, "hello", nil); err == nil || len(p.asked) != 6 {
		t.Errorf("%d requests, %v", len(p.asked), err)
	}
}

func TestSorrySaysWhatHelps(t *testing.T) {
	for answer, want := range map[string]string{
		`!401 {"error":{"message":"Invalid API Key","code":"invalid_api_key"}}`: "didn't accept the key",
		`!404 {"error":{"message":"no such model","code":"model_not_found"}}`:   "doesn't know that model",
		`!404 <html>`: "doesn't know that model",
		`!429 {"error":{"message":"slow down","code":"rate_limit_exceeded"}}`: "Try again a bit later",
		badCall: "Something went wrong",
	} {
		_, _, _ = setup(t, &fakeRobot{}, answer, answer, answer)
		_, err := AskAgent(context.Background(), esn, "hello", nil)
		if err == nil || !strings.Contains(sorry(err), want) {
			t.Errorf("%s: %v", answer, err)
		}
	}
}

func TestSimulatorIsNotOfferedAnimations(t *testing.T) {
	_, p, _, _ := simulator(t, `{"role":"assistant","content":"Hi."}`, `{"role":"assistant","content":"Hi."}`)
	vars.UpdateConfig(func(c *vars.APIConfig) { c.Knowledge.CommandsEnable = true })
	for i, who := range []string{simulatedESN, esn} {
		if _, err := AskAgent(context.Background(), who, "hello", nil); err != nil {
			t.Fatal(err)
		}
		system := p.asked[i]["messages"].([]any)[0].(map[string]any)["content"].(string)
		if strings.Contains(system, "playAnimation") != (who == esn) {
			t.Errorf("%s: %s", who, system)
		}
	}
}

func TestSimulatorLeavesItsRulesAlone(t *testing.T) {
	log, p, l, _ := simulator(t, `{"role":"assistant","content":"Hi."}`)
	for _, rule := range []lab.Rule{
		{Name: "good night", Enabled: true, On: "heard", Match: map[string]any{"text": "good night"}, Do: []lab.Step{{Action: "robot_sleep"}}},
		{Name: "any words", Enabled: true, On: "heard", Do: []lab.Step{{Action: "robot_drive", Args: json.RawMessage(`{"mm":5}`)}}},
	} {
		if _, err := l.Rules.Put(rule); err != nil {
			t.Fatal(err)
		}
	}
	hear(l, "good night")
	hear(l, "hello")
	eventually(t, "the answer", func() bool { return slices.Contains(log.all(), `do say {"text":"Hi."}`) && idle() })
	if !slices.Contains(log.all(), "do sleep {}") || len(p.asked) != 1 || lastMessage(p.asked[0]) != "hello" {
		t.Errorf("%d requests, %q", len(p.asked), log.all())
	}
}

func TestSimulatorAgentOff(t *testing.T) {
	log, p, l, _ := simulator(t, `{"role":"assistant","content":"Hi."}`)
	vars.UpdateConfig(func(c *vars.APIConfig) { c.Voice.AgentEnable = false })
	hear(l, "hello")
	time.Sleep(100 * time.Millisecond)
	if len(p.asked) != 0 || len(log.all()) != 0 {
		t.Errorf("%d requests, %q", len(p.asked), log.all())
	}
}

func TestSpeakable(t *testing.T) {
	long := strings.Repeat("é", 1300)
	for text, want := range map[string][]int{
		"One. Two! {{playAnimation||sad}}": {9},
		long:                               {600, 600, 100},
		strings.Repeat("a", 400) + ". " + strings.Repeat("b", 400) + ".": {401, 401},
		"{{playAnimation||sad}}": nil,
	} {
		var got []int
		for _, part := range speakable(text) {
			got = append(got, len([]rune(part)))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%.40s: %v, want %v", text, got, want)
		}
	}
}
