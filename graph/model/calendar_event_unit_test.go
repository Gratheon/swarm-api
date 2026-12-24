package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateCalendarEvent(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 30, 0, 0, time.UTC)

	accepted := map[string]struct {
		input CalendarEventInput
		text  string
	}{
		"trims text":              {CalendarEventInput{Date: "2026-12-24", Text: " note\n"}, "note"},
		"earliest day":            {CalendarEventInput{Date: "2025-12-24", Text: "note"}, "note"},
		"latest day":              {CalendarEventInput{Date: "2027-12-24", Text: "note"}, "note"},
		"counts runes, not bytes": {CalendarEventInput{Date: "2026-12-24", Text: strings.Repeat("я", 1000)}, strings.Repeat("я", 1000)},
	}
	for name, tc := range accepted {
		t.Run(name, func(t *testing.T) {
			date, text, err := validateCalendarEvent(tc.input, now)
			require.NoError(t, err)
			assert.Equal(t, tc.input.Date, date)
			assert.Equal(t, tc.text, text)
		})
	}

	rejected := map[string]CalendarEventInput{
		"wrong date format": {Date: "24.12.2026", Text: "note"},
		"too early":         {Date: "2025-12-23", Text: "note"},
		"too late":          {Date: "2027-12-25", Text: "note"},
		"blank text":        {Date: "2026-12-24", Text: " \n"},
		"too long":          {Date: "2026-12-24", Text: strings.Repeat("я", 1001)},
	}
	for name, input := range rejected {
		t.Run(name, func(t *testing.T) {
			_, _, err := validateCalendarEvent(input, now)
			assert.Error(t, err)
		})
	}
}

func TestCalendarItemFromEvent(t *testing.T) {
	item := calendarItemFromEvent(&calendarEventRow{ID: "7", Date: "2026-12-24", Text: "note"})

	assert.Equal(t, "custom-event:7", item.ID)
	assert.Equal(t, CalendarItemKindUserEvent, item.Kind)
	assert.Equal(t, CalendarItemSourceTypeCustomEvent, item.SourceType)
	assert.Equal(t, "2026-12-24", item.Date)
	assert.Equal(t, "note", item.Label.Fallback)
	assert.Equal(t, "7", *item.Source.SourceID)
}
