package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Action is one named thing that can be done.
type Action struct {
	// Name is short, like "say". It is called by its full name, which starts
	// with the add-on's: "robot_say".
	Name string
	// Description is written for whoever picks the action: a person or a model.
	Description string
	// Parameters is a JSON schema of type "object". Empty means no arguments.
	// schema.go lists the keywords that are checked.
	Parameters json.RawMessage
	// Timeout is how long Run may take. Zero means DefaultActionTimeout.
	Timeout time.Duration
	// Run does it. args has passed Parameters. The text it returns is for
	// whoever called: "done" is fine when there is nothing to tell.
	Run func(ctx context.Context, args json.RawMessage) (string, error)
}

// Addon is anything that offers actions. Actions is asked every time, so an
// add-on may offer fewer while its device is away.
type Addon interface {
	Name() string
	Actions() []Action
}

// ActionInfo describes an action that can be called now.
type ActionInfo struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

const DefaultActionTimeout = 60 * time.Second

// ErrUnknownAction means that nothing offers that action now.
var ErrUnknownAction = errors.New("no such action right now")

var (
	addonNameRe  = regexp.MustCompile(`^[a-z][a-z0-9]{0,23}$`)
	actionNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,38}$`)
	// full names fit the 64 characters of letters, digits and underscores that
	// tool-calling APIs accept
	fullNameRe = regexp.MustCompile(`^[a-z][a-z0-9]{0,23}_[a-z][a-z0-9_]{0,38}$`)
)

var noParameters = json.RawMessage(`{"type":"object","properties":{}}`)

// Registry holds the add-ons.
type Registry struct {
	bus    *Bus
	mu     sync.RWMutex
	addons map[string]Addon
}

func NewRegistry(bus *Bus) *Registry {
	return &Registry{bus: bus, addons: map[string]Addon{}}
}

// Register adds an add-on. Its name must be free, and the actions it offers now
// must be well formed.
func (r *Registry) Register(a Addon) error {
	if !addonNameRe.MatchString(a.Name()) {
		return fmt.Errorf("add-on name %q must be lowercase letters and digits", a.Name())
	}
	for _, act := range a.Actions() {
		if err := checkAction(act); err != nil {
			return fmt.Errorf("add-on %s: %w", a.Name(), err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, taken := r.addons[a.Name()]; taken {
		return fmt.Errorf("there is already an add-on called %s", a.Name())
	}
	r.addons[a.Name()] = a
	return nil
}

func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.addons, name)
}

func checkAction(a Action) error {
	if !actionNameRe.MatchString(a.Name) {
		return fmt.Errorf("action name %q must be lowercase letters, digits and underscores", a.Name)
	}
	if a.Run == nil {
		return fmt.Errorf("action %s has nothing to run", a.Name)
	}
	if _, err := parseSchema(params(a)); err != nil {
		return fmt.Errorf("action %s: %w", a.Name, err)
	}
	return nil
}

func params(a Action) json.RawMessage {
	if len(a.Parameters) == 0 {
		return noParameters
	}
	return a.Parameters
}

func (r *Registry) all() map[string]Action {
	r.mu.RLock()
	addons := make([]Addon, 0, len(r.addons))
	for _, a := range r.addons {
		addons = append(addons, a)
	}
	r.mu.RUnlock()
	out := map[string]Action{}
	for _, addon := range addons {
		for _, act := range addon.Actions() {
			if checkAction(act) == nil {
				out[addon.Name()+"_"+act.Name] = act
			}
		}
	}
	return out
}

// List returns what can be called now, by name.
func (r *Registry) List() []ActionInfo {
	out := []ActionInfo{}
	for name, a := range r.all() {
		out = append(out, ActionInfo{Name: name, Description: a.Description, Parameters: params(a)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Check reports whether Run would accept these arguments, without running
// anything. The error is ErrUnknownAction when the action isn't there now.
func (r *Registry) Check(name string, args json.RawMessage) error {
	_, _, err := r.prepare(name, args)
	return err
}

func (r *Registry) prepare(name string, args json.RawMessage) (Action, json.RawMessage, error) {
	act, ok := r.all()[name]
	if !ok {
		return act, nil, fmt.Errorf("%s: %w", name, ErrUnknownAction)
	}
	if len(bytes.TrimSpace(args)) == 0 || string(bytes.TrimSpace(args)) == "null" {
		args = json.RawMessage("{}")
	}
	s, err := parseSchema(params(act))
	if err != nil {
		return act, nil, err
	}
	var v any
	if err := json.Unmarshal(args, &v); err != nil {
		return act, nil, fmt.Errorf("%s: the arguments aren't valid JSON", name)
	}
	if err := s.validate(v, ""); err != nil {
		return act, nil, fmt.Errorf("%s: %w", name, err)
	}
	return act, args, nil
}

// Run checks the arguments, runs the action and publishes how it went.
func (r *Registry) Run(ctx context.Context, name string, args json.RawMessage) (msg string, err error) {
	act, args, err := r.prepare(name, args)
	if err != nil {
		return "", err
	}
	timeout := act.Timeout
	if timeout <= 0 {
		timeout = DefaultActionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	defer func() {
		if p := recover(); p != nil {
			msg, err = "", fmt.Errorf("%s crashed: %v", name, p)
		}
		data := map[string]any{"action": name, "ms": time.Since(start).Milliseconds()}
		if err != nil {
			data["error"] = err.Error()
			r.bus.Publish(EventActionFailed, "lab", data)
			return
		}
		r.bus.Publish(EventActionDone, "lab", data)
	}()
	return act.Run(ctx, args)
}
