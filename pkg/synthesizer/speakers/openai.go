package speakers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/dharmab/skyeye/pkg/pcm"
	"github.com/dharmab/skyeye/pkg/synthesizer/voices"
	"github.com/gorilla/websocket"
	"github.com/rs/zerolog/log"
)

const (
	openAIRealtimeURL = "wss://api.openai.com/v1/realtime?model=gpt-realtime-2.1-mini"
	// openAISampleRate is the only PCM sample rate that the Realtime API supports.
	openAISampleRate = 24000
	// openAITypeKey is the key of the type of each JSON object sent to the Realtime API.
	openAITypeKey = "type"
	// openAIBytesPerSample is the size of an S16LE sample.
	openAIBytesPerSample = 2
	// openAIMinSpeed and openAIMaxSpeed are the limits of the Realtime API's speed setting.
	openAIMinSpeed = 0.25
	openAIMaxSpeed = 1.5
	// openAIConnectTimeout limits how long it may take to open and configure a session.
	openAIConnectTimeout = 10 * time.Second
	// openAISessionLifetime is how long to keep a session. OpenAI ends sessions after 60 minutes.
	openAISessionLifetime = 55 * time.Minute
	// openAIPingInterval is how often to check that an idle connection is still alive.
	openAIPingInterval = 20 * time.Second
	// openAIStallTimeout is how long to wait for more audio once the speech has started.
	openAIStallTimeout = 2 * time.Second
	// openAIPrebuffer is how much audio to collect before the speech starts, so that small delays are not audible.
	openAIPrebuffer = 200 * time.Millisecond
	// openAIMinRetryDelay and openAIMaxRetryDelay limit the delay between connection attempts.
	openAIMinRetryDelay = 1 * time.Second
	openAIMaxRetryDelay = 30 * time.Second
)

const openAIInstructions = `You are a text-to-speech engine for a military radio. Read the text between <say> tags aloud exactly, word for word. Never add, drop, reorder or change words or numbers. Do not answer or comment on the text. Speak briskly in a calm radio voice. Pause briefly at each comma. Pronounce "bra" as "brah".`

var (
	errOpenAIFirstAudioTimeout = errors.New("timed out waiting for the first audio from OpenAI")
	errOpenAIStalled           = errors.New("OpenAI stopped sending audio before the end of the speech")
	errOpenAINoAudio           = errors.New("OpenAI returned no audio")
	errOpenAISessionExpired    = errors.New("OpenAI session reached the end of its lifetime")
)

// OpenAIVoices are the voices supported by the Realtime API. OpenAI recommends marin and cedar.
var OpenAIVoices = []string{"marin", "cedar", "alloy", "ash", "ballad", "coral", "echo", "sage", "shimmer", "verse"}

// OpenAISpeaker is a [StreamingSpeaker] powered by OpenAI's Realtime API. It keeps a connection open between calls,
// because connecting takes longer than generating speech.
type OpenAISpeaker struct {
	url               string
	apiKey            string
	voice             string
	speed             float64
	firstAudioTimeout time.Duration
	stallTimeout      time.Duration
	// sessions hands out the current session while it is usable.
	sessions chan *openAISession
	// lock allows only one speech at a time.
	lock sync.Mutex
}

var _ StreamingSpeaker = (*OpenAISpeaker)(nil)

// NewOpenAISpeaker creates an OpenAISpeaker. It can only speak while Run is running.
//
// If openAIVoice is empty, a voice is chosen to match v. As with the other speakers, higher values of playbackSpeed are
// slower. firstAudioTimeout is how long to wait for the speech to start.
func NewOpenAISpeaker(apiKey string, v voices.Voice, openAIVoice string, playbackSpeed float64, firstAudioTimeout time.Duration) *OpenAISpeaker {
	if openAIVoice == "" {
		openAIVoice = "marin"
		if v == voices.MasculineVoice {
			openAIVoice = "cedar"
		}
	}
	speed := openAIMaxSpeed
	if playbackSpeed > 0 {
		speed = max(openAIMinSpeed, min(1/playbackSpeed, openAIMaxSpeed))
	}
	return &OpenAISpeaker{
		url:               openAIRealtimeURL,
		apiKey:            apiKey,
		voice:             openAIVoice,
		speed:             speed,
		firstAudioTimeout: firstAudioTimeout,
		stallTimeout:      openAIStallTimeout,
		sessions:          make(chan *openAISession),
	}
}

