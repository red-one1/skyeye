package recognizer

type recognizerOptions struct {
	locations []string
	callsigns func() []string
}

// Option configures a recognizer.
type Option func(*recognizerOptions)

// WithLocations adds location names to the recognizer's initial prompt,
// improving transcription accuracy for place names.
func WithLocations(locations []string) Option {
	return func(o *recognizerOptions) {
		o.locations = locations
	}
}

// WithCallsigns sets a function which returns the names in the callsigns of the current players. It is called for each
// transcription. Only the GPT-Transcribe recognizer uses this, to improve transcription accuracy for callsigns.
func WithCallsigns(callsigns func() []string) Option {
	return func(o *recognizerOptions) {
		o.callsigns = callsigns
	}
}
