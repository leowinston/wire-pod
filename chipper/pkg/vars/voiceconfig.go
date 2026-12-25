package vars

// What to do when a built-in voice command is the one that matched.
const (
	// run the built-in command (same as having no entry)
	CommandKeep = "keep"
	// hand the sentence to the agent instead
	CommandAgent = "agent"
	// never match this command
	CommandOff = "off"
)

// VoiceConfig holds the settings for what happens after speech has been turned into text.
// The zero value leaves everything as it was before these settings existed.
type VoiceConfig struct {
	// 0 = off: the first command with a phrase anywhere in the sentence wins.
	// Above 0 (up to 1): a command must cover at least this much of the sentence,
	// otherwise the sentence counts as unmatched. Exact phrases always match.
	MatchThreshold float64 `json:"match_threshold,omitempty"`
	// intent name -> CommandKeep, CommandAgent or CommandOff. Replace the map, don't edit it in place.
	Commands map[string]string `json:"commands,omitempty"`
	// send unmatched sentences to the agent, using the provider in Knowledge
	AgentEnable bool `json:"agent_enable,omitempty"`
	// how many times the agent may go back to the model for one request, 0 = default
	AgentMaxSteps int `json:"agent_max_steps,omitempty"`
	// voice for AI replies. "" = decide from the Knowledge settings, as before
	Speaker string `json:"speaker,omitempty"`
}
