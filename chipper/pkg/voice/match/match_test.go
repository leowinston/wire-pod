package match

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kercre123/wire-pod/chipper/pkg/vars"
)

const intentDir = "../../../intent-data"

func loadIntents(t *testing.T, file string) []vars.JsonIntent {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(intentDir, file))
	if err != nil {
		t.Fatal(err)
	}
	var intents []vars.JsonIntent
	if err := json.Unmarshal(data, &intents); err != nil {
		t.Fatal(err)
	}
	return intents
}

// beforeScoring is the matching loop ProcessTextAll had before this package, kept to compare against.
func beforeScoring(voiceText string, intents []vars.JsonIntent) string {
	voiceText = strings.ToLower(voiceText)
	for _, b := range intents {
		for _, c := range b.Keyphrases {
			if voiceText == strings.ToLower(c) {
				return b.Name
			}
		}
	}
	for _, b := range intents {
		for _, c := range b.Keyphrases {
			if strings.Contains(voiceText, strings.ToLower(c)) && !b.RequireExactMatch {
				return b.Name
			}
		}
	}
	return ""
}

var scored = Options{Threshold: RecommendedThreshold, Language: "en-US"}

const toAgent = ""

// before = what the old loop picks, after = what the recommended threshold picks
var sentences = []struct{ text, before, after string }{
	// sentences that only contain a loose word of a command
	{"turn the lights back on", "intent_imperative_backup", toAgent},
	{"dim the projector and also turn on the roku", "intent_imperative_praise", toAgent},
	{"is my roommate home", "intent_system_charger", toAgent},
	{"go to sleep until nine", "intent_system_sleep", toAgent},
	{"i'm home", "intent_system_charger", toAgent},
	{"lock the back door", "intent_imperative_backup", toAgent},
	{"what's a good movie", "intent_imperative_praise", toAgent},
	{"who won the game last night", "intent_greeting_goodnight", toAgent},
	{"what time is it in tokyo", "intent_clock_time", toAgent},
	{"turn the tv volume down", "intent_imperative_volumedown", toAgent},
	{"stop the music on the tv", "intent_global_stop_extend", toAgent},
	{"what can i do for you", "intent_greeting_hello", toAgent},
	{"remind me to call mom at home tonight", "intent_system_charger", toAgent},
	{"set a timer for the pizza", "intent_clock_settimer_extend", toAgent},
	// two requests in one sentence
	{"turn around and go home", "intent_system_charger", toAgent},
	{"dim the lights and go to sleep", "intent_system_sleep", toAgent},
	// nothing matched before either
	{"set an alarm for seven", "", toAgent},
	{"turn on the projector", "", toAgent},
	// the better command wins, not the earlier one
	{"start a two minute timer", "intent_explore_start", "intent_clock_settimer_extend"},
	// exact commands
	{"go to sleep", "intent_system_sleep", "intent_system_sleep"},
	{"good robot", "intent_imperative_praise", "intent_imperative_praise"},
	{"turn around", "intent_imperative_turnaround", "intent_imperative_turnaround"},
	{"back up", "intent_imperative_backup", "intent_imperative_backup"},
	{"no", "intent_imperative_negative", "intent_imperative_negative"},
	// ordinary ways to say a command
	{"hey vector could you please go to sleep now", "intent_system_sleep", "intent_system_sleep"},
	{"go home", "intent_system_charger", "intent_system_charger"},
	{"go back to your charger", "intent_system_charger", "intent_system_charger"},
	{"turn left", "intent_imperative_turnleft", "intent_imperative_turnleft"},
	{"look at me", "intent_imperative_lookatme", "intent_imperative_lookatme"},
	{"pick up your cube", "intent_play_pickupcube", "intent_play_pickupcube"},
	{"give me a fist bump", "intent_play_fistbump", "intent_play_fistbump"},
	{"how are you doing today", "intent_greeting_hello", "intent_greeting_hello"},
	{"good night vector", "intent_greeting_goodnight", "intent_greeting_goodnight"},
	{"stop dancing", "intent_imperative_quiet", "intent_imperative_quiet"},
	// commands that carry details
	{"set a timer for five minutes", "intent_clock_settimer_extend", "intent_clock_settimer_extend"},
	{"set a timer for 10 minutes", "intent_clock_settimer_extend", "intent_clock_settimer_extend"},
	{"set a timer for one hour and twenty five minutes", "intent_clock_settimer_extend", "intent_clock_settimer_extend"},
	{"my name is sam", "intent_names_username_extend", "intent_names_username_extend"},
	{"my name is mary jane watson", "intent_names_username_extend", "intent_names_username_extend"},
	{"what's the weather", "intent_weather_extend", "intent_weather_extend"},
	{"what's the weather in new york", "intent_weather_extend", "intent_weather_extend"},
	{"what's the weather like in salt lake city tomorrow", "intent_weather_extend", "intent_weather_extend"},
	{"change your eye color to purple", "intent_imperative_eyecolor", "intent_imperative_eyecolor"},
	{"set the volume to medium", "intent_imperative_volumelevel_extend", "intent_imperative_volumelevel_extend"},
	{"take a picture of the room", "intent_photo_take_extend", "intent_photo_take_extend"},
	{"record a message for sam", "intent_message_recordmessage_extend", "intent_message_recordmessage_extend"},
	// details don't swallow a second request
	{"what's the weather in boston and turn on the lamp", "intent_weather_extend", toAgent},
}

