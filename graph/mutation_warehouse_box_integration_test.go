//go:build integration
// +build integration

package graph

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createTestBoxSystem(t *testing.T, fx *schemaResolverFixture, name string) string {
	t.Helper()
	system, err := fx.mutation.CreateBoxSystem(fx.ctx, name)
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, query := range []string{
			"DELETE FROM box_spec_frame_sources WHERE box_spec_id IN (SELECT id FROM box_specs WHERE system_id=$1)",
			"DELETE FROM frame_spec_compatibility WHERE box_spec_id IN (SELECT id FROM box_specs WHERE system_id=$1)",
			"DELETE FROM frame_specs WHERE system_id=$1",
			"DELETE FROM box_specs WHERE system_id=$1",
			"DELETE FROM box_systems WHERE id=$1",
		} {
			_, err := fx.resolver.Db.Exec(query, system.ID)
			assert.NoError(t, err)
		}
	})
	return system.ID
}

func createHiveInSystem(t *testing.T, fx *schemaResolverFixture, systemID string, hiveType model.HiveType) string {
	t.Helper()
	hive, err := fx.mutation.AddHive(fx.ctx, model.HiveInput{
		ApiaryID: strconv.Itoa(fx.apiaryID), BoxCount: 1, FrameCount: 1, HiveType: &hiveType, BoxSystemID: &systemID,
	})
	require.NoError(t, err)
	return hive.ID
}

func addTestSection(t *testing.T, fx *schemaResolverFixture, hiveID string, boxType model.BoxType) string {
	t.Helper()
	box, err := fx.mutation.AddBox(fx.ctx, hiveID, 5, nil, boxType, nil)
	require.NoError(t, err)
	return *box.ID
}

func removeToWarehouse(t *testing.T, fx *schemaResolverFixture, boxID string) *model.WarehouseInventoryItem {
	t.Helper()
	_, err := fx.mutation.DeactivateBox(fx.ctx, boxID)
	require.NoError(t, err)
	item, err := fx.mutation.AdjustWarehouseBoxInventory(fx.ctx, boxID, 1)
	require.NoError(t, err)
	return item
}

func TestAdjustWarehouseBoxInventory(t *testing.T) {
	t.Parallel()

	t.Run("counts removed parts in the box system of the hive", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		systemID := createTestBoxSystem(t, fx, "Dadant")
		hiveID := createHiveInSystem(t, fx, systemID, model.HiveTypeVertical)

		for _, boxType := range []model.BoxType{
			model.BoxTypeDeep, model.BoxTypeSuper, model.BoxTypeRoof,
			model.BoxTypeBottom, model.BoxTypeQueenExcluder, model.BoxTypeHorizontalFeeder,
		} {
			key := fmt.Sprintf("BOX:%s:SYSTEM:%s", boxType, systemID)

			// ACT
			first := removeToWarehouse(t, fx, addTestSection(t, fx, hiveID, boxType))
			second := removeToWarehouse(t, fx, addTestSection(t, fx, hiveID, boxType))

			// ASSERT
			assert.Equal(t, key, first.Key)
			assert.Equal(t, 1, first.Count)
			assert.Equal(t, 2, second.Count)
			assert.Equal(t, 2, warehouseStock(t, fx)[key])
		}
		assert.Len(t, warehouseStock(t, fx), 6, "other systems must stay empty")
	})

	t.Run("uses the default system when the box and the hive have none", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)

		// ACT
		removeToWarehouse(t, fx, strconv.Itoa(fx.boxID))

		// ASSERT
		assert.Equal(t, map[string]int{langstrothDeepStockKey: 1}, warehouseStock(t, fx))
	})

	t.Run("follows a replaced system, also when harvesting", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		oldID, newID := createTestBoxSystem(t, fx, "Old"), createTestBoxSystem(t, fx, "New")
		hiveID := createHiveInSystem(t, fx, oldID, model.HiveTypeVertical)
		removed, harvested := addTestSection(t, fx, hiveID, model.BoxTypeSuper), addTestSection(t, fx, hiveID, model.BoxTypeSuper)
		_, err := fx.resolver.Db.Exec("INSERT INTO frames (user_id, box_id, position, type) VALUES ($1, $2, 0, 'EMPTY_COMB')", fx.userID, harvested)
		require.NoError(t, err)
		_, err = fx.mutation.DeactivateBoxSystem(fx.ctx, oldID, &newID)
		require.NoError(t, err)

		// ACT
		removeToWarehouse(t, fx, removed)
		_, err = fx.mutation.HarvestHoney(fx.ctx, model.HarvestHoneyInput{
			HiveID: hiveID, BoxIds: []string{harvested}, HarvestedOn: time.Now().UTC().Format("2006-01-02"),
		})

		// ASSERT
		require.NoError(t, err)
		assert.Equal(t, 2, warehouseStock(t, fx)["BOX:SUPER:SYSTEM:"+newID])
	})

	t.Run("counts a system with a linked box profile in its source", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		sourceID, linkedID := createTestBoxSystem(t, fx, "Source"), createTestBoxSystem(t, fx, "Linked")
		_, err := fx.mutation.SetBoxSystemBoxProfileSource(fx.ctx, linkedID, &sourceID)
		require.NoError(t, err)
		hiveID := createHiveInSystem(t, fx, linkedID, model.HiveTypeVertical)

		// ACT
		removeToWarehouse(t, fx, addTestSection(t, fx, hiveID, model.BoxTypeSuper))

		// ASSERT
		assert.Equal(t, map[string]int{"BOX:SUPER:SYSTEM:" + sourceID: 1}, warehouseStock(t, fx))
	})

	t.Run("counts nucs in the system that supplies their frames", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		systemID := createTestBoxSystem(t, fx, "Dadant") // takes frames from Langstroth
		hiveID := createHiveInSystem(t, fx, systemID, model.HiveTypeNucleus)
		var boxID string
		require.NoError(t, fx.resolver.Db.Get(&boxID, "SELECT id FROM boxes WHERE hive_id=$1 AND type='DEEP'", hiveID))

		// ACT
		removeToWarehouse(t, fx, boxID)

		// ASSERT
		assert.Equal(t, map[string]int{"BOX:NUCS:SYSTEM:1": 1}, warehouseStock(t, fx))
	})

	t.Run("counts horizontal hives without a system and skips entrances", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		hiveID := strconv.Itoa(fx.hiveID)

		// ACT
		removeToWarehouse(t, fx, addTestSection(t, fx, hiveID, model.BoxTypeLargeHorizontalSection))
		entrance := removeToWarehouse(t, fx, addTestSection(t, fx, hiveID, model.BoxTypeGate))

		// ASSERT
		assert.Nil(t, entrance)
		assert.Equal(t, map[string]int{"BOX:LARGE_HORIZONTAL_SECTION": 1}, warehouseStock(t, fx))
	})

	t.Run("never goes below zero and rejects boxes of other users", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		stranger := newSchemaResolverFixture(t, false)
		boxID := strconv.Itoa(fx.boxID)

		for _, step := range []struct{ delta, want int }{{-1, 0}, {1, 1}, {-1, 0}, {-1, 0}} {
			// ACT
			item, err := fx.mutation.AdjustWarehouseBoxInventory(fx.ctx, boxID, step.delta)

			// ASSERT
			require.NoError(t, err)
			assert.Equal(t, step.want, item.Count)
		}
		_, err := stranger.mutation.AdjustWarehouseBoxInventory(stranger.ctx, boxID, 1)
		require.ErrorContains(t, err, "section not found")
		assert.Empty(t, warehouseStock(t, stranger))
	})
}
