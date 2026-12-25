package speech

import (
	"context"
	"encoding/binary"
	"math"
	"slices"
	"testing"
)

type fake string

func (f fake) Name() string                                      { return string(f) }
func (f fake) Synthesize(context.Context, string) (Audio, error) { return Audio{}, nil }

func TestRegistry(t *testing.T) {
	Register(fake("zed"))
	Register(fake("amy"))
	if got := Names(); !slices.Equal(got, []string{"vector", "amy", "zed"}) {
		t.Errorf("names: %v", got)
	}
	if _, ok := Get("amy"); !ok {
		t.Error("amy is missing")
	}
	if _, ok := Get("vector"); ok {
		t.Error("vector isn't a registered voice")
	}
	defer func() {
		if recover() == nil {
			t.Error("took over Vector's own name")
		}
	}()
	Register(fake("vector"))
}

func tone(rate int, hz float64) Audio {
	var pcm []byte
	for i := 0; i < rate; i++ {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(8000*math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))))
	}
	return Audio{PCM: pcm, SampleRate: rate}
}

func TestResampleKeepsLengthAndPitch(t *testing.T) {
	for _, rate := range []int{8000, 22050, 24000, 44100, 48000} {
		got := Resample(tone(rate, 440), 16000)
		if got.SampleRate != 16000 || len(got.PCM) != 32000 {
			t.Fatalf("%d: %d bytes at %d", rate, len(got.PCM), got.SampleRate)
		}
		crossings := 0
		for i := 2; i < len(got.PCM); i += 2 {
			a := int16(binary.LittleEndian.Uint16(got.PCM[i-2:]))
			b := int16(binary.LittleEndian.Uint16(got.PCM[i:]))
			if a < 0 && b >= 0 {
				crossings++
			}
		}
		if crossings < 438 || crossings > 441 {
			t.Errorf("%d: 440 Hz became %d Hz", rate, crossings)
		}
	}
	if got := Resample(Audio{SampleRate: 24000}, 16000); len(got.PCM) != 0 {
		t.Error("made sound out of nothing")
	}
}
