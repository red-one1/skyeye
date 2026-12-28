package speakers

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	smallNumbers = []string{
		"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve",
		"thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen",
	}
	tens = []string{"", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"}

	decimalPattern = regexp.MustCompile(`(\d+)\.(\d+)`)
	// numberPattern also matches a letter on either side, because the words need to be separated from it.
	numberPattern = regexp.MustCompile(`(\pL?)(\d+)(\pL?)`)
)

// spellNumbers replaces the numbers in a text with words. Conversational models sometimes read numbers incorrectly, for
// example 20000 as "two thousand", but read words reliably.
func spellNumbers(text string) string {
	text = decimalPattern.ReplaceAllString(text, "$1 point $2")
	return numberPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := numberPattern.FindStringSubmatch(match)
		before, number, after := parts[1], parts[2], parts[3]
		if before != "" {
			before += " "
		}
		if after != "" {
			after = " " + after
		}
		return before + spellNumber(number) + after
	})
}

// spellNumber returns the words for a string of digits.
func spellNumber(digits string) string {
	n, err := strconv.Atoi(digits)
	hasLeadingZero := len(digits) > 1 && digits[0] == '0'
	if err != nil || hasLeadingZero || n >= 1_000_000 {
		words := make([]string, 0, len(digits))
		for _, digit := range digits {
			words = append(words, smallNumbers[digit-'0'])
		}
		return strings.Join(words, " ")
	}
	if n == 0 {
		return smallNumbers[0]
	}
	var words []string
	if n >= 1000 {
		words = append(words, spellBelowThousand(n/1000)...)
		words = append(words, "thousand")
	}
	words = append(words, spellBelowThousand(n%1000)...)
	return strings.Join(words, " ")
}

// spellBelowThousand returns the words for a number below 1000. There are none for 0.
func spellBelowThousand(n int) []string {
	var words []string
	if n >= 100 {
		words = append(words, smallNumbers[n/100], "hundred")
		n %= 100
	}
	if n >= 20 {
		words = append(words, tens[n/10])
		n %= 10
	}
	if n > 0 {
		words = append(words, smallNumbers[n])
	}
	return words
}
