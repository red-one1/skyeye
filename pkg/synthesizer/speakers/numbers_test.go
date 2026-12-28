package speakers

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSpellNumbers(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"":                     "",
		"no numbers":           "no numbers",
		"0":                    "zero",
		"1 2, 0 9":             "one two, zero nine",
		"13":                   "thirteen",
		"20":                   "twenty",
		"24":                   "twenty four",
		"100":                  "one hundred",
		"101":                  "one hundred one",
		"166":                  "one hundred sixty six",
		"300":                  "three hundred",
		"1000":                 "one thousand",
		"2000":                 "two thousand",
		"10000":                "ten thousand",
		"20000":                "twenty thousand",
		"35000":                "thirty five thousand",
		"2500":                 "two thousand five hundred",
		"100000":               "one hundred thousand",
		"1234567":              "one two three four five six seven",
		"012":                  "zero one two",
		"251.05":               "two hundred fifty one point zero five",
		"2 5 4 point 0":        "two five four point zero",
		"F15 and Su-27":        "F fifteen and Su-twenty seven",
		"12345678901234567890": "one two three four five six seven eight nine zero one two three four five six seven eight nine zero",
		"WOMBAT 1 2, Threat bra 2 9 6, 17, 2000, hot": "WOMBAT one two, Threat bra two nine six, seventeen, two thousand, hot",
	}
	for text, expected := range tests {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, expected, spellNumbers(text))
		})
	}
}
