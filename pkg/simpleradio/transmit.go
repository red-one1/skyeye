package simpleradio

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"time"

	"github.com/dharmab/skyeye/pkg/simpleradio/voice"
	"github.com/rs/zerolog/log"
)

// Transmit enqueues a transmission to send over the radio.
func (c *Client) Transmit(transmission Transmission) {
	c.txChan <- transmission
}

// transmitPackets transmits voice packets from queued transmissions to the SRS server.
func (c *Client) transmitPackets(ctx context.Context, packetsChan <-chan (<-chan voice.Packet)) {
	for {
		select {
		case packets := <-packetsChan:
			func() {
				c.txLock.Lock()
				defer c.txLock.Unlock()
				c.waitForClearChannel()
				if !c.mute {
					c.writePackets(ctx, packets)
				}
				// If the transmission was skipped or failed, the encoder must not get stuck.
				discardPackets(ctx, packets)
			}()
			// Pause between transmissions to sound more natural.
			pause := time.Duration(500+rand.IntN(500)) * time.Millisecond
			time.Sleep(pause)
		case <-ctx.Done():
			log.Info().Msg("stopping SRS audio transmitter due to context cancellation")
			return
		}
	}
}

// waitForClearChannel waits for incoming transmissions to finish.
func (c *Client) waitForClearChannel() {
	for {
		isReceiving := false
		deadline := time.Now()
		for _, receiver := range c.receivers {
			if receiver.isReceivingTransmission() {
				isReceiving = true
				if receiver.deadline.After(deadline) {
					deadline = receiver.deadline
				}
			}
		}
		if !isReceiving {
			return
		}
		delay := time.Until(deadline) + 250*time.Millisecond
		log.Info().Stringer("delay", delay).Msg("delaying outgoing transmission to avoid interrupting incoming transmission")
		time.Sleep(delay)
	}
}

// writePackets writes voice packets to the UDP connection until the channel is closed.
func (c *Client) writePackets(ctx context.Context, packets <-chan voice.Packet) {
	var startTime time.Time
	i := 0
	for {
		var packet voice.Packet
		select {
		case next, ok := <-packets:
			if !ok {
				return
			}
			packet = next
		case <-ctx.Done():
			return
		}

		// If a streamed transmission's audio arrived too late, there is already a gap. Continue from here at the normal
		// pace, instead of catching up.
		if late := time.Since(startTime.Add(time.Duration(i) * frameLength)); i == 0 || late > 0 {
			if i > 0 {
				log.Debug().Stringer("late", late).Msg("gap in outgoing transmission")
			}
			startTime = time.Now()
			i = 0
		}

		b := packet.Encode()
		// Tight timing is important here - don't write the next packet until halfway through the previous packet's frame.
		// Write too quickly, and the server will skip audio to play the latest packet.
		// Write too slowly, and the transmission will stutter.
		delay := time.Until(
			startTime.
				Add(time.Duration(i) * frameLength).
				Add(-frameLength / 2),
		)
		time.Sleep(delay)
		i++
		_, err := c.currentUDPConnection().Write(b)
		if errors.Is(err, net.ErrClosed) {
			log.Error().Err(err).Msg("UDP connection closed during transmission")
			return
		}
		if err != nil {
			log.Error().Err(err).Msg("failed to transmit voice packet")
		}
	}
}

// discardPackets reads packets until the channel is closed.
func discardPackets(ctx context.Context, packets <-chan voice.Packet) {
	for {
		select {
		case _, ok := <-packets:
			if !ok {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
