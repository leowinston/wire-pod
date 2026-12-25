package webserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kercre123/wire-pod/chipper/pkg/vars"
)

func TestVoiceSettings(t *testing.T) {
	vars.ApiConfigPath = filepath.Join(t.TempDir(), "apiConfig.json")
	vars.IntentList = []vars.JsonIntent{{Name: "a"}, {Name: "b"}, {Name: "a"}}
	vars.UpdateConfig(func(c *vars.APIConfig) { c.STT.Language = "en-US"; c.Weather.Key = "keep me" })

	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/set_voice", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		apiHandler(w, r)
		return w
	}
	for _, bad := range []string{`{"match_threshold":1.5}`, `{"match_threshold":-1}`, `{"speaker":"nobody"}`,
		`{"commands":{"a":"explode"}}`, `{"agent_max_steps":999}`, `nope`} {
		if w := post(bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if v := vars.Config().Voice; v.MatchThreshold != 0 || v.Speaker != "" || v.Commands != nil {
		t.Errorf("a bad request changed the settings: %+v", v)
	}
	if w := post(`{"match_threshold":0.7,"agent_enable":true,"speaker":"openai","commands":{"a":"keep","b":"off"}}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}

	// what comes back is what a restart would read
	vars.UpdateConfig(func(c *vars.APIConfig) { *c = vars.APIConfig{} })
	vars.ReadConfig()
	w := httptest.NewRecorder()
	apiHandler(w, httptest.NewRequest(http.MethodGet, "/api/get_voice", nil))
	var got struct {
		Settings   vars.VoiceConfig
		Commands   []string
		Voices     []string
		CanScore   bool `json:"can_score"`
		AgentReady bool `json:"agent_ready"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	s := got.Settings
	if s.MatchThreshold != 0.7 || !s.AgentEnable || s.Speaker != "openai" || len(s.Commands) != 1 || s.Commands["b"] != "off" {
		t.Errorf("settings: %+v", s)
	}
	if len(got.Commands) != 2 || len(got.Voices) < 2 || got.AgentReady {
		t.Errorf("%+v", got)
	}
	if vars.Config().Weather.Key != "keep me" {
		t.Error("lost another setting")
	}
}
