package labstart

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"golang.org/x/net/websocket"
)

// The whole way in simulator mode: words arrive on the socket, the model picks an action,
// the body is told to do it, the model hears how it went, and he says the answer.
func TestFromASentenceToTheBody(t *testing.T) {
	answers := []string{
		`{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"robot_fetch_cube","arguments":"{}"}}]}`,
		`{"role":"assistant","content":"Here is your cube."}`,
	}
	asked := make(chan string, len(answers))
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":`+answers[len(asked)]+`}]}`)
		asked <- string(body)
	}))
	defer model.Close()
	old := vars.Config()
	defer vars.UpdateConfig(func(c *vars.APIConfig) { *c = old })
	vars.UpdateConfig(func(c *vars.APIConfig) {
		c.Knowledge.Enable, c.Knowledge.Provider, c.Knowledge.Endpoint, c.Knowledge.Model = true, "custom", model.URL, "test"
		c.Voice.AgentEnable = true
	})
	server := httptest.NewServer(simulator(t))
	defer server.Close()

	var ws *websocket.Conn
	var err error
	for range 100 {
		if ws, err = websocket.Dial("ws"+strings.TrimPrefix(server.URL, "http")+SocketPath, "", "http://localhost:5173"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetDeadline(time.Now().Add(10 * time.Second))
	send := func(m map[string]any) {
		m["v"] = 1
		if err := websocket.JSON.Send(ws, m); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{"type": "hello", "body": "dorm", "capabilities": []string{"say", "fetch_cube"}})
	var got []string
	for len(got) < 2 {
		var m struct {
			Type, ID, Name string
			Args           json.RawMessage
		}
		if err := websocket.JSON.Receive(ws, &m); err != nil {
			t.Fatal(got, err)
		}
		switch m.Type {
		case "welcome":
			send(map[string]any{"type": "event", "name": "heard", "data": map[string]any{"text": "Could you bring me your cube?"}})
		case "command":
			got = append(got, m.Name+" "+string(m.Args))
			send(map[string]any{"type": "result", "id": m.ID, "ok": true})
		}
	}
	if want := []string{"fetch_cube {}", `say {"text":"Here is your cube."}`}; !slices.Equal(got, want) {
		t.Errorf("he was told %q, want %q", got, want)
	}
	if first := <-asked; !strings.Contains(first, "Could you bring me your cube?") || !strings.Contains(first, "robot_fetch_cube") {
		t.Errorf("the model was asked %s", first)
	}
	if second := <-asked; !strings.Contains(second, `"content":"done"`) {
		t.Errorf("the model wasn't told how it went: %s", second)
	}
}
