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

func TestApiaryObstacleHeight(t *testing.T) {
	t.Parallel()

	// ARRANGE
	fx := newSchemaResolverFixture(t, true)
	apiaryID := strconv.Itoa(fx.apiaryID)
	radius, height, newHeight := 40.0, 150.0, 220.0
	input := model.ApiaryObstacleInput{Type: model.ObstacleTypeCircle, X: 10, Y: 20, Radius: &radius}
	savedHeight := func(id string) *float64 {
		items, err := fx.query.ApiaryObstacles(fx.ctx, apiaryID)
		require.NoError(t, err)
		for _, item := range items {
			if item.ID == id {
				return item.ObjectHeight
			}
		}
		t.Fatalf("obstacle %s is not listed", id)
		return nil
	}

	// ACT + ASSERT
	withoutHeight, err := fx.mutation.AddApiaryObstacle(fx.ctx, apiaryID, input)
	require.NoError(t, err)
	assert.Nil(t, savedHeight(withoutHeight.ID))

	input.ObjectHeight = &height
	created, err := fx.mutation.AddApiaryObstacle(fx.ctx, apiaryID, input)
	require.NoError(t, err)
	assert.Equal(t, &height, created.ObjectHeight)

	input.ObjectHeight = &newHeight
	_, err = fx.mutation.UpdateApiaryObstacle(fx.ctx, created.ID, input)
	require.NoError(t, err)
	assert.Equal(t, &newHeight, savedHeight(created.ID))

	// Clients opened before the release do not send the height
	input.ObjectHeight = nil
	_, err = fx.mutation.UpdateApiaryObstacle(fx.ctx, created.ID, input)
	require.NoError(t, err)
	assert.Equal(t, &newHeight, savedHeight(created.ID))
}
