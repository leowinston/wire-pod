// Package labstart fits the lab into wire-pod. The rest of wire-pod only calls
// the functions here, and with the lab off none of them does anything.
package labstart

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fforchino/vector-go-sdk/pkg/vectorpb"
	"github.com/kercre123/wire-pod/chipper/pkg/botconn"
	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/lab/sdkbody"
	"github.com/kercre123/wire-pod/chipper/pkg/lab/simbody"
	"github.com/kercre123/wire-pod/chipper/pkg/logger"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	ttr "github.com/kercre123/wire-pod/chipper/pkg/wirepod/ttr"
)

// SocketPath is where the simulated body connects.
const SocketPath = "/api/sim/body"

var (
	mu       sync.RWMutex
	settings = lab.Settings{Mode: lab.ModeReal}
	socket   http.Handler
)

// Load reads the settings. Call it once vars knows where its files are.
func Load(getenv func(string) string) error {
	s, err := lab.LoadSettings(dir(), getenv)
	if err != nil {
		return err
	}
	mu.Lock()
	settings = s
	mu.Unlock()
	return nil
}

func dir() string { return filepath.Dir(vars.ApiConfigPath) }

// Simulator reports whether wire-pod runs without a robot, on this computer
// only.
func Simulator() bool {
	mu.RLock()
	defer mu.RUnlock()
	return settings.Mode == lab.ModeSimulator
}

// Start starts the lab, if it is on, and puts its API on mux.
func Start(ctx context.Context, mux *http.ServeMux) error {
	mu.RLock()
	s := settings
	mu.RUnlock()
	if !s.On() {
		return nil
	}
	var robot lab.Robot
	if s.Mode == lab.ModeSimulator {
		body := simbody.New(s.DormOrigins)
		mu.Lock()
		socket = body
		mu.Unlock()
		robot = body
	} else {
		robot = sdkbody.New("Vector", func() (vectorpb.ExternalInterfaceClient, error) {
			vec, err := botconn.Get(s.Robot)
			if err != nil {
				return nil, err
			}
			return vec.Conn, nil
		}, func(msg string) { logger.Println(msg) })
	}
	l, err := lab.New(s, robot, dir())
	if err != nil {
		return err
	}
	mux.Handle("/api/lab/", l.Handler())
	lab.SetCurrent(l)
	if s.Mode == lab.ModeSimulator {
		ttr.AnswerSimulator(ctx, l)
	}
	go l.Run(ctx)
	fmt.Println("Vector lab is on, mode " + s.Mode + ": http://localhost:" + vars.WebPort + "/lab.html")
	return nil
}

// Wrap goes around the whole web server. In simulator mode it turns away
// everything that isn't this computer, and lets the dorm's page connect as the
// robot's body and show wire-pod's pages on its TV.
func Wrap(next http.Handler) http.Handler {
	if !Simulator() {
		return next
	}
	mu.RLock()
	body := socket
	frame := "frame-ancestors 'self' " + strings.Join(settings.DormOrigins, " ")
	mu.RUnlock()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// the name is checked too, or a website could point its own name at
		// this computer and pass for a local page
		if !lab.FromThisComputer(r) || !localName(r.Host) {
			http.Error(w, "in simulator mode wire-pod only answers the computer it runs on", http.StatusForbidden)
			return
		}
		if r.URL.Path == SocketPath && body != nil {
			body.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", frame)
		next.ServeHTTP(w, r)
	})
}

func localName(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Serve is srv.ListenAndServe, except in simulator mode: then it listens on
// this computer's own addresses and no others.
func Serve(srv *http.Server) error {
	if !Simulator() {
		return srv.ListenAndServe()
	}
	_, port, err := net.SplitHostPort(srv.Addr)
	if err != nil {
		return err
	}
	listeners, err := loopback(port)
	if err != nil {
		return err
	}
	failed := make(chan error, len(listeners))
	for _, l := range listeners {
		go func() { failed <- srv.Serve(l) }()
	}
	return <-failed
}

func loopback(port string) ([]net.Listener, error) {
	v4, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		return nil, err
	}
	out := []net.Listener{v4}
	// browsers may try ::1 first for "localhost". a computer without IPv6 is
	// fine, but another program answering there in wire-pod's place is not
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
	if err == nil {
		out = append(out, v6)
	} else if inUse(err) {
		v4.Close()
		return nil, err
	}
	return out, nil
}

func inUse(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && strings.Contains(op.Err.Error(), "in use")
}
