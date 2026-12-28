package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dharmab/skyeye/pkg/composer"
	"github.com/dharmab/skyeye/pkg/synthesizer/speakers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errTest = errors.New("test error")

// fakeSpeaker says a chunk of audio with the given value.
type fakeSpeaker struct {
	value float32
	err   error
	calls int
}

func (s *fakeSpeaker) Say(text string) ([]float32, error) {
	return s.SayContext(context.Background(), text)
}

func (s *fakeSpeaker) SayContext(context.Context, string) ([]float32, error) {
	s.calls++
	return []float32{s.value}, s.err
}

// fakeStreamingSpeaker says two chunks, and then ends with streamErr.
type fakeStreamingSpeaker struct {
	fakeSpeaker
	streamErr error
}

func (s *fakeStreamingSpeaker) SayStream(context.Context, string) (*speakers.AudioStream, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	stream := speakers.NewAudioStream()
	stream.Write([]float32{s.value})
	stream.Write([]float32{s.value})
	stream.Close(s.streamErr)
	return stream, nil
}

// runSynthesis synthesizes one message and returns the audio of each published speech.
func runSynthesis(t *testing.T, a *Application) (speeches [][]float32, streamed []bool) {
	t.Helper()
	out := make(chan Message[speech], 4)
	a.synthesizeMessage(t.Context(), t.Context(), composer.NaturalLanguageResponse{Speech: "text"}, out)
	close(out)
	for message := range out {
		audio := []float32(message.Data.audio)
		if message.Data.stream != nil {
			for chunk := range message.Data.stream {
				audio = append(audio, chunk...)
			}
		}
		speeches = append(speeches, audio)
		streamed = append(streamed, message.Data.stream != nil)
	}
	return speeches, streamed
}

func TestSynthesizeMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		speaker   speakers.Speaker
		backup    speakers.Speaker
		streaming bool
		expected  [][]float32
		streamed  []bool
	}{
		{"local speaker", &fakeSpeaker{value: 0.5}, nil, true, [][]float32{{0.25}}, []bool{false}},
		{"streaming", &fakeStreamingSpeaker{value: 0.5}, nil, true, [][]float32{{0.25, 0.25}}, []bool{true}},
		{"streaming disabled", &fakeStreamingSpeaker{value: 0.5}, nil, false, [][]float32{{0.25}}, []bool{false}},
		{"failure without backup", &fakeSpeaker{err: errTest}, nil, true, nil, nil},
		{"failure before start", &fakeStreamingSpeaker{err: errTest}, &fakeSpeaker{value: 1}, true, [][]float32{{0.5}}, []bool{false}},
		{"failure without streaming", &fakeStreamingSpeaker{err: errTest}, &fakeSpeaker{value: 1}, false, [][]float32{{0.5}}, []bool{false}},
		{"cut off", &fakeStreamingSpeaker{value: 0.5, streamErr: errTest}, &fakeSpeaker{value: 1}, true, [][]float32{{0.25, 0.25}, {0.5}}, []bool{true, false}},
		{"backup fails too", &fakeSpeaker{err: errTest}, &fakeSpeaker{err: errTest}, true, nil, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a := &Application{speaker: test.speaker, backupSpeaker: test.backup, enableSpeechStreaming: test.streaming, volume: 0.5}
			speeches, streamed := runSynthesis(t, a)
			assert.Equal(t, test.expected, speeches)
			assert.Equal(t, test.streamed, streamed)
		})
	}
}

func TestSynthesizeMessageRetriesOnce(t *testing.T) {
	t.Parallel()
	speaker := &fakeSpeaker{err: errTest}
	a := &Application{speaker: speaker, backupSpeaker: speaker, volume: 1}
	speeches, _ := runSynthesis(t, a)
	assert.Empty(t, speeches)
	assert.Equal(t, 2, speaker.calls)
}

func TestSynthesizeMessageDoesNotBlockWhenStopping(t *testing.T) {
	t.Parallel()
	processCtx, cancel := context.WithCancel(t.Context())
	cancel()
	a := &Application{speaker: &fakeStreamingSpeaker{value: 1}, enableSpeechStreaming: true, volume: 1}
	done := make(chan struct{})
	go func() {
		a.synthesizeMessage(processCtx, t.Context(), composer.NaturalLanguageResponse{Speech: "text"}, make(chan Message[speech]))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		require.Fail(t, "synthesis did not stop")
	}
}
