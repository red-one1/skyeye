package simpleradio

import (
	"math"
	"net"
	"testing"
	"time"

	"github.com/dharmab/skyeye/pkg/simpleradio/types"
	"github.com/dharmab/skyeye/pkg/simpleradio/voice"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodeForTest(t *testing.T, transmission Transmission) <-chan voice.Packet {
	t.Helper()
	c := &Client{txChan: make(chan Transmission, 1), clientInfo: types.ClientInfo{GUID: testSelfGUID}}
	out := make(chan (<-chan voice.Packet), 1)
	go c.encodeVoice(t.Context(), out)
	c.txChan <- transmission
	select {
	case packets := <-out:
		return packets
	case <-time.After(5 * time.Second):
		require.Fail(t, "no transmission")
		return nil
	}
}

func TestEncodeVoiceStreamMatchesWholeAudio(t *testing.T) {
	t.Parallel()
	// The end doesn't fill a frame.
	audio := make(Audio, 10*int(frameSize)+100)
	for i := range audio {
		audio[i] = float32(0.5 * math.Sin(float64(i)/10))
	}
	stream := make(chan Audio, len(audio))
	for i := 0; i < len(audio); i += 333 {
		stream <- audio[i:min(i+333, len(audio))]
	}
	close(stream)

	whole := encodeForTest(t, Transmission{Audio: audio})
	streamed := encodeForTest(t, Transmission{Stream: stream})
	n := 0
	for expected := range whole {
		actual, ok := <-streamed
		require.True(t, ok)
		assert.Equal(t, expected.AudioBytes, actual.AudioBytes)
		n++
	}
	_, ok := <-streamed
	assert.False(t, ok)
	assert.Equal(t, 11, n)
}

func TestEncodeVoiceSendsPacketsBeforeStreamEnds(t *testing.T) {
	t.Parallel()
	stream := make(chan Audio, 1)
	packets := encodeForTest(t, Transmission{Stream: stream})
	stream <- make(Audio, frameSize)
	select {
	case _, ok := <-packets:
		assert.True(t, ok)
	case <-time.After(5 * time.Second):
		require.Fail(t, "packet was not sent before the end of the stream")
	}
	close(stream)
	_, ok := <-packets
	assert.False(t, ok)
}

func TestWritePacketsKeepsPaceAfterGap(t *testing.T) {
	t.Parallel()
	listener, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	address, ok := listener.LocalAddr().(*net.UDPAddr)
	require.True(t, ok)
	conn, err := net.DialUDP("udp", nil, address)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	c := &Client{udpConnection: conn}

	const count = 10
	packets := make(chan voice.Packet, count)
	go func() {
		for i := range count {
			if i == count/2 {
				time.Sleep(20 * frameLength)
			}
			packets <- voice.NewPacket([]byte{1}, nil, 0, uint64(i), 0, []byte(testSelfGUID), []byte(testSelfGUID))
		}
		close(packets)
	}()
	written := make(chan struct{})
	go func() {
		c.writePackets(t.Context(), packets)
		close(written)
	}()

	buffer := make([]byte, 2048)
	arrivals := make([]time.Time, 0, count)
	for range count {
		require.NoError(t, listener.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, err := listener.Read(buffer)
		require.NoError(t, err)
		arrivals = append(arrivals, time.Now())
	}
	<-written
	// After the gap, the rest must not arrive all at once. The first packet's frame is allowed to be half as long.
	assert.Greater(t, arrivals[count-1].Sub(arrivals[count/2]), 3*frameLength)
}
