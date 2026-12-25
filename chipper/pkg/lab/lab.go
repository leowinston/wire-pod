package lab

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Lab is the four parts put together.
type Lab struct {
	Settings Settings
	Events   *Bus
	Actions  *Registry
	Rules    *Rules

	robot *robotAddon
}

var current atomic.Pointer[Lab]

// Current returns the running lab, or nil when the lab is off.
func Current() *Lab { return current.Load() }

// SetCurrent makes l the running lab.
func SetCurrent(l *Lab) { current.Store(l) }

// New puts a lab together around a robot. The rules are kept in dir.
func New(s Settings, robot Robot, dir string) (*Lab, error) {
	l := &Lab{Settings: s, Events: NewBus(200)}
	l.Actions = NewRegistry(l.Events)
	l.robot = newRobotAddon(robot, l.Events)
	l.robot.stopAll = l.Stop
	if err := l.Actions.Register(l.robot); err != nil {
		return nil, err
	}
	l.Events.state = l.robot.stateNow
	rules, err := openRules(filepath.Join(dir, RulesFile), l.Events, l.Actions)
	if err != nil {
		return nil, err
	}
	l.Rules = rules
	return l, nil
}

// Robot returns what is known about the robot now.
func (l *Lab) Robot() Status { return l.robot.status() }

// Stop ends the robot's movement and every rule that is under way.
func (l *Lab) Stop(ctx context.Context) error {
	l.Rules.stop(ctx)
	return l.robot.stop(ctx)
}

// Run runs the robot's connection, the clock and the rules until ctx ends.
func (l *Lab) Run(ctx context.Context) {
	go l.robot.robot.Run(ctx, l.robot)
	go l.clock(ctx)
	l.Rules.run(ctx)
}

func (l *Lab) clock(ctx context.Context) {
	for {
		now := time.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		l.Events.Publish(EventClockMinute, "lab", clockData(next))
	}
}

func clockData(t time.Time) map[string]any {
	return map[string]any{
		"time": t.Format("15:04"), "hour": t.Hour(), "minute": t.Minute(),
		"weekday": strings.ToLower(t.Weekday().String()),
	}
}
