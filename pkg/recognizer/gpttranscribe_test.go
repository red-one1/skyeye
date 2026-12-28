package recognizer

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	openai "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGPTTranscribeRecognizer(t *testing.T) {
	t.Parallel()
	var form map[string][]string
	var audio []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !assert.Equal(t, "/audio/transcriptions", r.URL.Path) || !assert.NoError(t, r.ParseMultipartForm(1<<20)) { //nolint: gosec // the test sends the request
			return
		}
		form = r.MultipartForm.Value
		file, _, err := r.FormFile("file")
		if assert.NoError(t, err) {
			audio, _ = io.ReadAll(file)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"Wizard, Wombat one two, radio check."}`)
	}))
	defer server.Close()

	callsigns := []string{"wombat"}
	r := newRecognizerWithClient(
		openai.NewClient(option.WithAPIKey("key"), option.WithBaseURL(server.URL+"/")),
		"Wizard",
		WithLocations([]string{"Kutaisi"}),
		WithCallsigns(func() []string { return callsigns }),
	)
	text, err := r.Recognize(t.Context(), make([]float32, 160), true)
	require.NoError(t, err)
	assert.Equal(t, "Wizard, Wombat one two, radio check.", text)
	assert.Equal(t, []string{"gpt-transcribe"}, form["model"])
	assert.Equal(t, []string{"en"}, form["languages[]"])
	assert.Equal(t, []string{"Wizard", "wombat", "Kutaisi"}, form["keywords[]"])
	assert.Contains(t, form["prompt"][0], "Wizard")
	assert.Equal(t, "RIFF", string(audio[:4]))

	callsigns = []string{"mobius"}
	_, err = r.Recognize(t.Context(), make([]float32, 160), true)
	require.NoError(t, err)
	assert.Equal(t, []string{"Wizard", "mobius", "Kutaisi"}, form["keywords[]"], "callsigns are looked up for each call")
}

func TestGPTTranscribeKeywords(t *testing.T) {
	t.Parallel()
	many := make([]string, 0, 2*maxKeywords)
	for i := range 2 * maxKeywords {
		many = append(many, fmt.Sprint("callsign", i))
	}
	tests := []struct {
		name      string
		callsigns []string
		expected  []string
	}{
		{"none", nil, []string{"Wizard"}},
		{"duplicates and blanks", []string{"wombat", "Wombat", " ", "wizard"}, []string{"Wizard", "wombat"}},
		{"rejected characters", []string{"<wom>bat", "a\r\nb"}, []string{"Wizard", "wombat", "a  b"}},
		{"too many", many, append([]string{"Wizard"}, many[:maxKeywords-1]...)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r := &gptTranscribeRecognizer{callsign: "Wizard"}
			WithCallsigns(func() []string { return test.callsigns })(&r.recognizerOptions)
			assert.Equal(t, test.expected, r.keywords())
		})
	}
}
