// Package lab lets one wire-pod shape one Vector: a simulated one first, a real
// one later, through the same four parts.
//
//   - Robot: what the robot can do. One interface, several backends (robot.go).
//   - Bus: everything that happens, as one stream of events (events.go).
//   - Registry: named actions that anything can call (actions.go).
//   - Rules: saved links from events to actions (rules.go).
//
// The lab is off unless it is switched on, and then wire-pod behaves as it
// always has. See settings.go for the switch and labstart for the wiring.
//
// # Calling actions, for example from an AI agent
//
// Current returns the running lab, or nil when the lab is off.
//
//	l := lab.Current()
//	if l == nil {
//		return // carry on as wire-pod does today
//	}
//	for _, a := range l.Actions.List() {
//		// a.Name, a.Description and a.Parameters (a JSON schema) are already
//		// in the shape that tool-calling APIs want.
//	}
//	msg, err := l.Actions.Run(ctx, "robot_say", json.RawMessage(`{"text":"Hi"}`))
//
// Run checks the arguments against the schema first, so arguments a model made
// up are refused with a message that can go straight back to the model. List
// holds only what works right now: a robot that isn't connected has no actions
// besides robot_stop. Cancel ctx to give up; a robot that is moving is stopped.
//
// # Hearing events
//
//	events, cancel := l.Events.Subscribe(64)
//	defer cancel()
//	for e := range events {
//		if e.Name == "heard" {
//			text, _ := e.Data["text"].(string)
//		}
//	}
//
// # Adding something new
//
// Anything that can do things implements Addon and is registered once:
//
//	err := l.Actions.Register(myAddon)
//
// Its actions then show up for rules, for the agent and on the lab page. An
// add-on that notices things publishes them with l.Events.Publish.
package lab
