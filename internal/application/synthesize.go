package application

import (
	"context"
	"fmt"
	"time"

	"github.com/dharmab/skyeye/pkg/composer"
	"github.com/dharmab/skyeye/pkg/pcm"
	"github.com/dharmab/skyeye/pkg/simpleradio"
	"github.com/dharmab/skyeye/pkg/synthesizer/speakers"
	"github.com/dharmab/skyeye/pkg/traces"
	"github.com/rs/zerolog/log"
)

// speech is synthesized audio. Either audio or stream is set.
type speech struct {
	// audio is the whole speech.
	audio simpleradio.Audio
	// stream provides the speech while it is still being synthesized.
	stream <-chan simpleradio.Audio
}

// speechStreamBuffer is the number of audio chunks that can wait to be transmitted.
const speechStreamBuffer = 1024

func (a *Application) synthesize(ctx context.Context, in <-chan Message[composer.NaturalLanguageResponse], out chan<- Message[speech]) {
	for {
		select {
		case <-ctx.Done():
			log.Info().Msg("stopping speech synthesis due to context cancellation")
			return
		case message := <-in:
			a.synthesizeMessage(ctx, message.Context, message.Data, out)
		}
	}
}

func (a *Application) synthesizeMessage(processCtx context.Context, ctx context.Context, response composer.NaturalLanguageResponse, out chan<- Message[speech]) {
	lockCtx, lockCancel := context.WithTimeout(ctx, 30*time.Second)
	defer lockCancel()
	if err := tryLock(lockCtx, a.speakerLock); err != nil {
		err := fmt.Errorf("unable to obtain speaker lock: %w", err)
		log.Error().Err(err).Msg("error synthesizing speech")
		a.trace(traces.WithRequestError(ctx, err))
		return
	}
	defer unlock(a.speakerLock)

	log.Info().Str("text", response.Speech).Msg("synthesizing speech")
	err := a.say(processCtx, ctx, a.speaker, response.Speech, out)
	if err != nil && a.backupSpeaker != nil && processCtx.Err() == nil {
		// If the speech was cut off in the middle, this repeats all of it.
		log.Warn().Err(err).Msg("error synthesizing speech, trying again with backup speaker")
		err = a.say(processCtx, ctx, a.backupSpeaker, response.Speech, out)
	}
	if err != nil {
		log.Error().Err(err).Msg("error synthesizing speech")
		a.trace(traces.WithRequestError(ctx, err))
	}
}

// say synthesizes text and publishes the speech. If the speaker supports it and it is enabled, the speech is published
// before all of it has been synthesized.
func (a *Application) say(processCtx context.Context, ctx context.Context, speaker speakers.Speaker, text string, out chan<- Message[speech]) error {
	synthesisCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Stop waiting for a cloud service when the application stops.
	stopWatching := context.AfterFunc(processCtx, cancel)
	defer stopWatching()

	start := time.Now()
	streamingSpeaker, ok := speaker.(speakers.StreamingSpeaker)
	if !ok || !a.enableSpeechStreaming {
		audio, err := speaker.SayContext(synthesisCtx, text)
		if err != nil {
			return err
		}
		log.Info().Stringer("clockTime", time.Since(start)).Msg("synthesized audio")
		publish(processCtx, out, AsMessage(
			traces.WithSynthesizedAt(ctx, time.Now()),
			speech{audio: pcm.F32AdjustVolume(audio, a.volume)},
		))
		return nil
	}

	source, err := streamingSpeaker.SayStream(synthesisCtx, text)
	if err != nil {
		return err
	}
	firstAudio := time.Since(start)
	stream := make(chan simpleradio.Audio, speechStreamBuffer)
	defer close(stream)
	publish(processCtx, out, AsMessage(
		traces.WithSynthesizedAt(ctx, time.Now()),
		speech{stream: stream},
	))
	// Always read to the end, because the speaker waits for that.
	for chunk := range source.Chunks() {
		select {
		case stream <- pcm.F32AdjustVolume(chunk, a.volume):
		case <-processCtx.Done():
		}
	}
	if err := source.Err(); err != nil {
		return fmt.Errorf("speech was cut off: %w", err)
	}
	log.Info().Stringer("firstAudio", firstAudio).Stringer("clockTime", time.Since(start)).Msg("synthesized audio")
	return nil
}

// publish sends a message unless the application is stopping.
func publish[T any](ctx context.Context, out chan<- Message[T], message Message[T]) {
	select {
	case out <- message:
	case <-ctx.Done():
	}
}
