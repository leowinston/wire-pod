package simbody_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/lab/simbody"
	"golang.org/x/net/websocket"
)

const dorm = "http://localhost:5173"

// fakeBody speaks the page's side of the socket. It drives for as long as it is
// allowed to, and does everything else at once.
type fakeBody struct {
	ws *websocket.Conn

	mu       sync.Mutex
	got      []string
	driving  bool
	finished chan struct{}
}

type msg map[string]any

func connect(t *testing.T, url, origin string) (*websocket.Conn, error) {
	t.Helper()
	return websocket.Dial("ws"+strings.TrimPrefix(url, "http"), "", origin)
}

func newFakeBody(t *testing.T, url string) *fakeBody {
	t.Helper()
	ws, err := connect(t, url, dorm)
	if err != nil {
		t.Fatal(err)
	}
	b := &fakeBody{ws: ws, finished: make(chan struct{})}
	t.Cleanup(func() { ws.Close() })
	b.send(msg{"type": "hello", "body": "dorm", "capabilities": []string{"say", "drive", "sleep", "levitate"}})
	var first msg
	if err := websocket.JSON.Receive(ws, &first); err != nil || first["type"] != "welcome" || first["robot"] != "sim" || first["v"] != 1.0 {
		t.Fatalf("instead of a welcome: %v, %v", first, err)
	}
	go b.run()
	return b
}

func (b *fakeBody) send(m msg) {
	m["v"] = 1
	websocket.JSON.Send(b.ws, m)
}

func (b *fakeBody) run() {
	defer close(b.finished)
	for {
		var m msg
		if err := websocket.JSON.Receive(b.ws, &m); err != nil {
			b.mu.Lock()
			b.driving = false // what every body must do when the socket drops
			b.mu.Unlock()
			return
		}
		b.mu.Lock()
		name, _ := m["name"].(string)
		b.got = append(b.got, strings.TrimSpace(m["type"].(string)+" "+name))
		switch {
		case m["type"] == "stop":
			b.driving = false
		case name == "drive":
			b.driving = true
		}
		b.mu.Unlock()
		if name == "say" {
			b.send(msg{"type": "result", "id": m["id"], "ok": true, "error": ""})
		}
		if name == "sleep" {
			b.send(msg{"type": "result", "id": m["id"], "ok": false, "error": "not tired"})
		}
	}
}

func (b *fakeBody) isDriving() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.driving
}

func (b *fakeBody) heard(what string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, g := range b.got {
		if g == what {
			return true
		}
	}
	return false
}

