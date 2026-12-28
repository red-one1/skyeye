package speakers

import "math"

const (
	// resampleUp and resampleDown convert 24 KHz to 16 KHz: 24 * 2 / 3 = 16.
	resampleUp   = 2
	resampleDown = 3
	// resampleTaps is the length of the low-pass filter. The filter's delay is a whole number of output samples.
	resampleTaps  = 127
	resampleDelay = (resampleTaps - 1) / 2
	// resampleCutoff is the low-pass filter's cutoff frequency, as a fraction of the upsampled 48 KHz sample rate. It is
	// just below the 8 KHz limit of the output.
	resampleCutoff = 7400.0 / 48000.0
)

// resampleFilter is a low-pass filter (a windowed sinc) for the upsampled audio.
var resampleFilter = func() (filter [resampleTaps]float32) {
	var coefficients [resampleTaps]float64
	sum := 0.0
	for i := range coefficients {
		x := float64(i - resampleDelay)
		sinc := 2 * resampleCutoff
		if x != 0 {
			sinc = math.Sin(2*math.Pi*resampleCutoff*x) / (math.Pi * x)
		}
		window := 0.42 - 0.5*math.Cos(2*math.Pi*float64(i)/(resampleTaps-1)) + 0.08*math.Cos(4*math.Pi*float64(i)/(resampleTaps-1))
		coefficients[i] = sinc * window
		sum += coefficients[i]
	}
	for i := range filter {
		// Upsampling inserts zeros, so the filter also has to restore the volume.
		filter[i] = float32(resampleUp * coefficients[i] / sum)
	}
	return filter
}()

// streamResampler converts audio from 24 KHz to 16 KHz. The audio can be provided in pieces of any size, and the result
// is the same as if it had been provided at once. The soxr binding can't be used for this, because it
// drops samples when it is given audio in pieces.
type streamResampler struct {
	// input is the audio that is still needed. Before the start of the audio, there is silence.
	input []float32
	// start is the position of the first sample of input.
	start int
	// next is the position of the next output sample.
	next int
}

// write returns the resampled audio that is available after adding input.
func (r *streamResampler) write(input []float32) []float32 {
	r.input = append(r.input, input...)
	end := r.start + len(r.input)

	var output []float32
	for {
		// newest is the position in the upsampled audio of the newest sample that affects the next output sample.
		newest := r.next*resampleDown + resampleDelay
		if newest >= end*resampleUp {
			break
		}
		var sum float32
		// Only every other upsampled sample is not zero.
		for i := newest % resampleUp; i < resampleTaps; i += resampleUp {
			position := (newest - i) / resampleUp
			if newest < i || position < r.start {
				break
			}
			sum += resampleFilter[i] * r.input[position-r.start]
		}
		output = append(output, sum)
		r.next++
	}

	oldest := (r.next*resampleDown + resampleDelay - resampleTaps + 1) / resampleUp
	if drop := min(oldest-r.start, len(r.input)); drop > 0 {
		r.input = append([]float32(nil), r.input[drop:]...)
		r.start += drop
	}
	return output
}

// flush returns the end of the audio. The resampler can't be used after that.
func (r *streamResampler) flush() []float32 {
	return r.write(make([]float32, (resampleDelay+1)/resampleUp))
}
