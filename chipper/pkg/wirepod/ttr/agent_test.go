package wirepod_ttr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/digital-dream-labs/api/go/chipperpb"
	"github.com/fforchino/vector-go-sdk/pkg/vector"
	"github.com/fforchino/vector-go-sdk/pkg/vectorpb"
	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/agent"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/speech"
	"github.com/kercre123/wire-pod/chipper/pkg/vtt"
	"google.golang.org/grpc"
)

// journal records what happened, in order, across all the fakes.
type journal struct {
	mu    sync.Mutex
	lines []string
}

func (j *journal) add(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, line)
}

func (j *journal) all() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.lines)
}

type fakeStream struct {
	pb.ChipperGrpc_StreamingIntentGraphServer
	log *journal
}

func (f fakeStream) Send(r *pb.IntentGraphResponse) error {
	f.log.add("intent " + r.IntentResult.Action)
	return nil
}

type fakeRobot struct {
	vectorpb.ExternalInterfaceClient
	log     *journal
	offline bool
}

func (f *fakeRobot) BatteryState(context.Context, *vectorpb.BatteryStateRequest, ...grpc.CallOption) (*vectorpb.BatteryStateResponse, error) {
	if f.offline {
		return nil, errors.New("robot is offline")
	}
	return &vectorpb.BatteryStateResponse{}, nil
}

func (f *fakeRobot) SayText(_ context.Context, r *vectorpb.SayTextRequest, _ ...grpc.CallOption) (*vectorpb.SayTextResponse, error) {
	f.log.add("say " + r.Text)
	return &vectorpb.SayTextResponse{}, nil
}

func (f *fakeRobot) PlayAnimation(context.Context, *vectorpb.PlayAnimationRequest, ...grpc.CallOption) (*vectorpb.PlayAnimationResponse, error) {
	return &vectorpb.PlayAnimationResponse{}, nil
}

func (f *fakeRobot) EventStream(context.Context, *vectorpb.EventRequest, ...grpc.CallOption) (vectorpb.ExternalInterface_EventStreamClient, error) {
	return nil, errors.New("no events")
}

type fakeControl struct {
	vectorpb.ExternalInterface_BehaviorControlClient
	log *journal
}

func (f fakeControl) Send(r *vectorpb.BehaviorControlRequest) error {
	if r.GetControlRelease() != nil {
		f.log.add("release control")
	}
	return nil
}

func (f fakeControl) Recv() (*vectorpb.BehaviorControlResponse, error) {
	f.log.add("got control")
	return &vectorpb.BehaviorControlResponse{ResponseType: &vectorpb.BehaviorControlResponse_ControlGrantedResponse{
		ControlGrantedResponse: &vectorpb.ControlGrantedResponse{},
	}}, nil
}

func (f *fakeRobot) BehaviorControl(context.Context, ...grpc.CallOption) (vectorpb.ExternalInterface_BehaviorControlClient, error) {
	return fakeControl{log: f.log}, nil
}

type fakeAudio struct {
	vectorpb.ExternalInterface_ExternalAudioStreamPlaybackClient
	log *journal
}

func (f fakeAudio) Send(r *vectorpb.ExternalAudioStreamRequest) error {
	if p := r.GetAudioStreamPrepare(); p != nil {
		f.log.add("play sound")
	}
	return nil
}

func (f *fakeRobot) ExternalAudioStreamPlayback(context.Context, ...grpc.CallOption) (vectorpb.ExternalInterface_ExternalAudioStreamPlaybackClient, error) {
	return fakeAudio{log: f.log}, nil
}

// labBody is a robot for the lab. It drives until it gets there or is stopped.
type labBody struct {
	log      *journal
	arrive   chan struct{}
	commands []string
}

func (b *labBody) Kind() string { return "test" }

func (b *labBody) Run(ctx context.Context, host lab.Host) {
	host.Connection(true, "test body")
	host.State(map[string]any{"docked": true})
	<-ctx.Done()
}

func (b *labBody) Capabilities() []lab.Capability {
	var out []lab.Capability
	for _, c := range b.commands {
		out = append(out, lab.Capability{Command: c})
	}
	return out
}

