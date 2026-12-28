package speakers

import (
	"context"
	"encoding/base64"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dharmab/skyeye/pkg/pcm"
	"github.com/dharmab/skyeye/pkg/synthesizer/voices"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tone returns S16LE audio of a 440 Hz sine wave in OpenAI's sample rate.
func tone(duration time.Duration) []byte {
	samples := make([]float32, int(duration.Seconds()*openAISampleRate))
	for i := range samples {
		samples[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/openAISampleRate))
	}
	return pcm.F32toS16LEBytes(samples)
}

// fakeOpenAI is a server that handles each speech request with a function.
type fakeOpenAI struct {
	t        *testing.T
	conn     *websocket.Conn
	requests chan string
}

func (f *fakeOpenAI) send(event map[string]any) {
	// The client may have hung up, which some tests do on purpose.
	_ = f.conn.WriteJSON(event)
}

func (f *fakeOpenAI) sendAudio(audio []byte) {
	f.send(map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(audio)})
}

func (f *fakeOpenAI) done(status string) {
	f.send(map[string]any{"type": "response.done", "response": map[string]any{"status": status}})
}

// startSpeaker runs a speaker which is connected to a fake server. handle is called for each speech request, with the
// number of earlier requests.
func startSpeaker(t *testing.T, handle func(f *fakeOpenAI, n int)) (*OpenAISpeaker, <-chan string) {
	t.Helper()
	requests := make(chan string, 16)
	turn := make(chan int, 1)
	turn <- 0
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer key", r.Header.Get("Authorization"))
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		f := &fakeOpenAI{t: t, conn: conn, requests: requests}
		for {
			var event struct {
				Type     string `json:"type"`
				Response struct {
					Input []struct {
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"input"`
				} `json:"response"`
			}
			if err := conn.ReadJSON(&event); err != nil {
				return
			}
			switch event.Type {
			case "session.update":
				f.send(map[string]any{"type": "session.updated"})
			case "response.create":
				requests <- event.Response.Input[0].Content[0].Text
				n := <-turn
				turn <- n + 1
				handle(f, n)
			}
		}
	}))
	t.Cleanup(server.Close)

	speaker := NewOpenAISpeaker("key", voices.FeminineVoice, "", 1, time.Second)
	speaker.url = "ws" + strings.TrimPrefix(server.URL, "http")
	speaker.stallTimeout = 300 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		speaker.Run(ctx)
		close(stopped)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("speaker did not stop")
		}
	})
	return speaker, requests
}

func collect(stream *AudioStream) []float32 {
	var audio []float32
	for chunk := range stream.Chunks() {
		audio = append(audio, chunk...)
	}
	return audio
}

func TestNewOpenAISpeakerSettings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		voice         voices.Voice
		openAIVoice   string
		playbackSpeed float64
		expectedVoice string
		expectedSpeed float64
	}{
		{"feminine", voices.FeminineVoice, "", 1, "marin", 1},
		{"masculine", voices.MasculineVoice, "", 1, "cedar", 1},
		{"named voice", voices.FeminineVoice, "sage", 1, "sage", 1},
		{"slower", voices.FeminineVoice, "", 2, "marin", 0.5},
		{"too slow", voices.FeminineVoice, "", 100, "marin", openAIMinSpeed},
		{"too fast", voices.FeminineVoice, "", 0.1, "marin", openAIMaxSpeed},
		{"zero", voices.FeminineVoice, "", 0, "marin", openAIMaxSpeed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			speaker := NewOpenAISpeaker("", test.voice, test.openAIVoice, test.playbackSpeed, time.Second)
			assert.Equal(t, test.expectedVoice, speaker.voice)
			assert.InDelta(t, test.expectedSpeed, speaker.speed, 0.001)
		})
	}
}

func TestOpenAISpeakerResamplesPiecesLikeWholeSpeech(t *testing.T) {
	t.Parallel()
	source := tone(2 * time.Second)
	speaker, requests := startSpeaker(t, func(f *fakeOpenAI, n int) {
		size := len(source)
		if n == 1 {
			// An odd size also splits samples.
			size = 1777
		}
		for i := 0; i < len(source); i += size {
			f.sendAudio(source[i:min(i+size, len(source))])
		}
		f.done("completed")
	})

	whole, err := speaker.SayContext(t.Context(), "one")
	require.NoError(t, err)
	assert.Equal(t, "<say>one</say>", <-requests)
	pieces, err := speaker.SayContext(t.Context(), "2")
	require.NoError(t, err)
	assert.Equal(t, "<say>two</say>", <-requests)

	assert.InDelta(t, 2*speakerSampleRate.Hertz(), len(whole), 16)
	require.Len(t, pieces, len(whole))
	for i := range whole {
		require.InDelta(t, whole[i], pieces[i], 0.01, "sample %d", i)
	}
	// Compare the middle to the expected tone, to detect missing or repeated samples.
	for i := 1000; i < len(whole)-1000; i++ {
		expected := 0.5 * math.Sin(2*math.Pi*440*float64(i)/speakerSampleRate.Hertz())
		require.InDelta(t, expected, whole[i], 0.02, "sample %d", i)
	}
}

func TestOpenAISpeakerStreamsBeforeSpeechIsComplete(t *testing.T) {
	t.Parallel()
	finish := make(chan struct{})
	speaker, _ := startSpeaker(t, func(f *fakeOpenAI, _ int) {
		f.sendAudio(tone(500 * time.Millisecond))
		<-finish
		f.sendAudio(tone(500 * time.Millisecond))
		f.done("completed")
	})

	stream, err := speaker.SayStream(t.Context(), "text")
	require.NoError(t, err)
	assert.NotEmpty(t, <-stream.Chunks())
	close(finish)
	collect(stream)
	assert.NoError(t, stream.Err())
}

func TestOpenAISpeakerSpeechShorterThanPrebuffer(t *testing.T) {
	t.Parallel()
	speaker, _ := startSpeaker(t, func(f *fakeOpenAI, _ int) {
		f.sendAudio(tone(openAIPrebuffer / 2))
		f.done("completed")
	})
	audio, err := speaker.SayContext(t.Context(), "text")
	require.NoError(t, err)
	assert.InDelta(t, openAIPrebuffer.Seconds()/2*speakerSampleRate.Hertz(), len(audio), 16)
}

// TestOpenAISpeakerRecovers checks that a failed speech reports an error, and that the next speech works.
func TestOpenAISpeakerRecovers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// fail is how the server handles the first speech.
		fail func(*fakeOpenAI)
		// starts is true if the speech is cut off after it started.
		starts   bool
		expected error
	}{
		{"no audio in time", func(*fakeOpenAI) {}, false, errOpenAIFirstAudioTimeout},
		{"completed without audio", func(f *fakeOpenAI) { f.done("completed") }, false, errOpenAINoAudio},
		{"failed", func(f *fakeOpenAI) { f.done("failed") }, false, nil},
		{"error event", func(f *fakeOpenAI) {
			f.send(map[string]any{"type": "error", "error": map[string]any{"code": "rate_limit", "message": "slow down"}})
		}, false, nil},
		{"connection lost", func(f *fakeOpenAI) { f.conn.Close() }, false, nil},
		{"cut off by stall", func(f *fakeOpenAI) { f.sendAudio(tone(time.Second)) }, true, errOpenAIStalled},
		{"cut off by lost connection", func(f *fakeOpenAI) {
			f.sendAudio(tone(time.Second))
			f.conn.Close()
		}, true, nil},
		{"cut off by failure", func(f *fakeOpenAI) {
			f.sendAudio(tone(time.Second))
			f.done("incomplete")
		}, true, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			speaker, _ := startSpeaker(t, func(f *fakeOpenAI, n int) {
				if n == 0 {
					test.fail(f)
					return
				}
				f.sendAudio(tone(time.Second))
				f.done("completed")
			})

			stream, err := speaker.SayStream(t.Context(), "text")
			if test.starts {
				require.NoError(t, err)
				assert.NotEmpty(t, collect(stream))
				err = stream.Err()
			}
			require.Error(t, err)
			if test.expected != nil {
				require.ErrorIs(t, err, test.expected)
			}

			require.Eventually(t, func() bool {
				_, err := speaker.SayContext(t.Context(), "text")
				return err == nil
			}, 10*time.Second, 10*time.Millisecond)
		})
	}
}

func TestOpenAISpeakerWithoutConnection(t *testing.T) {
	t.Parallel()
	speaker := NewOpenAISpeaker("key", voices.FeminineVoice, "", 1, 50*time.Millisecond)
	_, err := speaker.SayContext(t.Context(), "text")
	require.ErrorIs(t, err, errOpenAIFirstAudioTimeout)
}

func TestOpenAISpeakerStopsWhenContextIsCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	speaker, _ := startSpeaker(t, func(*fakeOpenAI, int) { cancel() })
	speaker.firstAudioTimeout = time.Minute
	_, err := speaker.SayContext(ctx, "text")
	require.ErrorIs(t, err, context.Canceled)
}
