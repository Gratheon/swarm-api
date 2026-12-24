//go:build integration
// +build integration

package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMutationCalendarResolvers(t *testing.T) {
	t.Parallel()

	customEvents := func(t *testing.T, r *queryResolver, ctx context.Context, day string) []*model.CalendarItem {
		t.Helper()
		payload, err := r.Calendar(ctx, model.CalendarInput{
			From:        day,
			To:          day,
			SourceTypes: []model.CalendarItemSourceType{model.CalendarItemSourceTypeCustomEvent},
		})
		require.NoError(t, err)
		return payload.Items
	}

	t.Run("adds, lists and deletes an event for a user without hives", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, false)
		otherCtx := context.WithValue(context.Background(), "userID", createTestUserID())
		day := time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02")

		// ACT
		created, err := fx.mutation.AddCalendarEvent(fx.ctx, model.CalendarEventInput{Date: day, Text: "  Купить \"рамки\"\nи вощину  "})
		require.NoError(t, err)
		listed := customEvents(t, fx.query, fx.ctx, day)
		otherListed := customEvents(t, fx.query, otherCtx, day)
		otherDeleted, otherErr := fx.mutation.DeleteCalendarEvent(otherCtx, *created.Source.SourceID)
		deleted, deleteErr := fx.mutation.DeleteCalendarEvent(fx.ctx, *created.Source.SourceID)

		// ASSERT
		require.Len(t, listed, 1)
		assert.Equal(t, created, listed[0])
		assert.Equal(t, day, listed[0].Date)
		assert.Equal(t, "Купить \"рамки\"\nи вощину", listed[0].Label.Fallback)
		assert.Empty(t, otherListed)
		require.NoError(t, otherErr)
		assert.False(t, otherDeleted)
		require.NoError(t, deleteErr)
		assert.True(t, deleted)
		assert.Empty(t, customEvents(t, fx.query, fx.ctx, day))
	})

	t.Run("rejects invalid input", func(t *testing.T) {
		t.Parallel()

		fx := newSchemaResolverFixture(t, false)
		today := time.Now().UTC().Format("2006-01-02")
		for name, input := range map[string]model.CalendarEventInput{
			"blank text":    {Date: today, Text: " \n "},
			"too long text": {Date: today, Text: strings.Repeat("я", 1001)},
			"bad date":      {Date: "24.12.2026", Text: "note"},
			"far date":      {Date: time.Now().UTC().AddDate(2, 0, 0).Format("2006-01-02"), Text: "note"},
		} {
			_, err := fx.mutation.AddCalendarEvent(fx.ctx, input)
			assert.Error(t, err, name)
		}
	})
}
