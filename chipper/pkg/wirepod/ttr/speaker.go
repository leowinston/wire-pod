package wirepod_ttr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/fforchino/vector-go-sdk/pkg/vector"
	"github.com/fforchino/vector-go-sdk/pkg/vectorpb"
	"github.com/kercre123/wire-pod/chipper/pkg/logger"
	"github.com/kercre123/wire-pod/chipper/pkg/vars"
	"github.com/kercre123/wire-pod/chipper/pkg/voice/speech"
	"github.com/sashabaranov/go-openai"
)

const (
	robotSampleRate = 16000
	openAIVoiceName = "openai"
)

func init() {
	speech.Register(openAIVoice{})
}

// replyVoice says which voice speaks AI replies, and whether the user picked it by name.
func replyVoice(cfg vars.APIConfig) (name string, chosen bool) {
	if cfg.Voice.Speaker != "" {
		return cfg.Voice.Speaker, true
	}
	if (cfg.STT.Language != "en-US" && cfg.Knowledge.Provider == "openai") || cfg.Knowledge.OpenAIVoiceWithEnglish {
		return openAIVoiceName, false
	}
	return speech.Vector, false
}

func sayWithVoice(robot *vector.Vector, name, input string) error {
	if strings.TrimSpace(input) == "" {
		return nil
	}
	voice, ok := speech.Get(name)
	if !ok {
		return fmt.Errorf("there is no voice called %q", name)
	}
	audio, err := voice.Synthesize(context.Background(), input)
	if err != nil {
		return err
	}
	chunks, err := robotChunks(audio)
	if err != nil {
		return err
	}
	return playChunks(robot, chunks)
}

// robotChunks turns audio into the 16 kHz, 1024-byte pieces the robot plays.
func robotChunks(audio speech.Audio) ([][]byte, error) {
	if len(audio.PCM) < 2 || audio.SampleRate <= 0 {
		return nil, errors.New("the voice returned no sound")
	}
	if audio.SampleRate == 24000 {
		// OpenAI's rate. Also filters and raises the volume.
		return downsample24kTo16k(audio.PCM), nil
	}
	return splitChunks(speech.Resample(audio, robotSampleRate).PCM), nil
}

func playChunks(robot *vector.Vector, audioChunks [][]byte) error {
	vclient, err := robot.Conn.ExternalAudioStreamPlayback(context.Background())
	if err != nil {
		return err
	}
	vclient.Send(&vectorpb.ExternalAudioStreamRequest{
		AudioRequestType: &vectorpb.ExternalAudioStreamRequest_AudioStreamPrepare{
			AudioStreamPrepare: &vectorpb.ExternalAudioStreamPrepare{
				AudioFrameRate: robotSampleRate,
				AudioVolume:    100,
			},
		},
	})
	//time.Sleep(time.Millisecond * 30)
	var chunksToDetermineLength []byte
	for _, chunk := range audioChunks {
		chunksToDetermineLength = append(chunksToDetermineLength, chunk...)
	}
	go func() {
		for _, chunk := range audioChunks {
			vclient.Send(&vectorpb.ExternalAudioStreamRequest{
				AudioRequestType: &vectorpb.ExternalAudioStreamRequest_AudioStreamChunk{
					AudioStreamChunk: &vectorpb.ExternalAudioStreamChunk{
						AudioChunkSizeBytes: 1024,
						AudioChunkSamples:   chunk,
					},
				},
			})
			time.Sleep(time.Millisecond * 25)
		}
		vclient.Send(&vectorpb.ExternalAudioStreamRequest{
			AudioRequestType: &vectorpb.ExternalAudioStreamRequest_AudioStreamComplete{
				AudioStreamComplete: &vectorpb.ExternalAudioStreamComplete{},
			},
		})
	}()
	time.Sleep(pcmLength(chunksToDetermineLength) + (time.Millisecond * 50))
	return nil
}

func pcmLength(data []byte) time.Duration {
	bytesPerSample := 2
	numSamples := len(data) / bytesPerSample
	duration := time.Duration(numSamples*1000/robotSampleRate) * time.Millisecond
	return duration
}

// openAIVoice uses the voice and key from the Knowledge settings.
type openAIVoice struct{}

func (openAIVoice) Name() string { return openAIVoiceName }

func (openAIVoice) Synthesize(ctx context.Context, text string) (speech.Audio, error) {
	cfg := vars.Config()
	if cfg.Voice.Speaker != "" && cfg.Knowledge.Provider != openAIVoiceName {
		// the key belongs to someone else, so don't send it to OpenAI
		return speech.Audio{}, errors.New("the OpenAI voice needs OpenAI as the AI provider")
	}
	oc := openai.NewClient(cfg.Knowledge.Key)
	resp, err := oc.CreateSpeech(ctx, openai.CreateSpeechRequest{
		Model:          openai.TTSModel1,
		Input:          text,
		Voice:          getOpenAIVoice(cfg.Knowledge.OpenAIVoice),
		ResponseFormat: openai.SpeechResponseFormatPcm,
	})
	if err != nil {
		logger.Println(err)
		return speech.Audio{}, err
	}
	defer resp.Close()
	pcm, err := io.ReadAll(resp)
	if err != nil {
		return speech.Audio{}, err
	}
	return speech.Audio{PCM: pcm, SampleRate: 24000}, nil
}
