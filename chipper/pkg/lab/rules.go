package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Rule links an event to actions.
//
//	{"id":"night","name":"Two taps while the cube lies on its side: sleep",
//	 "enabled":true, "on":"cube.tapped", "match":{"count":2},
//	 "while":{"cube.up_axis":["+x","-x"]},
//	 "do":[{"action":"robot_sleep","args":{"deep":true}}]}
type Rule struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// On is the name of an event.
	On string `json:"on"`
	// Match compares fields of the event's data. A list means any of these.
	Match map[string]any `json:"match,omitempty"`
	// While compares what is known about the robot at that moment, the same way.
	While map[string]any `json:"while,omitempty"`
	// Do runs in order. A step that fails ends the run.
	Do []Step `json:"do"`
	// CooldownMS is the least time between two runs. Zero means one second.
	CooldownMS int `json:"cooldown_ms,omitempty"`
}

// Step is one action of a rule.
type Step struct {
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args,omitempty"`
}

const (
	maxRules        = 200
	maxSteps        = 20
	defaultCooldown = time.Second
	minCooldown     = 250 * time.Millisecond
)

var ruleIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ErrNoRule means that there is no rule with that ID.
var ErrNoRule = errors.New("no such rule")

// Rules keeps the rules on disk and runs them.
type Rules struct {
	path    string
	bus     *Bus
	actions *Registry

	mu      sync.Mutex
	rules   []Rule
	last    map[string]time.Time
	running map[string]context.CancelCauseFunc
}

type ruleFile struct {
	Version int    `json:"version"`
	Rules   []Rule `json:"rules"`
}

