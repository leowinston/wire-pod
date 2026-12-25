package webserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/match"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/speech"
	"github.com/kercre123/wire-pod/chipper/pkg/webguard"
	ttr "github.com/kercre123/wire-pod/chipper/pkg/wirepod/ttr"
)

const maxAgentSteps = 20

func handleGetVoice(w http.ResponseWriter) {
	cfg := vars.Config()
	names := []string{}
	for _, intent := range vars.IntentList {
		if !slices.Contains(names, intent.Name) {
			names = append(names, intent.Name)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Settings             vars.VoiceConfig `json:"settings"`
		Commands             []string         `json:"commands"`
		Voices               []string         `json:"voices"`
		RecommendedThreshold float64          `json:"recommended_threshold"`
		// false if this language has no word lists, so the limit does nothing
		CanScore bool `json:"can_score"`
		// true if the agent is on and has an AI provider
		AgentReady bool `json:"agent_ready"`
	}{
		Settings:             cfg.Voice,
		Commands:             names,
		Voices:               speech.Names(),
		RecommendedThreshold: match.RecommendedThreshold,
		CanScore:             match.Options{Threshold: 1, Language: cfg.STT.Language}.Scores(),
		AgentReady:           ttr.AgentEnabled(),
	})
}

func handleSetVoice(w http.ResponseWriter, r *http.Request) {
	if !webguard.RequireJSON(w, r) {
		return
	}
	var settings vars.VoiceConfig
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if err := checkVoice(&settings); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	vars.UpdateConfig(func(c *vars.APIConfig) {
		c.Voice = settings
	})
	vars.WriteConfigToDisk()
	fmt.Fprint(w, "Changes successfully applied.")
}

func checkVoice(settings *vars.VoiceConfig) error {
	if settings.MatchThreshold < 0 || settings.MatchThreshold > 1 {
		return errors.New("the match limit must be from 0 to 1")
	}
	if settings.AgentMaxSteps < 0 || settings.AgentMaxSteps > maxAgentSteps {
		return fmt.Errorf("the agent's steps must be from 0 to %d", maxAgentSteps)
	}
	if settings.Speaker != "" && !slices.Contains(speech.Names(), settings.Speaker) {
		return fmt.Errorf("there is no voice called %q", settings.Speaker)
	}
	for name, mode := range settings.Commands {
		switch mode {
		case vars.CommandAgent, vars.CommandOff:
		case vars.CommandKeep:
			delete(settings.Commands, name)
		default:
			return fmt.Errorf("%s can't be set to %q", name, mode)
		}
	}
	return nil
}