func (b *labBody) Do(ctx context.Context, command string, args json.RawMessage) error {
	b.log.add("do " + command + " " + string(args))
	if command == "go_to" && b.arrive != nil {
		select {
		case <-b.arrive:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (b *labBody) Stop(context.Context) error {
	b.log.add("stop")
	return nil
}

func newLab(t *testing.T, log *journal, s lab.Settings) (*lab.Lab, *labBody) {
	t.Helper()
	body := &labBody{log: log, commands: []string{"go_to", "say", "sleep", "drive"}}
	l, err := lab.New(s, body, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go l.Run(ctx)
	eventually(t, "the body", func() bool { return len(l.Robot().State) > 0 })
	lab.SetCurrent(l)
	t.Cleanup(func() { cancel(); lab.SetCurrent(nil) })
	return l, body
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("waited too long for " + what)
}

func call(id, name, args string) string {
	data, _ := json.Marshal(args)
	return `{"role":"assistant","tool_calls":[{"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + string(data) + `}}]}`
}

// provider is an OpenAI-compatible server that plays back answers.
type provider struct {
	mu      sync.Mutex
	answers []string
	asked   []map[string]any
	paths   []string
}

func (p *provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var body map[string]any
	data, _ := io.ReadAll(r.Body)
	json.Unmarshal(data, &body)
	p.asked, p.paths = append(p.asked, body), append(p.paths, r.URL.Path)
	if len(p.answers) == 0 {
		http.Error(w, `{"error":{"message":"out of order"}}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// "!400 {...}" is an error with that status
	if status, body, bad := strings.Cut(strings.TrimPrefix(p.answers[0], "!"), " "); bad && p.answers[0][0] == '!' {
		code, _ := strconv.Atoi(status)
		w.WriteHeader(code)
		io.WriteString(w, body)
		p.answers = p.answers[1:]
		return
	}
	io.WriteString(w, `{"choices":[{"message":`+p.answers[0]+`}]}`)
	p.answers = p.answers[1:]
}

const esn = "00000000"

func setup(t *testing.T, robot *fakeRobot, answers ...string) (*journal, *provider, *vtt.IntentGraphRequest) {
	t.Helper()
	log := &journal{}
	robot.log = log
	p := &provider{answers: answers}
	server := httptest.NewServer(p)
	old := vars.Config()
	vars.UpdateConfig(func(c *vars.APIConfig) {
		*c = vars.APIConfig{}
		c.STT.Language = "en-US"
		c.Knowledge.Enable = true
		c.Knowledge.Provider = "custom"
		c.Knowledge.Endpoint = server.URL + "/v1/"
		c.Knowledge.Model = "test-model"
		c.Voice.MatchThreshold = 0.7
		c.Voice.AgentEnable = true
	})
	newLab(t, log, lab.Settings{Mode: lab.ModeReal, Robot: esn})
	robotFor = func(string) (*vector.Vector, error) { return &vector.Vector{Conn: robot}, nil }
	t.Cleanup(func() {
		server.Close()
		vars.ClearRememberedChats()
		vars.UpdateConfig(func(c *vars.APIConfig) { *c = old })
	})
	return log, p, &vtt.IntentGraphRequest{Device: esn, Stream: fakeStream{log: log}}
}