func matched(r Result) string {
	if r.Matched {
		return r.Intent
	}
	return ""
}

func TestSentences(t *testing.T) {
	intents := loadIntents(t, "en-US.json")
	for _, s := range sentences {
		if got := beforeScoring(s.text, intents); got != s.before {
			t.Errorf("%q: old loop picked %q, table says %q", s.text, got, s.before)
		}
		r := Decide(s.text, intents, scored)
		if matched(r) != s.after {
			t.Errorf("%q: got %+v, want %q", s.text, r, s.after)
		}
		t.Logf("| %s | %s | %s | %.2f |", s.text, s.before, matched(r), r.Score)
	}
}

func TestOffIsTheOldLoop(t *testing.T) {
	files, err := filepath.Glob(intentDir + "/*.json")
	if err != nil || len(files) == 0 {
		t.Fatal("no intent data", err)
	}
	checked := 0
	for _, path := range files {
		file := filepath.Base(path)
		lang := strings.TrimSuffix(file, ".json")
		intents := loadIntents(t, file)
		var texts []string
		for _, s := range sentences {
			texts = append(texts, s.text)
		}
		for _, in := range intents {
			for _, p := range in.Keyphrases {
				texts = append(texts, p, "x "+p, p+" y", strings.ToUpper(p)+".")
			}
		}
		for _, text := range texts {
			if got, want := matched(Decide(text, intents, Options{Language: lang})), beforeScoring(text, intents); got != want {
				t.Errorf("%s %q: got %q, want %q", lang, text, got, want)
			}
			checked++
		}
	}
	t.Logf("%d sentences in %d languages", checked, len(files))
}

func TestExactPhrasesAlwaysWin(t *testing.T) {
	intents := loadIntents(t, "en-US.json")
	strict := Options{Threshold: 1, Language: "en-US"}
	for _, in := range intents {
		for _, p := range in.Keyphrases {
			for _, text := range []string{p, strings.ToUpper(p)} {
				r := Decide(text, intents, strict)
				if !r.Matched || !r.Exact || r.Score != 1 || r.Intent != beforeScoring(text, intents) {
					t.Errorf("%q: %+v", text, r)
				}
			}
		}
	}
	if r := Decide("Go to sleep.", intents, strict); !r.Exact {
		t.Errorf("punctuation broke an exact phrase: %+v", r)
	}
}

func TestThresholdIsASetting(t *testing.T) {
	intents := loadIntents(t, "en-US.json")
	for _, c := range []struct {
		threshold float64
		want      bool
	}{{0.1, true}, {0.6, true}, {0.7, false}, {1, false}} {
		r := Decide("turn the tv volume down", intents, Options{Threshold: c.threshold, Language: "en-US"})
		if r.Matched != c.want {
			t.Errorf("threshold %v: %+v", c.threshold, r)
		}
	}
}

func TestOtherLanguagesKeepFirstMatch(t *testing.T) {
	intents := loadIntents(t, "de-DE.json")
	phrase := intents[0].Keyphrases[0]
	text := "irgendwas " + phrase + " noch etwas ganz anderes"
	r := Decide(text, intents, Options{Threshold: 1, Language: "de-DE"})
	if matched(r) != beforeScoring(text, intents) || !r.Matched {
		t.Errorf("%q: %+v", text, r)
	}
}

func TestCommandsCanBeKeptReplacedOrTurnedOff(t *testing.T) {
	intents := loadIntents(t, "en-US.json")
	for _, threshold := range []float64{0, RecommendedThreshold} {
		seen := map[string]bool{}
		for _, in := range intents {
			// the first phrase that really belongs to this command
			var phrase string
			for _, p := range in.Keyphrases {
				if beforeScoring(p, intents) == in.Name {
					phrase = p
					break
				}
			}
			if phrase == "" {
				t.Errorf("%s has no phrase of its own", in.Name)
				continue
			}
			seen[in.Name] = true
			with := func(mode string) Result {
				return Decide(phrase, intents, Options{Threshold: threshold, Language: "en-US", Commands: map[string]string{in.Name: mode}})
			}
			if r := with(vars.CommandKeep); matched(r) != in.Name {
				t.Errorf("keep %s: %+v", in.Name, r)
			}
			if r := with(vars.CommandAgent); r.Matched || !r.GivenToAgent || r.Intent != in.Name {
				t.Errorf("agent %s: %+v", in.Name, r)
			}
			if r := with(vars.CommandOff); r.Intent == in.Name {
				t.Errorf("off %s: %+v", in.Name, r)
			}
		}
		t.Logf("threshold %v: %d commands", threshold, len(seen))
	}
}

func TestOddInput(t *testing.T) {
	intents := loadIntents(t, "en-US.json")
	for _, text := range []string{"", " ", "...", "?!", "ü", "日本語", strings.Repeat("back ", 500)} {
		r := Decide(text, intents, scored)
		if r.Score < 0 || r.Score > 1 {
			t.Errorf("%q: %+v", text, r)
		}
	}
	Decide("anything", []vars.JsonIntent{{Name: "empty", Keyphrases: []string{"", "."}}}, scored)
}
