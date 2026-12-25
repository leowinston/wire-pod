# voice

What happens between "the speech is text now" and "Vector does something". Everything here is off by default. Turn it on at `/voice.html`, or under `voice` in `apiConfig.json`.

| Setting | Meaning |
| --- | --- |
| `match_threshold` | 0 is off. Otherwise a built-in command has to cover this much of the sentence (0.7 is a good start). English only. |
| `commands` | Intent name to `keep`, `agent` or `off`. |
| `agent_enable` | Unmatched sentences go to the agent, using the AI provider in the Knowledge settings. |
| `agent_max_steps` | How often the agent may go back to the model for one request. 0 means 6. |
| `speaker` | Voice for AI replies. Empty means as before, `vector` is his own. |

Order: plugins, custom intents, exact command, best command above the limit, agent.

## match
Scores how much of a sentence a command covers. Filler words don't count, and neither do the words a command is expected to come with (a timer's length, a city, a name). Those lists are in `words.go`. If a good sentence scores too low, add its words there and the sentence to `match_test.go`.

## agent
Runs a request in steps. Abilities plug in through one interface:

```go
type Actions interface {
	List(ctx context.Context) []Action // name, description, JSON schema
	Run(ctx context.Context, name string, args json.RawMessage) (string, error)
}
```

Pass yours to `ttr.SetAgentActions`. Until something does, the agent can only talk. `ttr.AskAgent` runs a request from text alone, without a robot.

## speech
To add a voice, implement `speech.Voice` (text in, 16-bit mono PCM out) and call `speech.Register`. It then shows up in the settings.
