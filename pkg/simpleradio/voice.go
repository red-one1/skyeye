package simpleradio

import (
	"context"

	"github.com/dharmab/skyeye/pkg/pcm/rate"
	"github.com/dharmab/skyeye/pkg/simpleradio/types"
	"github.com/dharmab/skyeye/pkg/simpleradio/voice"
	"github.com/lithammer/shortuuid/v3"
	"github.com/rs/zerolog/log"
	"gopkg.in/hraban/opus.v2"
)

// Mirror of OPUS_APPLICATION_VOIP from the Opus API.
const opusApplicationVoIP = 2048

// deocdeVoice decodes incoming voice packets from voicePacketsChan into F32LE PCM audio data published to the client's rxChan.
func (c *Client) decodeVoice(ctx context.Context, voicePacketsChan <-chan []voice.Packet) {
	for {
		select {
		case voicePackets := <-voicePacketsChan:
			decoder, err := opus.NewDecoder(int(rate.Wideband.Hertz()), channels)
			if err != nil {
				log.Error().Err(err).Msg("failed to create Opus decoder")
				continue
			}
			transmissionPCM := make([]float32, 0)
			for _, packet := range voicePackets {
				packetPCM, err := decodeFrame(decoder, packet.AudioBytes)
				if err != nil {
					log.Error().Err(err).Msg("failed to decode audio")
				} else {
					transmissionPCM = append(transmissionPCM, packetPCM...)
				}
			}

			if len(transmissionPCM) > 0 {
				origin := types.GUID(voicePackets[0].OriginGUID)
				name, _ := c.getPeerName(origin)
				log.Info().Str("clientName", name).Int("len", len(transmissionPCM)).Msg("publishing received audio to receiving channel")
				transmission := Transmission{
					TraceID:    shortuuid.New(),
					ClientName: name,
					Audio:      transmissionPCM,
				}
				select {
				case c.rxChan <- transmission:
				case <-ctx.Done():
					return
				}
			} else {
				log.Debug().Msg("decoded transmission PCM is empty")
			}
		case <-ctx.Done():
			log.Info().Msg("stopping voice decoder due to context cancellation")
			return
		}
	}
}

// maxTxPackets is the number of encoded packets of a streamed transmission that can wait to be transmitted. It is large
// enough that a transmission can be encoded while earlier transmissions are still being transmitted.
const maxTxPackets = int(MaxTransmissionDuration / frameLength)

// encodeVoice encodes audio from the client's txChan. For each transmission, it publishes a channel of voice packets to
// packetsChan. The packets are sent to that channel as they are encoded, and it is closed at the end of the transmission.
func (c *Client) encodeVoice(ctx context.Context, packetsChan chan<- (<-chan voice.Packet)) {
	for {
		select {
		case transmission := <-c.txChan:
			encoder, err := opus.NewEncoder(int(rate.Wideband.Hertz()), channels, opusApplicationVoIP)
			if err != nil {
				log.Error().Err(err).Msg("failed to create Opus encoder")
				// The sender must not get stuck.
				discardAudio(ctx, transmission.Stream)
				continue
			}

			capacity := maxTxPackets
			if transmission.Stream == nil {
				capacity = len(transmission.Audio)/int(frameSize) + 1
			}
			packets := make(chan voice.Packet, capacity)
			select {
			case packetsChan <- packets:
				c.encodeTransmission(ctx, encoder, transmission, packets)
				close(packets)
			case <-ctx.Done():
				return
			}
		case <-ctx.Done():
			log.Info().Msg("stopping voice encoder due to context cancellation")
			return
		}
	}
}

// encodeTransmission encodes a transmission's audio and sends the voice packets to out.
func (c *Client) encodeTransmission(ctx context.Context, encoder *opus.Encoder, transmission Transmission, out chan<- voice.Packet) {
	stream := transmission.Stream
	if stream == nil {
		whole := make(chan Audio, 1)
		whole <- transmission.Audio
		close(whole)
		stream = whole
	}

	// pending is audio that doesn't fill a frame yet.
	var pending Audio
	for {
		select {
		case audio, ok := <-stream:
			if !ok {
				if len(pending) > 0 {
					// Align audio to Opus frame size
					padding := make(Audio, int(frameSize)-len(pending))
					c.encodePacket(ctx, encoder, append(pending, padding...), out)
				}
				return
			}
			pending = append(pending, audio...)
			for len(pending) >= int(frameSize) {
				if !c.encodePacket(ctx, encoder, pending[:frameSize], out) {
					return
				}
				pending = pending[frameSize:]
			}
		case <-ctx.Done():
			return
		}
	}
}

// encodePacket encodes a frame of audio and sends the voice packet to out. It returns false if the context was canceled.
func (c *Client) encodePacket(ctx context.Context, encoder *opus.Encoder, frame Audio, out chan<- voice.Packet) bool {
	audioBytes, err := encodeFrame(encoder, frame)
	if err != nil {
		log.Error().Err(err).Msg("failed to encode audio")
		return true
	}

	frequencies := make([]voice.Frequency, 0, len(c.clientInfo.RadioInfo.Radios))
	for _, radio := range c.clientInfo.RadioInfo.Radios {
		frequencies = append(frequencies, voice.Frequency{
			Frequency:  radio.Frequency,
			Modulation: byte(radio.Modulation),
			Encryption: 0,
		})
	}
	guid := c.clientInfo.GUID
	packet := voice.NewPacket(
		audioBytes,
		frequencies,
		100000002,
		c.packetNumber,
		0,
		[]byte(guid),
		[]byte(guid),
	)
	c.packetNumber++
	select {
	case out <- packet:
		return true
	case <-ctx.Done():
		return false
	}
}

// discardAudio reads a stream until it ends. The stream may be nil.
func discardAudio(ctx context.Context, stream <-chan Audio) {
	if stream == nil {
		return
	}
	for {
		select {
		case _, ok := <-stream:
			if !ok {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
