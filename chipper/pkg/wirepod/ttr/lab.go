package wirepod_ttr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/logger"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/agent"
)

// The agent's abilities are the lab's actions, looked up for every request, so anything
// that is registered there later works here without a change.

// simulatedESN stands in for a serial number, which the simulated robot doesn't have.
const simulatedESN = "simulator"

// the lab's name for its robot's own actions
const robotActions = "robot_"

const labRules = `Each function returns when it has finished. Your final answer is spoken out loud for you, so only use a function to speak when he should say something before the end. If you put him to sleep, do it last. He won't speak after that, so any goodbye comes before it.`

type labActions struct {
	*lab.Lab
	// false when another robot is asking: talking to one must not move the other
	ownRobot bool
}

// labFor returns nil when the lab is off, and then the agent can only talk.
func labFor(esn string) *labActions {
	l := lab.Current()
	if l == nil {
		return nil
	}
	robot := l.Settings.Robot
	if l.Settings.Mode == lab.ModeSimulator {
		robot = simulatedESN
	}
	return &labActions{Lab: l, ownRobot: strings.EqualFold(esn, robot)}
}

// simulated reports whether this is the robot without a real body. l may be nil.
func (l *labActions) simulated() bool {
	return l != nil && l.ownRobot && l.Settings.Mode == lab.ModeSimulator
}

func (l *labActions) List(context.Context) []agent.Action {
	var out []agent.Action
	for _, a := range l.Actions.List() {
		if l.ownRobot || !strings.HasPrefix(a.Name, robotActions) {
			out = append(out, agent.Action{Name: a.Name, Description: a.Description, Parameters: a.Parameters})
		}
	}
	return out
}

func (l *labActions) Run(ctx context.Context, name string, args json.RawMessage) (string, error) {
	return l.Actions.Run(ctx, name, args)
}

func (l *labActions) prompt() string {
	if !l.ownRobot {
		return labRules
	}
	robot := l.Robot()
	if !robot.Connected {
		return labRules + "\nVector's body isn't connected, so he can't move right now."
	}
	now := labRules
	if state, err := json.Marshal(robot.State); err == nil && len(robot.State) > 0 {
		now += "\nWhat is known about him right now: " + string(state)
	}
	if robot.Busy != "" {
		now += "\nHe is in the middle of something: " + robot.Busy + "."
	}
	return now
}

// leftAsleep reports whether the steps end with him asleep. Speaking would wake him.
func leftAsleep(steps []agent.Step) bool {
	asleep := false
	for _, s := range steps {
		if s.Err == nil && s.Action == robotActions+"sleep" {
			asleep = true
		} else if s.Err == nil && s.Action == robotActions+"wake" {
			asleep = false
		}
	}
	return asleep
}

// AnswerSimulator gives the agent what the simulated robot hears, until ctx ends. A real
// robot carries out the built-in commands himself. The simulated one has nothing that
// does, so here the agent gets every sentence that no rule is about.
func AnswerSimulator(ctx context.Context, l *lab.Lab) {
	events, unsubscribe := l.Events.Subscribe(256)
	go func() {
		defer unsubscribe()
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-events:
				text, _ := e.Data["text"].(string)
				text = strings.TrimSpace(text)
				if e.Name != "heard" || text == "" || !AgentEnabled() {
					continue
				}
				turn := newTurn(ctx, simulatedESN)
				if l.Rules.About(e) {
					turn.end()
					continue
				}
				go answerSimulated(turn, l, text)
			}
		}
	}()
}

func answerSimulated(turn *turn, l *lab.Lab, text string) {
	defer turn.end()
	turn.wait()
	reply, err := AskAgent(turn.ctx, simulatedESN, text, nil)
	if turn.replaced() {
		return
	}
	say := reply.Text
	if err != nil {
		logger.LogUI("Agent error: " + err.Error())
		// the simulator has no page for the log, so its window and the lab page say it
		fmt.Println("Agent error: " + err.Error())
		l.Events.Publish("agent.failed", "agent", map[string]any{"error": err.Error()})
		say = sorry(err)
	}
	if leftAsleep(reply.Steps) {
		return
	}
	// the time that thinking took doesn't count against speaking
	ctx, cancel := context.WithTimeout(turn.parent, agentTimeout)
	defer cancel()
	defer context.AfterFunc(turn.ctx, func() {
		if turn.replaced() {
			cancel()
		}
	})()
	for _, part := range speakable(say) {
		args, _ := json.Marshal(map[string]string{"text": part})
		if _, err := l.Actions.Run(ctx, robotActions+"say", args); err != nil {
			if !turn.replaced() {
				logger.LogUI("The simulated robot couldn't answer: " + err.Error())
			}
			return
		}
	}
}

// speakable leaves out animation commands, which only a real robot has, and keeps every
// part within what the say action takes.
func speakable(text string) []string {
	const most = 600
	var out []string
	for _, sentence := range splitSentences(text) {
		for _, a := range GetActionsFromString(sentence) {
			if a.Action != ActionSayText {
				continue
			}
			runes := []rune(a.Parameter)
			if n := len(out) - 1; n >= 0 && len([]rune(out[n]))+1+len(runes) <= most {
				out[n] += " " + a.Parameter
				continue
			}
			for ; len(runes) > most; runes = runes[most:] {
				out = append(out, string(runes[:most]))
			}
			out = append(out, string(runes))
		}
	}
	return out
}

// turn is one request to one robot's agent. A new one ends the one before, along with
// whatever he was still doing for it, so "stop" works and two never compete for him.
type turn struct {
	esn    string
	parent context.Context
	ctx    context.Context
	cancel context.CancelCauseFunc
	free   context.CancelFunc
	over   chan struct{}
	before *turn
}

var (
	turnsMu     sync.Mutex
	turns       = map[string]*turn{}
	errReplaced = errors.New("he was asked for something else")
)

func newTurn(parent context.Context, esn string) *turn {
	t := &turn{esn: esn, parent: parent, over: make(chan struct{})}
	withCause, cancel := context.WithCancelCause(parent)
	t.ctx, t.free = context.WithTimeout(withCause, agentTimeout)
	t.cancel = cancel
	turnsMu.Lock()
	t.before = turns[esn]
	turns[esn] = t
	turnsMu.Unlock()
	if t.before != nil {
		t.before.cancel(errReplaced)
	}
	return t
}

// endTurn stops what the agent is doing for this robot, if anything.
func endTurn(esn string) {
	turnsMu.Lock()
	defer turnsMu.Unlock()
	if t := turns[esn]; t != nil {
		t.cancel(errReplaced)
	}
}

// wait lets the turn before this one come to its end.
func (t *turn) wait() {
	if t.before == nil {
		return
	}
	select {
	case <-t.before.over:
	case <-t.ctx.Done():
	case <-time.After(controlTimeout):
	}
	t.before = nil
}

func (t *turn) replaced() bool { return context.Cause(t.ctx) == errReplaced }

func (t *turn) end() {
	turnsMu.Lock()
	if turns[t.esn] == t {
		delete(turns, t.esn)
	}
	turnsMu.Unlock()
	close(t.over)
	t.free()
	t.cancel(nil)
}
