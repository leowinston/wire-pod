// Package speech holds the voices that can speak AI replies in place of Vector's own.
//
// To add one, implement Voice and call Register from an init function. It then shows up
// in the settings. Playing the sound on the robot is not a voice's job.
package speech

import (
	"context"
	"encoding/binary"
	"slices"
	"sync"
)

// Vector is the setting for his own voice, which the robot makes itself.
const Vector = "vector"

// Audio is signed 16-bit little-endian mono PCM.
type Audio struct {
	PCM        []byte
	SampleRate int
}

type Voice interface {
	// Name is what the setting stores. Must be unique and not "vector".
	Name() string
	Synthesize(ctx context.Context, text string) (Audio, error)
}

var (
	mu     sync.RWMutex
	voices = map[string]Voice{}
)

func Register(v Voice) {
	mu.Lock()
	defer mu.Unlock()
	if v.Name() == "" || v.Name() == Vector {
		panic("speech: a voice can't be named \"" + v.Name() + "\"")
	}
	voices[v.Name()] = v
}

func Get(name string) (Voice, bool) {
	mu.RLock()
	defer mu.RUnlock()
	v, ok := voices[name]
	return v, ok
}

// Names lists every voice that can be chosen, Vector's own first.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := []string{}
	for name := range voices {
		names = append(names, name)
	}
	slices.Sort(names)
	return append([]string{Vector}, names...)
}

// Resample converts audio to another sample rate by linear interpolation.
func Resample(a Audio, rate int) Audio {
	n := len(a.PCM) / 2
	if n == 0 || rate <= 0 || a.SampleRate <= 0 || a.SampleRate == rate {
		return a
	}
	sample := func(i int) float64 {
		i = min(i, n-1)
		return float64(int16(binary.LittleEndian.Uint16(a.PCM[i*2:])))
	}
	out := make([]byte, 0, (n*rate/a.SampleRate+1)*2)
	for i := 0; i < n*rate/a.SampleRate; i++ {
		at := float64(i) * float64(a.SampleRate) / float64(rate)
		left := int(at)
		frac := at - float64(left)
		value := sample(left)*(1-frac) + sample(left+1)*frac
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(value)))
	}
	return Audio{PCM: out, SampleRate: rate}
}
