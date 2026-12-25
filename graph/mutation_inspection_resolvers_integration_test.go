//go:build integration
// +build integration

package graph

import (
	"testing"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddInspectionWithPastDate(t *testing.T) {
	t.Parallel()

	// ARRANGE
	fx := newSchemaResolverFixture(t, true)
	added := "2026-03-19T12:00:00.000Z"

	// ACT
	created, err := fx.mutation.AddInspection(fx.ctx, model.InspectionInput{
		HiveID: fx.hiveID,
		Data:   "{}",
		Added:  &added,
	})

	// ASSERT
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, "2026-03-19 12:00:00", created.Added)
}
