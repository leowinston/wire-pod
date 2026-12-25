// Command simulator is wire-pod for a simulated Vector and nothing else. It
// needs Go and no speech or audio libraries, because the page that draws him
// sends what it heard as text. From the chipper folder:
//
//	go run ./cmd/simulator
//
// The full programs do the same with WIREPOD_MODE=simulator.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/kercre123/wire-pod/chipper/pkg/lab"
	"github.com/kercre123/wire-pod/chipper/pkg/lab/labstart"
	"github.com/kercre123/wire-pod/chipper/pkg/logger"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/voicehttp"
	"github.com/kercre123/wire-pod/chipper/pkg/webguard"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "simulator:", err)
		os.Exit(1)
	}
}

func run() error {
	if _, err := os.Stat("webroot/lab.html"); err != nil {
		return fmt.Errorf("run this from wire-pod's chipper folder: %w", err)
	}
	logger.Init()
	vars.Init()
	err := labstart.Load(func(name string) string {
		if name == "WIREPOD_MODE" {
			return lab.ModeSimulator
		}
		return os.Getenv(name)
	})
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir("webroot")))
	// wire-pod's own front page is about real robots
	mux.Handle("GET /{$}", http.RedirectHandler("/lab.html", http.StatusTemporaryRedirect))
	// the pages for the agent and its AI provider
	for _, name := range []string{"get_voice", "set_voice", "get_kg_api", "set_kg_api", "delete_chats"} {
		mux.HandleFunc("/api/"+name, voicehttp.Handler)
	}
	if err := labstart.Start(context.Background(), mux); err != nil {
		return err
	}
	return labstart.Serve(&http.Server{
		Addr:              ":" + vars.WebPort,
		Handler:           labstart.Wrap(webguard.Guard(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	})
}
