package wirepod_ttr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fforchino/vector-go-sdk/pkg/vector"
	"github.com/fforchino/vector-go-sdk/pkg/vectorpb"
	"github.com/kercre123/wire-pod/chipper/pkg/botconn"
	"github.com/kercre123/wire-pod/chipper/pkg/logger"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/agent"
	"github.com/sashabaranov/go-openai"
)

const (
	// long enough for a few trips across the desk: every action has a limit of its own
	agentTimeout      = 5 * time.Minute
	agentModelTimeout = 45 * time.Second
	controlTimeout    = 10 * time.Second
)

const agentRules = `You can act by calling functions. The user's words did not match one of your built-in commands, so work out what they want.
- If functions can do it, call them. When the request has several parts, do them all, in the order the user would expect.
- Speech-to-text makes mistakes. Read the words as the most likely real request.
- If a function fails, try another way if there is one, otherwise say what went wrong.
- If no function can do it, say so in one short sentence. Never say you did something unless a function confirmed it.
- When you are done, answer in one or two short spoken sentences.`

// AgentEnabled reports whether unmatched requests go to the agent.
func AgentEnabled() bool {
	cfg := vars.Config()
	return cfg.Voice.AgentEnable && cfg.Knowledge.Enable && agentProvider(cfg.Knowledge.Provider)
}

func agentProvider(name string) bool {
	return name == "openai" || name == "together" || name == "custom"
}

// AskAgent runs one request and returns what to say. It doesn't touch the robot itself,
// so anything that has text can use it. started may be nil. It is called once, when the
// model has answered and before any action runs.
func AskAgent(ctx context.Context, esn, text string, started func()) (agent.Reply, error) {
	cfg := vars.Config()
	model, err := newAgentModel(cfg)
	if err != nil {
		return agent.Reply{}, err
	}
	a := agent.Agent{Model: model, MaxSteps: cfg.Voice.AgentMaxSteps, OnStart: started}
	l := labFor(esn)
	prompt := agentPrompt(cfg, model.name, time.Now(), l.simulated())
	if l != nil {
		// the lab knows how long each of its actions may take
		a.Actions, a.ActionTimeout = l, agentTimeout
		prompt += "\n\n" + l.prompt()
	}
	messages := []agent.Message{{Role: agent.RoleSystem, Text: prompt}}
	if cfg.Knowledge.SaveChat {
		for _, old := range vars.GetRememberedChat(esn).Chats {
			// pictures are kept as chats without text
			if old.Content != "" && (old.Role == agent.RoleUser || old.Role == agent.RoleAssistant) {
				messages = append(messages, agent.Message{Role: old.Role, Text: old.Content})
			}
		}
	}
	messages = append(messages, agent.Message{Role: agent.RoleUser, Text: text})

	reply, err := a.Do(ctx, messages)
	for _, step := range reply.Steps {
		outcome := "ok"
		if step.Err != nil {
			outcome = step.Err.Error()
		}
		logger.LogUI("Agent action for " + esn + ": " + step.Action + " " + step.Args + " -> " + outcome)
	}
	if err != nil {
		return reply, err
	}
	reply.Text = strings.TrimSpace(removeSpecialCharacters(reply.Text))
	logger.LogUI("Agent reply for " + esn + ": " + reply.Text)
	if cfg.Knowledge.SaveChat && reply.Text != "" {
		Remember(
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: text},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: reply.Text},
			esn)
	}
	return reply, nil
}

func agentPrompt(cfg vars.APIConfig, model string, now time.Time, simulated bool) string {
	prompt := strings.TrimSpace(cfg.Knowledge.OpenAIPrompt)
	if prompt == "" {
		prompt = "You are a helpful, animated robot called Vector. Keep the response concise yet informative."
	}
	if simulated {
		// he has no animations to offer
		prompt += "\n\nEverything you say is spoken, so use no lists, emoji or formatting."
	} else {
		// the same speech and animation rules as other AI replies, so he keeps his character
		prompt = CreatePrompt(prompt, model, false)
	}
	return prompt + "\n\n" + agentRules + "\n\nIt is now " + now.Format("Monday, January 2 2006, 3:04 PM MST (2006-01-02T15:04:05Z07:00)") + "."
}

// replaced in tests
var robotFor = botconn.Get

