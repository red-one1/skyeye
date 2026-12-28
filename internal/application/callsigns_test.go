package application

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSpokenNames(t *testing.T) {
	t.Parallel()
	assert.Empty(t, spokenNames(nil))
	assert.Equal(t,
		[]string{"wombat", "mobius", "red baron", "jeff"},
		spokenNames([]string{"WOMBAT 1-2 | Reaper", "Wombat 1-1", "[CLAN] Mobius 1", "", "1-2", "Red Baron 11", "Jeff"}),
	)
}