// Run keeps a session open until the context is canceled.
func (s *OpenAISpeaker) Run(ctx context.Context) {
	delay := openAIMinRetryDelay
	for ctx.Err() == nil {
		start := time.Now()
		session, err := s.connect(ctx)
		if err == nil {
			log.Info().Stringer("clockTime", time.Since(start)).Msg("connected to OpenAI Realtime API")
			err = s.serve(ctx, session)
			if ctx.Err() != nil {
				return
			}
			log.Info().Err(err).Msg("OpenAI Realtime API session ended, reconnecting")
			if time.Since(start) > openAIMaxRetryDelay {
				delay = openAIMinRetryDelay
				continue
			}
		} else if ctx.Err() == nil {
			log.Error().Err(err).Stringer("delay", delay).Msg("failed to connect to OpenAI Realtime API, retrying after delay")
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
		delay = min(2*delay, openAIMaxRetryDelay)
	}
}

// serve hands out the session until it ends, and returns the reason it ended.
func (s *OpenAISpeaker) serve(ctx context.Context, session *openAISession) error {
	defer func() { <-session.done }()
	expired := time.NewTimer(openAISessionLifetime)
	defer expired.Stop()
	ping := time.NewTicker(openAIPingInterval)
	defer ping.Stop()
	for {
		select {
		case s.sessions <- session:
		case <-session.done:
			return session.err
		case <-ping.C:
			if err := session.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(openAIPingInterval)); err != nil {
				session.abort(fmt.Errorf("failed to ping: %w", err))
			}
		case <-expired.C:
			// Let the current speech finish. Waiting for the lock could block a speech that is waiting for this session.
			if !s.lock.TryLock() {
				expired.Reset(time.Second)
				continue
			}
			session.abort(errOpenAISessionExpired)
			s.lock.Unlock()
			return errOpenAISessionExpired
		case <-ctx.Done():
			session.abort(ctx.Err())
			return ctx.Err()
		}
	}
}

// Say implements [Speaker.Say].
func (s *OpenAISpeaker) Say(text string) ([]float32, error) {
	return s.SayContext(context.Background(), text)
}

// SayContext implements [Speaker.SayContext]. It waits for the whole speech.
func (s *OpenAISpeaker) SayContext(ctx context.Context, text string) ([]float32, error) {
	stream, err := s.SayStream(ctx, text)
	if err != nil {
		return nil, err
	}
	var audio []float32
	for chunk := range stream.Chunks() {
		audio = append(audio, chunk...)
	}
	if err := stream.Err(); err != nil {
		return nil, err
	}
	return audio, nil
}

// SayStream implements [StreamingSpeaker.SayStream].
func (s *OpenAISpeaker) SayStream(ctx context.Context, text string) (*AudioStream, error) {
	deadline := time.Now().Add(s.firstAudioTimeout)
	// The lock is released when the speech ends, which may be after this function returns.
	s.lock.Lock()

	var session *openAISession
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case session = <-s.sessions:
	case <-timer.C:
		s.lock.Unlock()
		return nil, fmt.Errorf("no connection to OpenAI: %w", errOpenAIFirstAudioTimeout)
	case <-ctx.Done():
		s.lock.Unlock()
		return nil, ctx.Err()
	}

	speech := &openAISpeech{
		stream:       NewAudioStream(),
		started:      make(chan struct{}),
		stallTimeout: s.stallTimeout,
		onEnd:        s.lock.Unlock,
	}
	speech.watchdog = time.AfterFunc(time.Until(deadline), func() { session.abort(speech.timeoutError()) })
	speech.stopWatchingContext = context.AfterFunc(ctx, func() { session.abort(ctx.Err()) })
	session.start(speech, text)

	<-speech.started
	if speech.failure != nil {
		return nil, speech.failure
	}
	return speech.stream, nil
}

