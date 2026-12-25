# Vector lab

One place to shape a Vector: a simulated one first, a real one later. It is off by default, and then wire-pod works as it always has.

## Start with the simulated Vector

From the `chipper` folder, with Go installed:

```
go run ./cmd/simulator
```

Then open the page that draws him. He connects by himself, and http://localhost:8080/lab.html shows what is going on.

This needs no robot and no speech libraries. The full wire-pod does the same with `WIREPOD_MODE=simulator`.

To talk to him, open http://localhost:8080/voice.html, switch the agent on and give it an AI provider under Server Settings. A model on your own computer works too, as a custom provider. Then type to him on the page that draws him.

In simulator mode wire-pod listens on this computer only. It doesn't open the ports that robots use, and only the dorm page may be his body.

## Settings

Put these in `labSettings.json` beside `apiConfig.json`, or in the environment, which wins.

| File | Environment | Meaning |
| --- | --- | --- |
| `mode` | `WIREPOD_MODE` | `real` (the default) or `simulator` |
| `dorm_origins` | `WIREPOD_DORM_ORIGINS` | Pages that may be his body. `http://localhost:5173` and `http://127.0.0.1:5173` if left out |
| `robot` | `WIREPOD_LAB_ROBOT` | In real mode, the serial number of the robot to use the lab with. Left out, the lab is off |

wire-pod won't start with a mode it doesn't know, because guessing wrong could open it to other computers.

## The parts

- **Robot** (`robot.go`): what he can do, the same for every kind of Vector. `simbody` is the simulated body and `sdkbody` is a robot with the software he shipped with. Each says which commands work and where they fall short: a stock robot refuses deep sleep, for example. A robot whose own software can be changed gets a backend of its own later, and `Tunable` is where its settings come in.
- **Events** (`events.go`): one stream of everything that happens. Cube taps, moves and which side is up, touch, what he heard, the clock, and robots coming and going.
- **Actions** (`actions.go`): everything that can be done, with a name, a description and a JSON schema. The robot's commands are registered the same way as anything added later.
- **Rules** (`rules.go`): links from events to actions, kept in `labRules.json` and changeable while wire-pod runs.

A rule can look at which side of the cube is up, so one tap can mean different things:

```json
{
  "name": "Two taps while the cube lies on its side",
  "enabled": true,
  "on": "cube.tapped",
  "match": { "count": 2 },
  "while": { "cube.up_axis": ["+x", "-x"] },
  "do": [{ "action": "robot_sleep", "args": { "deep": true } }]
}
```

`doc.go` shows how to call actions, listen to events and add something new from Go. `http.go` lists the local API. The socket messages are in `simbody/simbody.go`.

## Keeping him safe

Speeds, distances and angles have limits that hold for every caller (`commands.go`). He does one movement at a time. A movement is stopped when it takes too long, when nobody waits for it any more, or when his connection drops. `robot_stop` ends movement and the rules that are under way.

The lab's API has no login, so it only answers the computer it runs on, in every mode.

## Not tried yet

The real robot's backend has only been tested against a stand-in for his SDK, never on a robot.
