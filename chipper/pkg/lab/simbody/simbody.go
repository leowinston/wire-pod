// Package simbody is the simulated Vector: a web page that draws him connects
// here and becomes his body. There is no pairing. The page says hello and that
// is all.
//
// Messages are JSON objects in WebSocket text frames, each with "v":1 and a
// "type". Types and fields that aren't known are ignored, by both sides.
//
// From the body:
//
//	{"v":1,"type":"hello","body":"dorm","capabilities":["say","drive"]}
//	{"v":1,"type":"event","name":"cube.tapped","data":{"count":1}}
//	{"v":1,"type":"state","data":{"docked":true}}
//	{"v":1,"type":"result","id":"7","ok":true,"error":""}
//
// To the body:
//
//	{"v":1,"type":"welcome","robot":"sim"}
//	{"v":1,"type":"command","id":"7","name":"say","args":{"text":"Hello"}}
//	{"v":1,"type":"stop"}
//
// A body whose connection drops stops moving by itself. Commands that were
// under way fail here, and are not sent again when it comes back.
package simbody

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"golang.org/x/net/websocket"
)

const (
	protocol        = 1
	maxMessageBytes = 64 << 10
	helloTimeout    = 10 * time.Second
	writeTimeout    = 5 * time.Second

	// CloseTaken is the close code for a second body: there is one Vector, and
	// the page that already has him keeps him.
	CloseTaken = 4001
	// CloseBadHello is the close code for a body that didn't say hello.
	CloseBadHello = 4002
)

var errAway = errors.New("the simulated Vector isn't connected")

type message struct {
	V            int             `json:"v"`
	Type         string          `json:"type"`
	ID           string          `json:"id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Args         json.RawMessage `json:"args,omitempty"`
	Robot        string          `json:"robot,omitempty"`
	Body         string          `json:"body,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Data         map[string]any  `json:"data,omitempty"`
	OK           bool            `json:"ok,omitempty"`
	Error        string          `json:"error,omitempty"`
}

// Body is the lab.Robot, and the http.Handler for the page's connection.
type Body struct {
	origins map[string]bool
	ready   chan struct{}

	mu   sync.Mutex
	host lab.Host
	conn *conn
	next int
}

type conn struct {
	ws      *websocket.Conn
	caps    []lab.Capability
	writeMu sync.Mutex
	waiting map[string]chan message
	gone    chan struct{}
}

// New returns a body that only pages from these origins may be.
func New(origins []string) *Body {
	b := &Body{origins: map[string]bool{}, ready: make(chan struct{})}
	for _, o := range origins {
		b.origins[strings.ToLower(o)] = true
	}
	return b
}

func (b *Body) Kind() string { return "simulator" }

// Run waits for ctx to end: the page does the connecting.
func (b *Body) Run(ctx context.Context, host lab.Host) {
	b.mu.Lock()
	b.host = host
	b.mu.Unlock()
	close(b.ready)
	<-ctx.Done()
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c != nil {
		c.ws.Close()
	}
}

func (b *Body) Capabilities() []lab.Capability {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn == nil {
		return nil
	}
	return b.conn.caps
}

func (b *Body) Do(ctx context.Context, name string, args json.RawMessage) error {
	b.mu.Lock()
	c := b.conn
	if c == nil {
		b.mu.Unlock()
		return errAway
	}
	b.next++
	id := strconv.Itoa(b.next)
	answer := make(chan message, 1)
	c.waiting[id] = answer
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(c.waiting, id)
		b.mu.Unlock()
	}()
	if err := c.send(message{Type: "command", ID: id, Name: name, Args: args}); err != nil {
		return errAway
	}
	select {
	case m := <-answer:
		if m.OK {
			return nil
		}
		if m.Error == "" {
			return fmt.Errorf("%s didn't work", name)
		}
		return errors.New(clip(m.Error, 300))
	case <-c.gone:
		return errAway
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (b *Body) Stop(ctx context.Context) error {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	if c == nil {
		return errAway
	}
	return c.send(message{Type: "stop"})
}

func (b *Body) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// a browser always sends the page's origin with a WebSocket, and a page
	// can't fake it. none at all means it isn't a page
	if !b.origins[strings.ToLower(r.Header.Get("Origin"))] {
		http.Error(w, "this page isn't the dorm", http.StatusForbidden)
		return
	}
	select {
	case <-b.ready:
	default:
		http.Error(w, "still starting", http.StatusServiceUnavailable)
		return
	}
	websocket.Server{
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler:   b.serve,
	}.ServeHTTP(w, r)
}

func (b *Body) serve(ws *websocket.Conn) {
	defer ws.Close()
	ws.MaxPayloadBytes = maxMessageBytes

	ws.SetReadDeadline(time.Now().Add(helloTimeout))
	hello, err := receive(ws)
	if err != nil || hello.Type != "hello" || hello.V != protocol {
		ws.WriteClose(CloseBadHello)
		return
	}
	ws.SetReadDeadline(time.Time{})

	c := &conn{ws: ws, waiting: map[string]chan message{}, gone: make(chan struct{})}
	seen := map[string]bool{}
	for _, name := range hello.Capabilities {
		if lab.IsCommand(name) && !seen[name] {
			seen[name] = true
			c.caps = append(c.caps, lab.Capability{Command: name})
		}
	}
	// welcome goes out while nobody else can see the connection, so that it is
	// always the first message
	b.mu.Lock()
	if b.conn != nil {
		b.mu.Unlock()
		ws.WriteClose(CloseTaken)
		return
	}
	if c.send(message{Type: "welcome", Robot: "sim"}) != nil {
		b.mu.Unlock()
		return
	}
	b.conn = c
	host := b.host
	b.mu.Unlock()

	host.Connection(true, clip(hello.Body, 60))
	defer func() {
		// say that he is gone before another body can take over, or the two
		// reports could arrive the wrong way round
		host.Connection(false, clip(hello.Body, 60))
		close(c.gone)
		b.mu.Lock()
		b.conn = nil
		b.mu.Unlock()
	}()

	for {
		m, err := receive(ws)
		if err != nil {
			return
		}
		switch m.Type {
		case "event":
			if fromBody(m.Name) {
				host.Event(m.Name, m.Data)
			}
		case "state":
			host.State(m.Data)
		case "result":
			b.mu.Lock()
			answer := c.waiting[m.ID]
			delete(c.waiting, m.ID)
			b.mu.Unlock()
			if answer != nil {
				answer <- m
			}
		}
	}
}

// fromBody keeps a body from speaking for wire-pod itself.
func fromBody(name string) bool {
	if !lab.ValidEventName(name) {
		return false
	}
	for _, own := range []string{"robot.", "action.", "rule.", "clock."} {
		if strings.HasPrefix(name, own) {
			return false
		}
	}
	return true
}

// receive returns the next message. One that isn't JSON comes back empty, so
// that it is ignored like any other unknown message.
func receive(ws *websocket.Conn) (message, error) {
	var raw string
	if err := websocket.Message.Receive(ws, &raw); err != nil {
		return message{}, err
	}
	var m message
	if json.Unmarshal([]byte(raw), &m) != nil {
		return message{}, nil
	}
	return m, nil
}

func (c *conn) send(m message) error {
	m.V = protocol
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := websocket.Message.Send(c.ws, string(raw)); err != nil {
		c.ws.Close()
		return err
	}
	return nil
}

func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}
