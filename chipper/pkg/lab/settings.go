package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// ModeReal is wire-pod as it always was. It is the default.
	ModeReal = "real"
	// ModeSimulator needs no robot, and nothing outside this computer can
	// reach it.
	ModeSimulator = "simulator"

	// SettingsFile and RulesFile live beside wire-pod's own apiConfig.json.
	SettingsFile = "labSettings.json"
	RulesFile    = "labRules.json"
)

// Settings is the lab's switch. The environment wins over the file:
// WIREPOD_MODE, WIREPOD_DORM_ORIGINS (comma separated) and WIREPOD_LAB_ROBOT.
type Settings struct {
	Mode string `json:"mode"`
	// DormOrigins are the pages that may be the simulated robot's body.
	DormOrigins []string `json:"dorm_origins"`
	// Robot is the serial number of the robot to use the lab with, in real
	// mode. Empty leaves the lab off.
	Robot string `json:"robot"`
}

// On reports whether there is a lab at all.
func (s Settings) On() bool { return s.Mode == ModeSimulator || s.Robot != "" }

var defaultDormOrigins = []string{"http://localhost:5173", "http://127.0.0.1:5173"}

// LoadSettings reads SettingsFile in dir, if it is there, and the environment.
// Something it can't make sense of is an error: a misspelled mode must not turn
// into the mode that other computers can reach.
func LoadSettings(dir string, getenv func(string) string) (Settings, error) {
	s := Settings{}
	path := filepath.Join(dir, SettingsFile)
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return s, fmt.Errorf("%s: %w", path, err)
		}
	}
	if v := strings.TrimSpace(getenv("WIREPOD_MODE")); v != "" {
		s.Mode = v
	}
	if v := strings.TrimSpace(getenv("WIREPOD_DORM_ORIGINS")); v != "" {
		s.DormOrigins = strings.Split(v, ",")
	}
	if v := strings.TrimSpace(getenv("WIREPOD_LAB_ROBOT")); v != "" {
		s.Robot = v
	}
	switch s.Mode {
	case "":
		s.Mode = ModeReal
	case ModeReal, ModeSimulator:
	default:
		return s, fmt.Errorf("lab mode %q must be %s or %s", s.Mode, ModeReal, ModeSimulator)
	}
	if len(s.DormOrigins) == 0 {
		s.DormOrigins = defaultDormOrigins
	}
	origins := make([]string, 0, len(s.DormOrigins))
	for _, o := range s.DormOrigins {
		o = strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/"))
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || o != u.Scheme+"://"+u.Host || strings.ContainsAny(o, "*;, '\"") {
			return s, fmt.Errorf("dorm origin %q must look like http://localhost:5173", o)
		}
		origins = append(origins, o)
	}
	s.DormOrigins = origins
	return s, nil
}