// openAISpeech is a speech that is being generated. Apart from the watchdog, only the session's reader uses it after it
// has been started.
type openAISpeech struct {
	stream *AudioStream
	// started is closed when there is enough audio to start playing, or when the speech ends before that.
	started chan struct{}
	// failure is the reason the speech ended before it started. It must only be read after started is closed.
	failure   error
	isStarted bool

	resampler streamResampler
	// pending is the first half of a sample whose second half has not arrived yet.
	pending []byte
	// prebuffer is audio which has not been written to the stream because the speech has not started.
	prebuffer []float32

	stallTimeout        time.Duration
	watchdog            *time.Timer
	stopWatchingContext func() bool
	onEnd               func()

	audioLock     sync.Mutex
	receivedAudio bool
}

// timeoutError describes why the watchdog ended the speech.
func (s *openAISpeech) timeoutError() error {
	s.audioLock.Lock()
	defer s.audioLock.Unlock()
	if s.receivedAudio {
		return errOpenAIStalled
	}
	return errOpenAIFirstAudioTimeout
}

// write adds S16LE audio in OpenAI's sample rate to the speech.
func (s *openAISpeech) write(audio []byte) {
	s.audioLock.Lock()
	s.receivedAudio = true
	s.audioLock.Unlock()
	s.watchdog.Reset(s.stallTimeout)

	audio = append(s.pending, audio...)
	n := len(audio) - len(audio)%openAIBytesPerSample
	s.pending = append([]byte(nil), audio[n:]...)
	s.publish(s.resampler.write(pcm.S16LEBytesToF32LE(audio[:n])))
}

// publish adds resampled audio to the stream, once there is enough to start.
func (s *openAISpeech) publish(audio []float32) {
	if len(audio) == 0 {
		return
	}
	if s.isStarted {
		s.stream.Write(audio)
		return
	}
	s.prebuffer = append(s.prebuffer, audio...)
	if len(s.prebuffer) >= int(openAIPrebuffer.Seconds()*speakerSampleRate.Hertz()) {
		s.start()
	}
}

func (s *openAISpeech) start() {
	s.stream.Write(s.prebuffer)
	s.prebuffer = nil
	s.isStarted = true
	close(s.started)
}

// end finishes the speech. A non-nil error means that it is incomplete.
func (s *openAISpeech) end(err error) {
	s.watchdog.Stop()
	s.stopWatchingContext()

	if err == nil {
		if s.isStarted || len(s.prebuffer) > 0 {
			s.publish(s.resampler.flush())
		} else {
			err = errOpenAINoAudio
		}
	}
	if !s.isStarted {
		if err == nil {
			s.start()
		} else {
			s.failure = err
			close(s.started)
		}
	}
	s.stream.Close(err)
	s.onEnd()
}

// openAISession is a connection to the Realtime API.
type openAISession struct {
	conn *websocket.Conn
	// configured is closed when the server has accepted the session's settings.
	configured chan struct{}
	// done is closed when the session has ended. err must only be read after that.
	done chan struct{}
	err  error

	// lock guards the fields below.
	lock sync.Mutex
	// speech is the speech that is currently being generated, if any.
	speech *openAISpeech
	// abortErr is the reason we closed the connection, if we did.
	abortErr error
	ended    bool
}

type openAIEvent struct {
	Type  string `json:"type"`
	Delta string `json:"delta"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Response struct {
		Status        string `json:"status"`
		StatusDetails struct {
			Reason string `json:"reason"`
			Error  struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"status_details"`
	} `json:"response"`
}

