// Package agent answers requests that no built-in command covers. It lets a language model
// call named actions, as many as the request needs, and then say one reply.
//
// It knows nothing about robots, speech or providers: Actions is where abilities plug in,
// and Model is where a provider plugs in.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Action is something the agent can do.
type Action struct {
	Name        string
	Description string
	// JSON schema of the arguments, an object. Empty means the action takes none.
	Parameters json.RawMessage
}

// Actions is a set of abilities.
type Actions interface {
	List(ctx context.Context) []Action
	// Run does one action. The returned text goes back to the model, so it should say
	// what happened. args is always a JSON object.
	Run(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// Call is the model asking for one action.
type Call struct {
	ID   string
	Name string
	Args string
}

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

type Message struct {
	Role string
	Text string
	// on assistant messages
	Calls []Call
	// on tool messages, the call this is the result of
	CallID string
}

// Model produces the next assistant message. If mustAnswer is true it has to reply in
// words and may not ask for more actions.
type Model interface {
	Next(ctx context.Context, messages []Message, actions []Action, mustAnswer bool) (Message, error)
}

// Step is one action that was tried.
type Step struct {
	Action string
	Args   string
	Result string
	Err    error
}

type Reply struct {
	Text  string
	Steps []Step
}

const (
	DefaultMaxSteps      = 6
	defaultActionTimeout = 20 * time.Second
	maxCallsPerStep      = 8
	maxResultLength      = 4000
)

var ErrNoReply = errors.New("the model returned neither words nor an action")

type Agent struct {
	Model Model
	// may be nil, then the agent can only talk
	Actions Actions
	// how many times the model may be asked for one request, 0 = DefaultMaxSteps
	MaxSteps int
	// limit for one action, 0 = 20 seconds
	ActionTimeout time.Duration
	// called once, when the model has first answered and before any action runs
	OnStart func()
}

// Do handles one request. messages holds the instructions, any earlier chat and the
// request. When an error is returned, Reply.Steps still says what was already done.
func (a *Agent) Do(ctx context.Context, messages []Message) (Reply, error) {
	var reply Reply
	var actions []Action
	if a.Actions != nil {
		actions = a.Actions.List(ctx)
	}
	maxSteps := a.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxSteps
	}
	messages = append([]Message(nil), messages...)

	for step := 1; step <= maxSteps; step++ {
		mustAnswer := len(actions) == 0 || step == maxSteps
		msg, err := a.Model.Next(ctx, messages, actions, mustAnswer)
		if err != nil {
			return reply, err
		}
		if mustAnswer {
			msg.Calls = nil
		}
		msg.Text = strings.TrimSpace(msg.Text)
		if msg.Text == "" && len(msg.Calls) == 0 {
			if len(reply.Steps) > 0 {
				// it did what was asked and has nothing to add
				return reply, nil
			}
			return reply, ErrNoReply
		}
		if step == 1 && a.OnStart != nil {
			a.OnStart()
		}
		if len(msg.Calls) == 0 {
			reply.Text = msg.Text
			return reply, nil
		}
		msg.Role = RoleAssistant
		messages = append(messages, msg)
		// in order and one at a time: "go home and then sleep" must not overlap
		for i, call := range msg.Calls {
			var done Step
			if i < maxCallsPerStep {
				done = a.run(ctx, actions, call)
			} else {
				done = Step{Action: call.Name, Args: call.Args, Err: errors.New("not run: too many actions at once")}
			}
			reply.Steps = append(reply.Steps, done)
			if ctx.Err() != nil {
				return reply, ctx.Err()
			}
			messages = append(messages, Message{Role: RoleTool, CallID: call.ID, Text: done.forModel()})
		}
	}
	return reply, ErrNoReply
}

func (a *Agent) run(ctx context.Context, actions []Action, call Call) (step Step) {
	step = Step{Action: call.Name, Args: call.Args}
	known := false
	for _, action := range actions {
		known = known || action.Name == call.Name
	}
	if !known {
		step.Err = fmt.Errorf("there is no action called %q", call.Name)
		return step
	}
	args := strings.TrimSpace(call.Args)
	if args == "" || args == "null" {
		args = "{}"
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &object); err != nil {
		step.Err = errors.New("the arguments were not a JSON object")
		return step
	}
	timeout := a.ActionTimeout
	if timeout <= 0 {
		timeout = defaultActionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
		// an add-on must not be able to take the whole server down
		if r := recover(); r != nil {
			step.Err = fmt.Errorf("the action crashed: %v", r)
		}
	}()
	step.Result, step.Err = a.Actions.Run(ctx, call.Name, json.RawMessage(args))
	return step
}

func (s Step) forModel() string {
	text := s.Result
	if s.Err != nil {
		text = "FAILED: " + s.Err.Error()
	} else if strings.TrimSpace(text) == "" {
		text = "done"
	}
	if runes := []rune(text); len(runes) > maxResultLength {
		text = string(runes[:maxResultLength]) + " (cut short)"
	}
	return text
}