// AnswerWithAgent serves an unmatched voice request from the robot, start to finish.
func AnswerWithAgent(req interface{}, esn, text string) {
	logger.Println("Asking the agent for device " + esn + "...")
	var robot *vector.Vector
	var reply agent.Reply
	started := false
	turn := newTurn(context.Background(), esn)
	err := func() (err error) {
		defer turn.end()
		turn.wait()
		if robot, err = robotFor(esn); err != nil {
			return err
		}
		if _, err = robot.Conn.BatteryState(turn.ctx, &vectorpb.BatteryStateRequest{}); err != nil {
			return err
		}
		reply, err = AskAgent(turn.ctx, esn, text, func() {
			started = true
			// the robot waits for an answer to its request, and actions can take a while
			IntentPass(req, "intent_greeting_hello", text, map[string]string{}, false)
		})
		return err
	}()
	if turn.replaced() {
		// he was asked for something else meanwhile, so nothing more is said about this
		if !started {
			IntentPass(req, "intent_system_unmatched", text, map[string]string{"": ""}, false)
		}
		return
	}
	if err == nil {
		if reply.Text == "" || leftAsleep(reply.Steps) {
			return
		}
		if err = sayReply(robot, text, reply.Text); err == nil {
			return
		}
	}
	logger.Println("Agent error: " + err.Error())
	logger.LogUI("Agent error: " + err.Error())
	if started {
		KGSim(esn, "Something went wrong before I could finish. Check the logs in the web interface.")
		return
	}
	IntentPass(req, "intent_system_unmatched", text, map[string]string{"": ""}, false)
	KGSim(esn, "There was an error getting a response from the L L M. Check the logs in the web interface.")
}

// sayReply takes control of the robot, speaks the reply with its animations and lets go.
// Like other AI replies, it stops when he is touched or hears his wake word.
func sayReply(robot *vector.Vector, request, text string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// buffered, so nothing here can hang if the other side has already gone
	start, stop, stopWatching := make(chan bool, 1), make(chan bool, 2), make(chan bool, 1)
	time.Sleep(time.Millisecond * 200)
	BControl(robot, ctx, start, stop)
	select {
	case <-start:
	case <-time.After(controlTimeout):
		stop <- true
		return errors.New("the robot didn't give control in time")
	}

	var interrupted atomic.Bool
	go func() {
		if InterruptKGSimWhenTouchedOrWaked(robot, stop, stopWatching) {
			interrupted.Store(true)
		}
	}()

	play := func(name string) {
		robot.Conn.PlayAnimation(ctx, &vectorpb.PlayAnimationRequest{Animation: &vectorpb.Animation{Name: name}, Loops: 1})
	}
	time.Sleep(time.Millisecond * 300)
	play("anim_getin_tts_01")
	var talking atomic.Bool
	loopDone := make(chan struct{})
	// with commands on, the reply brings its own animations
	if talking.Store(!vars.Config().Knowledge.CommandsEnable); talking.Load() {
		go func() {
			defer close(loopDone)
			for talking.Load() {
				play("anim_tts_loop_02")
				time.Sleep(time.Millisecond * 10)
			}
		}()
	} else {
		close(loopDone)
	}

	chat := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: request},
		{Role: openai.ChatMessageRoleAssistant, Content: text},
	}
	for _, sentence := range splitSentences(text) {
		if interrupted.Load() {
			break
		}
		stopActions := make(chan bool)
		leaving := PerformActions(chat, GetActionsFromString(sentence), robot, stopActions)
		close(stopActions)
		if leaving {
			break
		}
	}
	talking.Store(false)
	<-loopDone
	if !interrupted.Load() {
		stopWatching <- true
		stop <- true
		// let the release go out before the connection's context ends
		time.Sleep(time.Millisecond * 100)
	}
	return nil
}

func splitSentences(text string) []string {
	var out []string
	for {
		idx, sep := findSentenceEnd(text)
		if idx == -1 {
			break
		}
		if s := strings.TrimSpace(text[:idx+len(sep)]); s != "" {
			out = append(out, s)
		}
		text = text[idx+len(sep):]
	}
	if s := strings.TrimSpace(text); s != "" {
		out = append(out, s)
	}
	return out
}

// agentModel talks to the provider from the Knowledge settings.
type agentModel struct {
	client *openai.Client
	name   string
}