// openRules reads path. A missing file means no rules. A file that can't be
// read is an error, so that it is never overwritten with an empty one.
func openRules(path string, bus *Bus, actions *Registry) (*Rules, error) {
	r := &Rules{path: path, bus: bus, actions: actions, rules: []Rule{},
		last: map[string]time.Time{}, running: map[string]context.CancelCauseFunc{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	var f ruleFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, rule := range f.Rules {
		if err := r.check(rule); err != nil {
			return nil, fmt.Errorf("%s: rule %q: %w", path, rule.ID, err)
		}
		if seen[rule.ID] {
			return nil, fmt.Errorf("%s: two rules are called %q", path, rule.ID)
		}
		seen[rule.ID] = true
		r.rules = append(r.rules, rule)
	}
	return r, nil
}

// List returns the rules in the order they were added.
func (r *Rules) List() []Rule {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Rule{}, r.rules...)
}

// Put adds a rule, or replaces the one with the same ID. It works at once. An
// empty ID gets one made from the name.
func (r *Rules) Put(rule Rule) (Rule, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rule.ID == "" {
		rule.ID = r.freeID(rule.Name)
	}
	if err := r.check(rule); err != nil {
		return rule, err
	}
	next := append([]Rule{}, r.rules...)
	found := false
	for i := range next {
		if next[i].ID == rule.ID {
			next[i], found = rule, true
		}
	}
	if !found {
		if len(next) >= maxRules {
			return rule, fmt.Errorf("there can be %d rules at most", maxRules)
		}
		next = append(next, rule)
	}
	return rule, r.save(next)
}

// Enable switches a rule on or off.
func (r *Rules) Enable(id string, on bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := append([]Rule{}, r.rules...)
	for i := range next {
		if next[i].ID == id {
			next[i].Enabled = on
			return r.save(next)
		}
	}
	return ErrNoRule
}

// Remove deletes a rule.
func (r *Rules) Remove(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := []Rule{}
	for _, rule := range r.rules {
		if rule.ID != id {
			next = append(next, rule)
		}
	}
	if len(next) == len(r.rules) {
		return ErrNoRule
	}
	return r.save(next)
}

// save writes first and changes the live rules after, so the two never differ.
func (r *Rules) save(next []Rule) error {
	raw, err := json.MarshalIndent(ruleFile{Version: 1, Rules: next}, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(r.path, append(raw, '\n')); err != nil {
		return fmt.Errorf("couldn't save the rules: %w", err)
	}
	r.rules = next
	return nil
}

func (r *Rules) freeID(name string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(name) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "rule"
	}
	id := base
	for n := 2; ; n++ {
		taken := false
		for _, rule := range r.rules {
			taken = taken || rule.ID == id
		}
		if !taken {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

func (r *Rules) check(rule Rule) error {
	if !ruleIDRe.MatchString(rule.ID) {
		return errors.New("id must be lowercase letters, digits, - and _")
	}
	if !ValidEventName(rule.On) {
		return errors.New("on must be the name of an event, like cube.tapped")
	}
	if strings.HasPrefix(rule.On, "action.") || strings.HasPrefix(rule.On, "rule.") {
		return errors.New("a rule can't start from an action or another rule: it could go round in circles")
	}
	if rule.CooldownMS < 0 {
		return errors.New("cooldown_ms can't be negative")
	}
	if len(rule.Do) == 0 || len(rule.Do) > maxSteps {
		return fmt.Errorf("do needs 1 to %d steps", maxSteps)
	}
	for i, s := range rule.Do {
		if !fullNameRe.MatchString(s.Action) {
			return fmt.Errorf("step %d: %q isn't the name of an action", i+1, s.Action)
		}
		// the robot or a device may be away while a rule is written, so an
		// action that isn't there now is fine
		if err := r.actions.Check(s.Action, s.Args); err != nil && !errors.Is(err, ErrUnknownAction) {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

// About reports whether a rule that is on now is about exactly what this event says: it
// names something in the event's data, and all of it fits. An agent leaves those to the
// rule. A rule for every event of that name, like "he heard anything", doesn't count.
func (r *Rules) About(e Event) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rule := range r.rules {
		if rule.Enabled && rule.On == e.Name && len(rule.Match) > 0 && matches(rule.Match, e.Data) && matches(rule.While, e.state) {
			return true
		}
	}
	return false
}

// run starts rules until ctx ends.
func (r *Rules) run(ctx context.Context) {
	events, cancel := r.bus.Subscribe(1024)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			r.handle(ctx, e)
		}
	}
}

func (r *Rules) handle(ctx context.Context, e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rule := range r.rules {
		if !rule.Enabled || rule.On != e.Name || !matches(rule.Match, e.Data) || !matches(rule.While, e.state) {
			continue
		}
		if r.running[rule.ID] != nil || time.Since(r.last[rule.ID]) < rule.cooldown() {
			continue
		}
		r.last[rule.ID] = time.Now()
		runCtx, cancel := context.WithCancelCause(ctx)
		r.running[rule.ID] = cancel
		go r.fire(context.WithValue(runCtx, ruleKey{}, rule.ID), rule, e)
	}
}

type ruleKey struct{}

func (r *Rules) fire(ctx context.Context, rule Rule, e Event) {
	defer func() {
		r.mu.Lock()
		r.running[rule.ID](nil)
		delete(r.running, rule.ID)
		r.mu.Unlock()
	}()
	r.bus.Publish(EventRuleFired, "lab", map[string]any{"rule": rule.ID, "name": rule.Name, "event": e.Seq})
	for i, s := range rule.Do {
		_, err := r.actions.Run(ctx, s.Action, s.Args)
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		if err != nil {
			r.bus.Publish(EventRuleFailed, "lab", map[string]any{"rule": rule.ID, "step": i + 1, "error": err.Error()})
			return
		}
	}
}

// stop ends every run, except the one that asked for it.
func (r *Rules) stop(ctx context.Context) {
	self, _ := ctx.Value(ruleKey{}).(string)
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, cancel := range r.running {
		if id != self {
			cancel(errStopped)
		}
	}
}

func (rule Rule) cooldown() time.Duration {
	if rule.CooldownMS == 0 {
		return defaultCooldown
	}
	return max(time.Duration(rule.CooldownMS)*time.Millisecond, minCooldown)
}

func matches(want, have map[string]any) bool {
	for key, w := range want {
		h, ok := have[key]
		if !ok {
			return false
		}
		list, isList := w.([]any)
		if !isList {
			list = []any{w}
		}
		hit := false
		for _, one := range list {
			hit = hit || same(one, h)
		}
		if !hit {
			return false
		}
	}
	return true
}

func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = bytes.NewReader(data).WriteTo(tmp)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