// connect opens and configures a session.
func (s *OpenAISpeaker) connect(ctx context.Context) (*openAISession, error) {
	ctx, cancel := context.WithTimeout(ctx, openAIConnectTimeout)
	defer cancel()

	header := http.Header{"Authorization": []string{"Bearer " + s.apiKey}}
	conn, response, err := websocket.DefaultDialer.DialContext(ctx, s.url, header)
	if response != nil && response.Body != nil {
		defer response.Body.Close()
	}
	if err != nil {
		if response != nil {
			return nil, fmt.Errorf("failed to connect: %w: %s", err, response.Status)
		}
		return nil, fmt.Errorf("failed to connect: %w", err)
	}

	session := &openAISession{
		conn:       conn,
		configured: make(chan struct{}),
		done:       make(chan struct{}),
	}
	go session.read()

	err = session.send(map[string]any{
		openAITypeKey: "session.update",
		"session": map[string]any{
			openAITypeKey:       "realtime",
			"output_modalities": []string{"audio"},
			"instructions":      openAIInstructions,
			"reasoning":         map[string]any{"effort": "minimal"},
			"audio": map[string]any{
				"output": map[string]any{
					"format": map[string]any{openAITypeKey: "audio/pcm", "rate": openAISampleRate},
					"voice":  s.voice,
					"speed":  s.speed,
				},
			},
		},
	})
	if err != nil {
		session.abort(err)
	}

	select {
	case <-session.configured:
		return session, nil
	case <-session.done:
		return nil, fmt.Errorf("failed to configure session: %w", session.err)
	case <-ctx.Done():
		session.abort(ctx.Err())
		return nil, fmt.Errorf("failed to configure session: %w", ctx.Err())
	}
}

func (s *openAISession) send(event any) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(openAIConnectTimeout)); err != nil {
		return fmt.Errorf("failed to set write deadline: %w", err)
	}
	if err := s.conn.WriteJSON(event); err != nil {
		return fmt.Errorf("failed to send event to OpenAI: %w", err)
	}
	return nil
}

// abort ends the session and any speech that is being generated.
func (s *openAISession) abort(err error) {
	s.lock.Lock()
	if s.abortErr == nil {
		s.abortErr = err
	}
	s.lock.Unlock()
	// This makes the reader return, which cleans up.
	_ = s.conn.Close()
}

// start requests a speech.
func (s *openAISession) start(speech *openAISpeech, text string) {
	s.lock.Lock()
	if s.ended {
		s.lock.Unlock()
		speech.end(s.err)
		return
	}
	s.speech = speech
	s.lock.Unlock()

	err := s.send(map[string]any{
		openAITypeKey: "response.create",
		"response": map[string]any{
			// Don't add the speech to the conversation, which would make each speech slower and more expensive.
			"conversation": "none",
			"input": []any{
				map[string]any{
					openAITypeKey: "message",
					"role":        "user",
					"content":     []any{map[string]any{openAITypeKey: "input_text", "text": "<say>" + spellNumbers(text) + "</say>"}},
				},
			},
		},
	})
	if err != nil {
		s.abort(err)
	}
}

// read handles events until the connection is closed.
func (s *openAISession) read() {
	const readTimeout = 3 * openAIPingInterval
	extend := func() error { return s.conn.SetReadDeadline(time.Now().Add(readTimeout)) }
	s.conn.SetPongHandler(func(string) error { return extend() })

	var err error
	for err == nil {
		if err = extend(); err != nil {
			break
		}
		var event openAIEvent
		if err = s.conn.ReadJSON(&event); err == nil {
			err = s.handle(&event)
		}
	}
	_ = s.conn.Close()

	s.lock.Lock()
	if s.abortErr != nil {
		err = s.abortErr
	}
	s.err = err
	s.ended = true
	speech := s.speech
	s.speech = nil
	s.lock.Unlock()
	if speech != nil {
		speech.end(err)
	}
	close(s.done)
}

// handle processes an event from the server. An error ends the session.
func (s *openAISession) handle(event *openAIEvent) error {
	s.lock.Lock()
	speech := s.speech
	s.lock.Unlock()

	switch event.Type {
	case "session.updated":
		close(s.configured)
	case "error":
		return fmt.Errorf("OpenAI error %q: %s", event.Error.Code, event.Error.Message)
	case "response.output_audio.delta":
		if speech == nil {
			return nil
		}
		audio, err := base64.StdEncoding.DecodeString(event.Delta)
		if err != nil {
			return fmt.Errorf("failed to decode audio from OpenAI: %w", err)
		}
		speech.write(audio)
	case "response.done":
		if speech == nil {
			return nil
		}
		s.lock.Lock()
		s.speech = nil
		s.lock.Unlock()
		var err error
		if event.Response.Status != "completed" {
			details := event.Response.StatusDetails
			err = fmt.Errorf("OpenAI speech %s: %s %s %s", event.Response.Status, details.Reason, details.Error.Code, details.Error.Message)
		}
		speech.end(err)
	}
	return nil
}
