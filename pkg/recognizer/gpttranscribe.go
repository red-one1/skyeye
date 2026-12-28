package recognizer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"strings"

	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/rs/zerolog/log"
)

const (
	gptTranscribeModel = "gpt-transcribe"
	// maxKeywords limits how many keywords are sent with a request.
	maxKeywords = 100
)

type gptTranscribeRecognizer struct {
	callsign string
	client   *openai.Client
	recognizerOptions
}

var _ Recognizer = &gptTranscribeRecognizer{}

// NewGPTTranscribeRecognizer creates a new recognizer using OpenAI Platform's GPT-Transcribe model.
func NewGPTTranscribeRecognizer(apiKey, callsign string, opts ...Option) Recognizer {
	return newRecognizerWithClient(openai.NewClient(option.WithAPIKey(apiKey)), callsign, opts...)
}

func newRecognizerWithClient(client *openai.Client, callsign string, opts ...Option) Recognizer {
	r := &gptTranscribeRecognizer{callsign: callsign, client: client}
	for _, opt := range opts {
		opt(&r.recognizerOptions)
	}
	return r
}

// Recognize implements [Recognizer.Recognize] using the GPT-Transcribe model.
func (r *gptTranscribeRecognizer) Recognize(ctx context.Context, sample []float32, _ bool) (string, error) {
	audio, err := createWAV(sample)
	if err != nil {
		return "", fmt.Errorf("error creating WAV: %w", err)
	}
	body := gptTranscribeParams{
		audio:    audio.Bytes(),
		prompt:   prompt(r.callsign, r.locations),
		keywords: r.keywords(),
	}

	log.Info().Str("model", gptTranscribeModel).Strs("keywords", body.keywords).Msg("calling OpenAI Audio Transcriptions API")
	var transcription openai.Transcription
	if err := r.client.Post(ctx, "audio/transcriptions", body, &transcription); err != nil {
		return "", fmt.Errorf("error transcribing audio: %w", err)
	}
	return transcription.Text, nil
}

// keywords returns the names which are likely to be heard: the GCI callsign, the callsigns of the players and the
// locations.
func (r *gptTranscribeRecognizer) keywords() []string {
	candidates := []string{r.callsign}
	if r.callsigns != nil {
		candidates = append(candidates, r.callsigns()...)
	}
	candidates = append(candidates, r.locations...)

	keywords := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		// OpenAI rejects the whole request if a keyword contains one of these characters.
		keyword := strings.TrimSpace(strings.NewReplacer("<", "", ">", "", "\r", " ", "\n", " ").Replace(candidate))
		key := strings.ToLower(keyword)
		if _, ok := seen[key]; ok || keyword == "" {
			continue
		}
		seen[key] = struct{}{}
		keywords = append(keywords, keyword)
		if len(keywords) == maxKeywords {
			break
		}
	}
	return keywords
}

// gptTranscribeParams is the body of a transcription request. The OpenAI library doesn't support the parameters of
// GPT-Transcribe.
type gptTranscribeParams struct {
	audio    []byte
	prompt   string
	keywords []string
}

// MarshalMultipart encodes the parameters as a form. The OpenAI library calls this.
func (p gptTranscribeParams) MarshalMultipart() (data []byte, contentType string, err error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	err = errors.Join(
		writer.WriteField("model", gptTranscribeModel),
		writer.WriteField("languages[]", "en"),
		writer.WriteField("prompt", p.prompt),
	)
	for _, keyword := range p.keywords {
		err = errors.Join(err, writer.WriteField("keywords[]", keyword))
	}
	file, fileErr := writer.CreateFormFile("file", "audio.wav")
	if fileErr != nil {
		return nil, "", errors.Join(err, fileErr)
	}
	_, writeErr := io.Copy(file, bytes.NewReader(p.audio))
	if err := errors.Join(err, writeErr, writer.Close()); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}
