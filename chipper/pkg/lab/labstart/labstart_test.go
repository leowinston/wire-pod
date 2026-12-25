package labstart

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/webguard"
)

func load(t *testing.T, env map[string]string) {
	t.Helper()
	vars.ApiConfigPath = filepath.Join(t.TempDir(), "apiConfig.json")
	if err := Load(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	socket = nil
	lab.SetCurrent(nil)
}

func TestOffChangesNothing(t *testing.T) {
	load(t, nil)
	mux := http.NewServeMux()
	if err := Start(context.Background(), mux); err != nil {
		t.Fatal(err)
	}
	if lab.Current() != nil || Simulator() {
		t.Error("the lab started by itself")
	}
	if _, pattern := mux.Handler(httptest.NewRequest("GET", "/api/lab/status", nil)); pattern != "" {
		t.Errorf("%q was registered", pattern)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.7:1000"
	w := httptest.NewRecorder()
	Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "as before") })).ServeHTTP(w, r)
	if w.Body.String() != "as before" || len(w.Header()) > 1 {
		t.Errorf("%q %v", w.Body, w.Header())
	}
}

func TestRealRobotKeepsTheAPILocal(t *testing.T) {
	load(t, map[string]string{"WIREPOD_LAB_ROBOT": "test-robot"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mux := http.NewServeMux()
	if err := Start(ctx, mux); err != nil {
		t.Fatal(err)
	}
	if Simulator() || lab.Current() == nil {
		t.Fatal("the lab should be on, in real mode")
	}
	for addr, want := range map[string]int{"127.0.0.1:9": 200, "[::1]:9": 200, "192.0.2.7:9": 403, "[2001:db8::1]:9": 403} {
		r := httptest.NewRequest("GET", "/api/lab/status", nil)
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		Wrap(mux).ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s got %d, want %d", addr, w.Code, want)
		}
	}
}

func simulator(t *testing.T) http.Handler {
	t.Helper()
	load(t, map[string]string{"WIREPOD_MODE": "simulator"})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "page") })
	if err := Start(ctx, mux); err != nil {
		t.Fatal(err)
	}
	return Wrap(webguard.Guard(mux))
}

func TestSimulatorTurnsOthersAway(t *testing.T) {
	h := simulator(t)
	try := func(change func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/lab/status", nil)
		r.RemoteAddr, r.Host = "127.0.0.1:9", "localhost:8080"
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for name, c := range map[string]struct {
		change func(*http.Request)
		want   int
	}{
		"this computer":            {func(r *http.Request) {}, 200},
		"by IPv6":                  {func(r *http.Request) { r.RemoteAddr, r.Host = "[::1]:9", "[::1]:8080" }, 200},
		"another computer":         {func(r *http.Request) { r.RemoteAddr = "192.0.2.7:9" }, 403},
		"a borrowed name":          {func(r *http.Request) { r.Host = "evil.example:8080" }, 403},
		"a borrowed local name":    {func(r *http.Request) { r.Host = "vector.local:8080" }, 403},
		"another website":          {func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }, 403},
		"its own page":             {func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8080") }, 200},
		"the socket, no origin":    {func(r *http.Request) { r.URL.Path = SocketPath }, 403},
		"the socket, wrong origin": {func(r *http.Request) { r.URL.Path = SocketPath; r.Header.Set("Origin", "http://localhost:8080") }, 403},
	} {
		if got := try(c.change).Code; got != c.want {
			t.Errorf("%s got %d, want %d", name, got, c.want)
		}
	}
	csp := try(func(r *http.Request) { r.URL.Path = "/lab.html" }).Header().Get("Content-Security-Policy")
	if csp != "frame-ancestors 'self' http://localhost:5173 http://127.0.0.1:5173" {
		t.Errorf("who may frame it: %q", csp)
	}
}

func TestSimulatorListensOnLoopbackOnly(t *testing.T) {
	simulator(t)
	listeners, err := loopback("0")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range listeners {
		defer l.Close()
		if !l.Addr().(*net.TCPAddr).IP.IsLoopback() {
			t.Errorf("listening on %s", l.Addr())
		}
	}
}

func TestAPI(t *testing.T) {
	h := simulator(t)
	call := func(method, path, contentType, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr, r.Host = "127.0.0.1:9", "localhost:8080"
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	const js = "application/json"
	if code, _ := call("POST", "/api/lab/rules", "text/plain", `{}`); code != 415 {
		t.Errorf("a form post from another site gave %d", code)
	}
	code, body := call("POST", "/api/lab/rules", js, `{"name":"Hi","enabled":true,"on":"touched","do":[{"action":"robot_say","args":{"text":"hi"}}]}`)
	var rule lab.Rule
	if json.Unmarshal([]byte(body), &rule); code != 200 || rule.ID != "hi" {
		t.Fatalf("%d %s", code, body)
	}
	if code, body = call("POST", "/api/lab/rules/hi/enabled", js, `{"enabled":false}`); code != 200 || lab.Current().Rules.List()[0].Enabled {
		t.Errorf("%d %s", code, body)
	}
	if code, body = call("POST", "/api/lab/rules", js, `{"on":"touched"}`); code != 400 || !strings.Contains(body, "steps") {
		t.Errorf("%d %s", code, body)
	}
	if code, body = call("POST", "/api/lab/run", js, `{"action":"robot_say","args":{"text":"hi"}}`); code != 400 || !strings.Contains(body, "right now") {
		t.Errorf("with nobody there: %d %s", code, body)
	}
	if code, _ = call("DELETE", "/api/lab/rules/hi", "", ""); code != 200 {
		t.Errorf("remove gave %d", code)
	}
	if code, _ = call("DELETE", "/api/lab/rules/hi", "", ""); code != 404 {
		t.Errorf("removing it again gave %d", code)
	}
	if code, body = call("GET", "/api/lab/actions", "", ""); code != 200 || !strings.Contains(body, "robot_stop") {
		t.Errorf("%d %s", code, body)
	}
}
