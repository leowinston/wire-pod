package lab

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/webguard"
)

const maxRequestBytes = 64 << 10

// Handler serves the local API under /api/lab/. It answers this computer only,
// in every mode, because it can move a robot and has no login.
//
//	GET    /api/lab/status            mode and robot
//	GET    /api/lab/actions           what can be called now
//	POST   /api/lab/run               {"action":"robot_say","args":{"text":"Hi"}}
//	POST   /api/lab/stop              {}
//	GET    /api/lab/events            the last events
//	GET    /api/lab/stream            events as they happen (server-sent events)
//	GET    /api/lab/rules             all rules
//	POST   /api/lab/rules             add a rule, or replace the one with its id
//	POST   /api/lab/rules/{id}/enabled  {"enabled":false}
//	DELETE /api/lab/rules/{id}
func (l *Lab) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/lab/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"mode": l.Settings.Mode, "robot": l.Robot()})
	})
	mux.HandleFunc("GET /api/lab/actions", func(w http.ResponseWriter, r *http.Request) {
		reply(w, l.Actions.List())
	})
	mux.HandleFunc("POST /api/lab/run", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action string          `json:"action"`
			Args   json.RawMessage `json:"args"`
		}
		if !read(w, r, &in) {
			return
		}
		// a page that goes away mid-drive takes its request with it, and a
		// movement that nobody waits for is stopped
		msg, err := l.Actions.Run(r.Context(), in.Action, in.Args)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		reply(w, map[string]any{"ok": true, "message": msg})
	})
	mux.HandleFunc("POST /api/lab/stop", func(w http.ResponseWriter, r *http.Request) {
		if !webguard.RequireJSON(w, r) {
			return
		}
		if err := l.Stop(r.Context()); err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/lab/events", func(w http.ResponseWriter, r *http.Request) {
		reply(w, l.Events.Recent())
	})
	mux.HandleFunc("GET /api/lab/stream", l.stream)
	mux.HandleFunc("GET /api/lab/rules", func(w http.ResponseWriter, r *http.Request) {
		reply(w, l.Rules.List())
	})
	mux.HandleFunc("POST /api/lab/rules", func(w http.ResponseWriter, r *http.Request) {
		var rule Rule
		if !read(w, r, &rule) {
			return
		}
		rule, err := l.Rules.Put(rule)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		reply(w, rule)
	})
	mux.HandleFunc("POST /api/lab/rules/{id}/enabled", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !read(w, r, &in) {
			return
		}
		ruleResult(w, l.Rules.Enable(r.PathValue("id"), in.Enabled))
	})
	mux.HandleFunc("DELETE /api/lab/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		ruleResult(w, l.Rules.Remove(r.PathValue("id")))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !FromThisComputer(r) {
			fail(w, http.StatusForbidden, errors.New("the lab only answers the computer it runs on"))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// FromThisComputer reports whether the connection came over loopback.
func FromThisComputer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (l *Lab) stream(w http.ResponseWriter, r *http.Request) {
	events, cancel := l.Events.Subscribe(64)
	defer cancel()
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, ": hello\n\n")
	if rc.Flush() != nil {
		return
	}
	alive := time.NewTicker(20 * time.Second)
	defer alive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-alive.C:
			fmt.Fprint(w, ": still here\n\n")
		case e := <-events:
			raw, err := json.Marshal(e)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if rc.Flush() != nil {
			return
		}
	}
}

func read(w http.ResponseWriter, r *http.Request, into any) bool {
	if !webguard.RequireJSON(w, r) {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		fail(w, http.StatusBadRequest, fmt.Errorf("couldn't read that: %w", err))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
}

func ruleResult(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNoRule):
		fail(w, http.StatusNotFound, err)
	case err != nil:
		fail(w, http.StatusInternalServerError, err)
	default:
		reply(w, map[string]any{"ok": true})
	}
}