func newAgentModel(cfg vars.APIConfig) (agentModel, error) {
	conf := openai.DefaultConfig(strings.TrimSpace(cfg.Knowledge.Key))
	model := strings.TrimSpace(cfg.Knowledge.Model)
	switch cfg.Knowledge.Provider {
	case "openai":
		if model == "" {
			model = openai.GPT4oMini
		}
	case "together":
		conf.BaseURL = "https://api.together.xyz/v1"
		if model == "" {
			model = "meta-llama/Llama-3-70b-chat-hf"
		}
	case "custom":
		conf.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.Knowledge.Endpoint), "/")
		if conf.BaseURL == "" {
			return agentModel{}, errors.New("the custom AI provider has no address")
		}
	default:
		return agentModel{}, fmt.Errorf("the AI provider %q can't run the agent", cfg.Knowledge.Provider)
	}
	conf.HTTPClient = &http.Client{Timeout: agentModelTimeout}
	return agentModel{client: openai.NewClientWithConfig(conf), name: model}, nil
}

func (m agentModel) Next(ctx context.Context, messages []agent.Message, actions []agent.Action, mustAnswer bool) (agent.Message, error) {
	names := newToolNames(actions)
	req := openai.ChatCompletionRequest{Model: m.name, MaxCompletionTokens: 2048}
	for _, action := range actions {
		schema := action.Parameters
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		req.Tools = append(req.Tools, openai.Tool{
			Type:     openai.ToolTypeFunction,
			Function: &openai.FunctionDefinition{Name: names.tool[action.Name], Description: action.Description, Parameters: schema},
		})
	}
	if mustAnswer && len(req.Tools) > 0 {
		req.ToolChoice = "none"
	}
	for _, msg := range messages {
		out := openai.ChatCompletionMessage{Role: msg.Role, Content: msg.Text, ToolCallID: msg.CallID}
		for _, call := range msg.Calls {
			name := names.tool[call.Name]
			if name == "" {
				name = call.Name
			}
			args := call.Args
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, openai.ToolCall{
				ID: call.ID, Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: name, Arguments: args},
			})
		}
		req.Messages = append(req.Messages, out)
	}
	resp, err := m.client.CreateChatCompletion(ctx, req)
	for try := 1; try < 3 && badToolCall(err); try++ {
		resp, err = m.client.CreateChatCompletion(ctx, req)
	}
	if err != nil {
		return agent.Message{}, err
	}
	if len(resp.Choices) == 0 {
		return agent.Message{}, agent.ErrNoReply
	}
	got := resp.Choices[0].Message
	msg := agent.Message{Role: agent.RoleAssistant, Text: got.Content}
	for _, call := range got.ToolCalls {
		name := names.action[call.Function.Name]
		if name == "" {
			name = call.Function.Name
		}
		msg.Calls = append(msg.Calls, agent.Call{ID: call.ID, Name: name, Args: call.Function.Arguments})
	}
	return msg, nil
}

// badToolCall reports that the model wrote a call the provider couldn't read. Some
// providers, like Groq, answer that with an error. Asking again can help.
func badToolCall(err error) bool {
	var api *openai.APIError
	return errors.As(err, &api) && api.HTTPStatusCode == http.StatusBadRequest &&
		(api.Code == "tool_use_failed" || strings.Contains(api.Message, "tool call validation failed"))
}

// sorry is what he says when a request failed, with the reason if it is one that the
// person talking to him can do something about.
func sorry(err error) string {
	status := 0
	var api *openai.APIError
	var other *openai.RequestError
	if errors.As(err, &api) {
		status = api.HTTPStatusCode
	} else if errors.As(err, &other) {
		status = other.HTTPStatusCode
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "My AI provider didn't accept the key."
	case http.StatusNotFound:
		return "My AI provider doesn't know that model or address."
	case http.StatusTooManyRequests:
		return "I've asked my AI provider too much for now. Try again a bit later."
	}
	return "Something went wrong before I could finish. Wire-pod's page says what."
}

// toolNames maps action names to the letters, digits, _ and - that providers accept.
type toolNames struct {
	tool, action map[string]string
}

func newToolNames(actions []agent.Action) toolNames {
	names := toolNames{tool: map[string]string{}, action: map[string]string{}}
	for _, a := range actions {
		clean := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				return r
			}
			return '_'
		}, a.Name)
		clean = clean[:min(len(clean), 60)]
		name := clean
		for i := 2; names.action[name] != ""; i++ {
			name = fmt.Sprintf("%s_%d", clean, i)
		}
		names.tool[a.Name], names.action[name] = name, a.Name
	}
	return names
}