func start(t *testing.T) (*lab.Lab, string) {
	t.Helper()
	body := simbody.New([]string{dorm})
	l, err := lab.New(lab.Settings{Mode: lab.ModeSimulator}, body, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go l.Run(ctx)
	srv := httptest.NewServer(body)
	t.Cleanup(srv.Close)
	// Run gets ready in the background, and the page would just try again
	waitFor(t, "the socket", func() bool {
		ws, err := connect(t, srv.URL, dorm)
		if err == nil {
			ws.Close()
		}
		return err == nil
	})
	return l, srv.URL
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited too long for %s", what)
}

func run(l *lab.Lab, action, args string) error {
	_, err := l.Actions.Run(context.Background(), action, json.RawMessage(args))
	return err
}

func TestConnectCommandResult(t *testing.T) {
	l, url := start(t)
	if err := run(l, "robot_say", `{"text":"hi"}`); !errors.Is(err, lab.ErrUnknownAction) {
		t.Errorf("before anyone is there: %v", err)
	}
	newFakeBody(t, url)
	waitFor(t, "the connection", func() bool { return l.Robot().Connected })
	s := l.Robot()
	if s.Body != "dorm" || len(s.Capabilities) != 3 {
		t.Errorf("a capability nobody knows should be left out: %+v", s)
	}
	if err := run(l, "robot_say", `{"text":"hi"}`); err != nil {
		t.Error(err)
	}
	if err := run(l, "robot_sleep", `{"deep":true}`); err == nil || err.Error() != "not tired" {
		t.Errorf("the body's own words should come back, got %v", err)
	}
}

func TestEventsStateAndRule(t *testing.T) {
	l, url := start(t)
	if _, err := l.Rules.Put(lab.Rule{Name: "double", Enabled: true, On: "cube.tapped",
		Match: map[string]any{"count": 2.0}, While: map[string]any{"docked": true},
		Do: []lab.Step{{Action: "robot_say", Args: json.RawMessage(`{"text":"yes?"}`)}}}); err != nil {
		t.Fatal(err)
	}
	b := newFakeBody(t, url)
	waitFor(t, "the connection", func() bool { return l.Robot().Connected })
	websocket.Message.Send(b.ws, "this isn't JSON")
	b.send(msg{"type": "poem", "roses": "red"})
	b.send(msg{"type": "event", "name": "robot.connected"}) // not his to say
	b.send(msg{"type": "event", "name": "Not A Name"})
	b.send(msg{"type": "event", "name": "cube.tapped", "data": msg{"count": 2}}) // not docked yet
	b.send(msg{"type": "state", "data": msg{"docked": true, "x_mm": 12}})
	b.send(msg{"type": "event", "name": "cube.tapped", "data": msg{"count": 2}, "extra": 1})
	waitFor(t, "the rule to make him talk", func() bool { return b.heard("command say") })
	if s := l.Robot().State; s["docked"] != true || s["x_mm"] != 12.0 {
		t.Errorf("state is %v", s)
	}
	names := map[string]int{}
	for _, e := range l.Events.Recent() {
		names[e.Name+" from "+e.Source]++
	}
	if names["cube.tapped from simulator"] != 2 || names["rule.fired from lab"] != 1 || names["robot.connected from simulator"] != 1 || names["Not A Name from simulator"] != 0 {
		t.Errorf("events: %v", names)
	}
}

func TestStopAndDroppedConnection(t *testing.T) {
	l, url := start(t)
	b := newFakeBody(t, url)
	waitFor(t, "the connection", func() bool { return l.Robot().Connected })

	result := make(chan error, 1)
	drive := func() { result <- run(l, "robot_drive", `{"mm":300}`) }
	go drive()
	waitFor(t, "him to drive", b.isDriving)
	if err := l.Stop(context.Background()); err != nil {
		t.Error(err)
	}
	if err := <-result; err == nil {
		t.Error("a stopped drive can't have worked")
	}
	waitFor(t, "him to stand still", func() bool { return !b.isDriving() })

	go drive()
	waitFor(t, "him to drive again", b.isDriving)
	b.ws.Close()
	if err := <-result; err == nil {
		t.Error("a drive that lost its body can't have worked")
	}
	<-b.finished
	if b.isDriving() {
		t.Error("the body went on after the drop")
	}
	waitFor(t, "the disconnect", func() bool { return !l.Robot().Connected })

	again := newFakeBody(t, url)
	waitFor(t, "him to be back", func() bool { return l.Robot().Connected })
	time.Sleep(30 * time.Millisecond)
	if again.heard("command drive") {
		t.Error("the old drive was sent again")
	}
}

func TestOnlyTheDormMayConnect(t *testing.T) {
	_, url := start(t)
	for _, origin := range []string{"http://evil.example", "http://localhost:8080", "https://localhost:5173", "http://localhost:51730", "null"} {
		if ws, err := connect(t, url, origin); err == nil {
			ws.Close()
			t.Errorf("%s was let in", origin)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	simbody.New([]string{dorm}).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("no origin at all gave %d", w.Code)
	}
}

func TestSecondBodyAndBadHello(t *testing.T) {
	l, url := start(t)
	newFakeBody(t, url)
	waitFor(t, "the connection", func() bool { return l.Robot().Connected })
	ws, err := connect(t, url, dorm)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	websocket.JSON.Send(ws, msg{"v": 1, "type": "hello", "body": "other"})
	var m msg
	if err := websocket.JSON.Receive(ws, &m); err == nil {
		t.Errorf("a second body got %v", m)
	}
	if s := l.Robot(); !s.Connected || s.Body != "dorm" {
		t.Errorf("the first body lost him: %+v", s)
	}
	ws2, err := connect(t, url, dorm)
	if err != nil {
		t.Fatal(err)
	}
	defer ws2.Close()
	websocket.JSON.Send(ws2, msg{"v": 9, "type": "hello"})
	if err := websocket.JSON.Receive(ws2, &m); err == nil {
		t.Errorf("an unknown version got %v", m)
	}
}
