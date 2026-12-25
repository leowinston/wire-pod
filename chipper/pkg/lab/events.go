package lab

import (
	"regexp"
	"sync"
	"time"
)

// Events that wire-pod itself publishes. Robot backends publish the rest:
// cube.tapped, cube.moved, cube.up_axis, touched, docked, undocked, heard.
const (
	EventRobotConnected    = "robot.connected"
	EventRobotDisconnected = "robot.disconnected"
	EventClockMinute       = "clock.minute"
	EventActionDone        = "action.done"
	EventActionFailed      = "action.failed"
	EventRuleFired         = "rule.fired"
	EventRuleFailed        = "rule.failed"
)

var eventNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}(\.[a-z][a-z0-9_]{0,31}){0,2}$`)

// ValidEventName reports whether name looks like "touched" or "cube.tapped".
func ValidEventName(name string) bool { return eventNameRe.MatchString(name) }

// Event is one thing that happened. Data is shared between subscribers, so
// treat it as read-only.
type Event struct {
	Seq    uint64         `json:"seq"`
	Time   time.Time      `json:"time"`
	Name   string         `json:"name"`
	Source string         `json:"source"`
	Data   map[string]any `json:"data"`

	// state is what was known about the robot when it happened. Rules compare
	// this and not what is known by the time they get to the event.
	state map[string]any
}

// Bus is the one stream that every event goes through.
type Bus struct {
	mu      sync.Mutex
	seq     uint64
	history []Event
	keep    int
	subs    map[chan Event]struct{}
	state   func() map[string]any // set before the first Publish
}

// NewBus returns a bus that remembers the last keep events.
func NewBus(keep int) *Bus {
	return &Bus{keep: keep, subs: map[chan Event]struct{}{}}
}

// Publish never blocks. A subscriber that falls behind loses its oldest events.
func (b *Bus) Publish(name, source string, data map[string]any) Event {
	if data == nil {
		data = map[string]any{}
	}
	var state map[string]any
	if b.state != nil {
		state = b.state()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	e := Event{Seq: b.seq, Time: time.Now(), Name: name, Source: source, Data: data, state: state}
	b.history = append(b.history, e)
	if len(b.history) > b.keep {
		b.history = append([]Event(nil), b.history[len(b.history)-b.keep:]...)
	}
	for ch := range b.subs {
		select {
		case ch <- e:
			continue
		default:
		}
		// full: drop the oldest. only Publish sends, and it holds the lock,
		// so there is room for the new one afterwards
		select {
		case <-ch:
		default:
		}
		ch <- e
	}
	return e
}

// Subscribe returns future events and a function that ends the subscription and
// closes the channel.
func (b *Bus) Subscribe(buffer int) (<-chan Event, func()) {
	if buffer < 1 {
		buffer = 1
	}
	ch := make(chan Event, buffer)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[ch]; ok {
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// Recent returns the remembered events, oldest first.
func (b *Bus) Recent() []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Event{}, b.history...)
}
