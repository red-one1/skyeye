package speakers

import "context"

// streamBuffer is the number of audio chunks an [AudioStream] holds before the speaker has to wait for the reader. It is
// large enough for the longest calls, because speech is generated much faster than it is played.
const streamBuffer = 1024

// StreamingSpeaker is a [Speaker] which can provide the beginning of the speech before it has generated the end.
type StreamingSpeaker interface {
	Speaker
	// SayStream returns once the speech has started. An error means that no audio was produced.
	SayStream(context.Context, string) (*AudioStream, error)
}

// AudioStream is speech which may still be being generated.
type AudioStream struct {
	chunks chan []float32
	err    error
}

// NewAudioStream creates an empty stream. The caller must eventually call Close.
func NewAudioStream() *AudioStream {
	return &AudioStream{chunks: make(chan []float32, streamBuffer)}
}

// Chunks returns consecutive pieces of F32LE PCM audio. The channel is closed at the end of the speech.
func (s *AudioStream) Chunks() <-chan []float32 {
	return s.chunks
}

// Err returns the reason the speech was cut short, or nil if it is complete. It must only be called after the channel
// returned by Chunks is closed.
func (s *AudioStream) Err() error {
	return s.err
}

// Write adds audio to the stream.
func (s *AudioStream) Write(audio []float32) {
	s.chunks <- audio
}

// Close ends the stream. A non-nil error means that the speech is incomplete. Close must be called exactly once.
func (s *AudioStream) Close(err error) {
	s.err = err
	close(s.chunks)
}
