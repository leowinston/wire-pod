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
Runs a request in steps. What it can do is whatever the [lab](../lab/README.md) offers at that moment, looked up for every request, so an add-on registered there needs nothing here. The lab checks the arguments and keeps its own limits, and the agent is told when it refuses. With the lab off, the agent can only talk. `ttr/lab.go` is the link between the two.

- A new sentence ends the request before it, and the movement that went with it.
- With several robots, only the lab's own robot gets the `robot_` actions.
- After he goes to sleep, he doesn't speak, because that would wake him.

In simulator mode the agent gets every sentence he hears, because the built-in commands are carried out by a real robot's own software. A rule about those exact words goes first. When a request fails he says so, and the reason is in the window wire-pod runs in and under Live events on the lab page. The match limit, the voices and `commands` do nothing there. `ttr.AskAgent` runs a request from text alone.

## speech
To add a voice, implement `speech.Voice` (text in, 16-bit mono PCM out) and call `speech.Register`. It then shows up in the settings.
