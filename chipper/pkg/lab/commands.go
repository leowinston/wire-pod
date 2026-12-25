package lab

import (
	"encoding/json"
	"errors"
	"time"
)

type command struct {
	description string
	parameters  json.RawMessage
	// moves is true when the body moves: one such command runs at a time
	moves   bool
	timeout time.Duration
	check   func(args json.RawMessage) error
}

// IsCommand reports whether name is a command that a Robot may be asked for.
func IsCommand(name string) bool {
	_, ok := commands[name]
	return ok
}

// commands is everything a Robot can be asked to do. The limits here are the
// safety limits: they hold for every backend and every caller.
var commands = map[string]command{
	"say": {
		description: "Say something out loud.",
		parameters: json.RawMessage(`{"type":"object","required":["text"],"properties":{
			"text":{"type":"string","maxLength":600}}}`),
	},
	"drive": {
		description: "Drive straight ahead, or backwards when mm is negative.",
		parameters: json.RawMessage(`{"type":"object","required":["mm"],"properties":{
			"mm":{"type":"number","minimum":-500,"maximum":500,"description":"distance in millimetres"},
			"mm_s":{"type":"number","minimum":20,"maximum":150,"description":"speed in millimetres a second, 60 if left out"}}}`),
		moves: true, timeout: 35 * time.Second,
	},
	"turn": {
		description: "Turn on the spot. Positive is to the left.",
		parameters: json.RawMessage(`{"type":"object","required":["deg"],"properties":{
			"deg":{"type":"number","minimum":-360,"maximum":360}}}`),
		moves: true, timeout: 20 * time.Second,
	},
	"go_to": {
		description: "Drive to the cube or to the charger, without docking.",
		parameters: json.RawMessage(`{"type":"object","required":["target"],"properties":{
			"target":{"type":"string","enum":["cube","dock"]}}}`),
		moves: true, timeout: 2 * time.Minute,
	},
	"dock":       {description: "Drive home onto the charger.", moves: true, timeout: 2 * time.Minute},
	"undock":     {description: "Drive off the charger.", moves: true, timeout: 30 * time.Second},
	"fetch_cube": {description: "Find the cube and bring it.", moves: true, timeout: 2 * time.Minute},
	"face": {
		description: "Show a mood with his eyes.",
		parameters: json.RawMessage(`{"type":"object","required":["mood"],"properties":{
			"mood":{"type":"string","enum":["calm","happy","sleep"]}}}`),
	},
	"lift": {
		description: "Raise or lower the lift.",
		parameters: json.RawMessage(`{"type":"object","required":["up"],"properties":{
			"up":{"type":"boolean"}}}`),
		moves: true, timeout: 10 * time.Second,
	},
	"head": {
		description: "Tilt the head. 0 looks straight ahead.",
		parameters: json.RawMessage(`{"type":"object","required":["deg"],"properties":{
			"deg":{"type":"number","minimum":-22,"maximum":45}}}`),
		moves: true, timeout: 10 * time.Second,
	},
	"cube_lights": {
		description: "Set the cube's four lights. #000000 is off.",
		parameters: json.RawMessage(`{"type":"object","required":["colors"],"properties":{
			"colors":{"type":"array","minItems":4,"maxItems":4,"items":{"type":"string","pattern":"^#[0-9a-fA-F]{6}$"}}}}`),
	},
	"sleep": {
		description: "Go to sleep. until is when to wake up, as an RFC 3339 time, or empty for no set time. " +
			"With deep, sound and touch don't wake him: only that time or the wake command does.",
		parameters: json.RawMessage(`{"type":"object","properties":{
			"until":{"type":"string","maxLength":40},
			"deep":{"type":"boolean"}}}`),
		moves: true, check: checkSleep,
	},
	"wake": {description: "Wake up."},
}

func checkSleep(args json.RawMessage) error {
	var in struct{ Until string }
	if err := json.Unmarshal(args, &in); err != nil {
		return err
	}
	if in.Until == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, in.Until)
	if err != nil {
		return errors.New("until must look like 2030-01-31T07:00:00-05:00")
	}
	if !t.After(time.Now()) {
		return errors.New("until has already passed")
	}
	return nil
}
