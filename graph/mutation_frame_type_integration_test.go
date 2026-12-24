//go:build integration
// +build integration

package graph

import (
	"strconv"
	"testing"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	langstrothDeepBoxSpecID        = 1
	langstrothDeepFoundationSpecID = 1
	langstrothDeepCombSpecID       = 7
)

type storedFrame struct {
	Type     string `db:"type"`
	SpecID   *int   `db:"frame_spec_id"`
	Position int    `db:"position"`
	LeftID   *int   `db:"left_id"`
	RightID  *int   `db:"right_id"`
}

func addTypedFrames(t *testing.T, fx *schemaResolverFixture, types ...model.FrameType) []string {
	t.Helper()

	_, err := fx.resolver.Db.Exec("UPDATE boxes SET box_spec_id=$1 WHERE id=$2", langstrothDeepBoxSpecID, fx.boxID)
	require.NoError(t, err)

	ids := make([]string, 0, len(types))
	for _, frameType := range types {
		frame, err := fx.mutation.AddFrame(fx.ctx, strconv.Itoa(fx.boxID), frameType.String(), 1)
		require.NoError(t, err)
		ids = append(ids, strconv.Itoa(frame.ID))
	}
	return ids
}

func loadStoredFrame(t *testing.T, fx *schemaResolverFixture, id string) storedFrame {
	t.Helper()

	var frame storedFrame
	require.NoError(t, fx.resolver.Db.Get(&frame, "SELECT type, frame_spec_id, position, left_id, right_id FROM frames WHERE id=$1", id))
	return frame
}

func TestUpdateFramesType(t *testing.T) {
	t.Parallel()

	t.Run("ConvertsFramesKeepingIdentity", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		ids := addTypedFrames(t, fx, model.FrameTypeFoundation, model.FrameTypeVoid, model.FrameTypeFoundation)
		selected, untouched := ids[:2], ids[2]
		before := []storedFrame{loadStoredFrame(t, fx, selected[0]), loadStoredFrame(t, fx, selected[1])}

		// ACT
		frames, err := fx.mutation.UpdateFramesType(fx.ctx, selected, model.FrameTypeEmptyComb)

		// ASSERT
		require.NoError(t, err)
		require.Len(t, frames, 2)
		for i, id := range selected {
			assert.Equal(t, id, strconv.Itoa(frames[i].ID))
			assert.Equal(t, model.FrameTypeEmptyComb, frames[i].Type)

			after := loadStoredFrame(t, fx, id)
			assert.Equal(t, "EMPTY_COMB", after.Type)
			require.NotNil(t, after.SpecID)
			assert.Equal(t, langstrothDeepCombSpecID, *after.SpecID)
			assert.Equal(t, before[i].Position, after.Position)
			assert.Equal(t, before[i].LeftID, after.LeftID)
			assert.Equal(t, before[i].RightID, after.RightID)
		}
		assert.Equal(t, "FOUNDATION", loadStoredFrame(t, fx, untouched).Type)
	})

	t.Run("RollsBackWhenOneFrameIsNotConvertible", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		ids := addTypedFrames(t, fx, model.FrameTypeFoundation, model.FrameTypeFeeder)

		// ACT
		_, err := fx.mutation.UpdateFramesType(fx.ctx, ids, model.FrameTypeEmptyComb)

		// ASSERT
		require.ErrorContains(t, err, "can be converted")
		foundation := loadStoredFrame(t, fx, ids[0])
		assert.Equal(t, "FOUNDATION", foundation.Type)
		require.NotNil(t, foundation.SpecID)
		assert.Equal(t, langstrothDeepFoundationSpecID, *foundation.SpecID)
	})

	t.Run("RejectsTargetTypeWithoutSides", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		ids := addTypedFrames(t, fx, model.FrameTypeFoundation)

		// ACT
		_, err := fx.mutation.UpdateFramesType(fx.ctx, ids, model.FrameTypePartition)

		// ASSERT
		require.ErrorContains(t, err, "can be converted")
		assert.Equal(t, "FOUNDATION", loadStoredFrame(t, fx, ids[0]).Type)
	})

	t.Run("DoesNotTouchFramesOfAnotherUser", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		owner := newSchemaResolverFixture(t, true)
		stranger := newSchemaResolverFixture(t, false)
		ids := addTypedFrames(t, owner, model.FrameTypeFoundation)

		// ACT
		_, err := stranger.mutation.UpdateFramesType(stranger.ctx, ids, model.FrameTypeEmptyComb)

		// ASSERT
		require.ErrorContains(t, err, "frame not found")
		assert.Equal(t, "FOUNDATION", loadStoredFrame(t, owner, ids[0]).Type)
	})
}
