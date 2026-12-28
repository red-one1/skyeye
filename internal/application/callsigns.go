package application

import (
	"strings"
	"unicode"

	"github.com/dharmab/skyeye/pkg/callsigns"
)

// spokenNames returns the words of the callsigns in the given player names, without their numbers. For example, it
// returns "wombat" for "WOMBAT 1-2 | Reaper". Each word is only returned once.
func spokenNames(playerNames []string) []string {
	names := make([]string, 0, len(playerNames))
	seen := make(map[string]struct{}, len(playerNames))
	for _, playerName := range playerNames {
		callsign, ok := callsigns.ParsePilotCallsign(playerName)
		if !ok {
			continue
		}
		name := strings.TrimSpace(strings.TrimRightFunc(callsign, func(r rune) bool {
			return unicode.IsDigit(r) || unicode.IsSpace(r)
		}))
		if _, ok := seen[name]; ok || name == "" {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}
