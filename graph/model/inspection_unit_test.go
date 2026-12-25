package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseInspectionDate(t *testing.T) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)

	t.Run("defaults to now", func(t *testing.T) {
		date, err := parseInspectionDate(nil, now)
		require.NoError(t, err)
		assert.Equal(t, now, date)
	})

	t.Run("accepts a past date", func(t *testing.T) {
		added := "2026-03-19T12:00:00.000Z"
		date, err := parseInspectionDate(&added, now)
		require.NoError(t, err)
		assert.True(t, date.Equal(time.Date(2026, 3, 19, 12, 0, 0, 0, time.UTC)))
	})

	for name, added := range map[string]string{
		"rejects a malformed date": "19.03.2026",
		"rejects a future date":    "2026-12-27T12:00:00Z",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseInspectionDate(&added, now)
			assert.Error(t, err)
		})
	}
}