func intents(t *testing.T) []vars.JsonIntent {
	t.Helper()
	data, err := os.ReadFile("../../../intent-data/en-US.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []vars.JsonIntent
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func TestRequestGoesToTheAgentAndIsDoneInSteps(t *testing.T) {
	log, p, req := setup(t, &fakeRobot{},
		call("a", "robot_go_to", `{"target":"dock"}`),
		call("b", "robot_drive", `{"mm":-50}`),
		`{"role":"assistant","content":"I am home. Good night!"}`,
	)
	text := "Go home and then back up a little bit for me"
	if ProcessTextAll(req, text, intents(t), true) {
		t.Fatal("a built-in command took it", log.all())
	}
	if !AgentEnabled() {
		t.Fatal("the agent is off")
	}
	AnswerWithAgent(req, esn, text)

	want := []string{
		"intent intent_greeting_hello",
		`do go_to {"target":"dock"}`,
		`do drive {"mm":-50}`,
		"got control",
		"say I am home.",
		"say Good night!",
		"release control",
	}
	if got := log.all(); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	first, last := p.asked[0], p.asked[2]
	if p.paths[0] != "/v1/chat/completions" || first["model"] != "test-model" || len(first["tools"].([]any)) != 5 {
		t.Errorf("first request: %s %v", p.paths[0], first)
	}
	system := first["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(system, "Never say you did something") || !strings.Contains(system, "It is now") || !strings.Contains(system, `{"docked":true}`) {
		t.Errorf("instructions: %s", system)
	}
	history := last["messages"].([]any)
	result := history[len(history)-1].(map[string]any)
	if result["role"] != "tool" || result["tool_call_id"] != "b" || result["content"] != "done" {
		t.Errorf("last message: %v", result)
	}
}

func TestBuiltInCommandsStayBuiltIn(t *testing.T) {
	log, p, req := setup(t, &fakeRobot{})
	for text, want := range map[string]string{
		"Go to sleep":                  "intent intent_system_sleep",
		"set a timer for five minutes": "intent intent_clock_settimer_extend",
		"my name is sam":               "intent intent_names_username_extend",
	} {
		if !ProcessTextAll(req, text, intents(t), true) {
			t.Errorf("%q wasn't matched", text)
		}
		if got := log.all(); got[len(got)-1] != want {
			t.Errorf("%q: %q", text, got)
		}
	}
	if len(p.asked) != 0 {
		t.Error("asked the model")
	}
}

func TestSettingsOffIsAsBefore(t *testing.T) {
	log, _, req := setup(t, &fakeRobot{})
	vars.UpdateConfig(func(c *vars.APIConfig) { c.Voice = vars.VoiceConfig{} })
	if AgentEnabled() {
		t.Error("the agent is on")
	}
	if !ProcessTextAll(req, "turn the lights back on", intents(t), true) || log.all()[0] != "intent intent_imperative_backup" {
		t.Errorf("%q", log.all())
	}
}

func TestReplacedCommandGoesToTheAgent(t *testing.T) {
	log, _, req := setup(t, &fakeRobot{})
	vars.UpdateConfig(func(c *vars.APIConfig) {
		c.Voice.Commands = map[string]string{"intent_play_blackjack": vars.CommandAgent}
	})
	if ProcessTextAll(req, "play blackjack", intents(t), true) || len(log.all()) != 0 {
		t.Errorf("%q", log.all())
	}
}

func TestAgentErrors(t *testing.T) {
	t.Run("provider fails first", func(t *testing.T) {
		log, _, req := setup(t, &fakeRobot{})
		AnswerWithAgent(req, esn, "hello there")
		if got := log.all(); !slices.Equal(got, []string{"intent intent_system_unmatched"}) {
			t.Errorf("%q", got)
		}
	})
	t.Run("robot offline", func(t *testing.T) {
		log, p, req := setup(t, &fakeRobot{offline: true})
		AnswerWithAgent(req, esn, "hello there")
		if got := log.all(); !slices.Equal(got, []string{"intent intent_system_unmatched"}) || len(p.asked) != 0 {
			t.Errorf("%q", got)
		}
	})
	t.Run("provider fails after an action", func(t *testing.T) {
		log, _, req := setup(t, &fakeRobot{},
			call("a", "robot_sleep", "{}"))
		AnswerWithAgent(req, esn, "sleep a while")
		// the robot's request was already answered, so it must not be answered twice
		if got := log.all(); !slices.Equal(got, []string{"intent intent_greeting_hello", "do sleep {}"}) {
			t.Errorf("%q", got)
		}
	})
}

func TestAgentRemembersChatsWhenAsked(t *testing.T) {
	_, p, _ := setup(t, &fakeRobot{}, `{"role":"assistant","content":"Blue."}`, `{"role":"assistant","content":"I said blue."}`)
	vars.UpdateConfig(func(c *vars.APIConfig) { c.Knowledge.SaveChat = true })
	for _, text := range []string{"pick a color", "what did you say"} {
		if _, err := AskAgent(context.Background(), esn, text, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(p.asked[1]["messages"].([]any)); n != 4 {
		t.Errorf("%d messages, want instructions, two old ones and the request", n)
	}
}

func TestToolNamesAreAcceptedByProviders(t *testing.T) {
	names := newToolNames([]agent.Action{{Name: "tv.on"}, {Name: "tv_on"}, {Name: "tv on"}, {Name: strings.Repeat("é", 90)}})
	if len(names.action) != 4 {
		t.Errorf("names collide: %v", names.action)
	}
	for action, tool := range names.tool {
		if names.action[tool] != action || len(tool) > 64 {
			t.Errorf("%q -> %q -> %q", action, tool, names.action[tool])
		}
	}
}

type testVoice struct{ err error }

func (testVoice) Name() string { return "test" }
func (v testVoice) Synthesize(context.Context, string) (speech.Audio, error) {
	return speech.Audio{PCM: make([]byte, 4410), SampleRate: 22050}, v.err
}

func TestReplyVoice(t *testing.T) {
	// with no voice picked, the choice is the condition DoSayText always had
	for _, lang := range []string{"en-US", "de-DE", ""} {
		for _, prov := range []string{"openai", "custom", "together", ""} {
			for _, english := range []bool{true, false} {
				var cfg vars.APIConfig
				cfg.STT.Language, cfg.Knowledge.Provider, cfg.Knowledge.OpenAIVoiceWithEnglish = lang, prov, english
				want := speech.Vector
				if (lang != "en-US" && prov == "openai") || english {
					want = "openai"
				}
				if got, chosen := replyVoice(cfg); got != want || chosen {
					t.Errorf("%q %q %v: %s", lang, prov, english, got)
				}
				cfg.Voice.Speaker = speech.Vector
				if got, _ := replyVoice(cfg); got != speech.Vector {
					t.Errorf("picked Vector's own voice, got %s", got)
				}
			}
		}
	}
	if !slices.Contains(speech.Names(), "openai") {
		t.Error("the OpenAI voice is gone")
	}
}

func TestSpeakingWithAnotherVoice(t *testing.T) {
	for name, c := range map[string]struct {
		speaker string
		err     error
		want    string
	}{
		"own voice":                {"vector", nil, "say hi"},
		"another voice":            {"test", nil, "play sound"},
		"falls back when it fails": {"test", errors.New("no network"), "say hi"},
		"falls back when unknown":  {"nobody", nil, "say hi"},
		"key stays with its owner": {"openai", nil, "say hi"},
	} {
		t.Run(name, func(t *testing.T) {
			robot := &fakeRobot{}
			log, _, _ := setup(t, robot)
			speech.Register(testVoice{c.err})
			vars.UpdateConfig(func(cfg *vars.APIConfig) { cfg.Voice.Speaker = c.speaker })
			if err := DoSayText("hi", &vector.Vector{Conn: robot}); err != nil {
				t.Fatal(err)
			}
			if got := log.all(); !slices.Equal(got, []string{c.want}) {
				t.Errorf("%q", got)
			}
		})
	}
}

func TestRobotChunks(t *testing.T) {
	for _, rate := range []int{16000, 22050, 24000} {
		chunks, err := robotChunks(speech.Audio{PCM: make([]byte, rate*2), SampleRate: rate})
		if err != nil {
			t.Fatal(err)
		}
		size := 0
		for _, c := range chunks {
			if len(c) != 1024 {
				t.Errorf("%d: a chunk has %d bytes", rate, len(c))
			}
			size += len(c)
		}
		if length := pcmLength(make([]byte, size)); length < time.Second || length > 1050*time.Millisecond {
			t.Errorf("one second at %d Hz became %v", rate, length)
		}
	}
	if _, err := robotChunks(speech.Audio{SampleRate: 24000}); err == nil {
		t.Error("no sound isn't an error")
	}
}
