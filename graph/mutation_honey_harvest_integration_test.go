//go:build integration
// +build integration

package graph

import (
	"strconv"
	"testing"
	"time"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	langstrothDeepStockKey       = "BOX:DEEP:SYSTEM:1"
	langstrothDeepCombStockKey   = "FRAME_SPEC:7"
	langstrothDeepFeederStockKey = "FRAME_SPEC:13"
)

func warehouseStock(t *testing.T, fx *schemaResolverFixture) map[string]int {
	t.Helper()
	items, err := fx.query.WarehouseInventory(fx.ctx)
	require.NoError(t, err)
	stock := map[string]int{}
	for _, item := range items {
		if item.Count > 0 {
			stock[item.Key] = item.Count
		}
	}
	return stock
}

func activeFrameCount(t *testing.T, fx *schemaResolverFixture) int {
	t.Helper()
	var count int
	require.NoError(t, fx.resolver.Db.Get(&count, "SELECT COUNT(*) FROM frames WHERE user_id=$1 AND active=TRUE", fx.userID))
	return count
}

func TestHarvestHoney(t *testing.T) {
	t.Parallel()
	today := time.Now().UTC().Format("2006-01-02")

	t.Run("takes a whole section to the warehouse", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true) // has one comb frame already
		addTypedFrames(t, fx, model.FrameTypeFoundation, model.FrameTypeFeeder)
		boxID, hiveID := strconv.Itoa(fx.boxID), strconv.Itoa(fx.hiveID)
		day := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")

		// ACT
		harvest, err := fx.mutation.HarvestHoney(fx.ctx, model.HarvestHoneyInput{
			HiveID: hiveID, BoxIds: []string{boxID}, HarvestedOn: day, HoneyKg: ptr(12.5),
		})

		// ASSERT
		require.NoError(t, err)
		assert.Equal(t, 2, harvest.FrameCount, "feeder is not a harvested frame")
		assert.Equal(t, day, harvest.HarvestedOn)
		assert.Equal(t, 12.5, *harvest.HoneyKg)
		assert.Equal(t, "Test Apiary", *harvest.ApiaryName)
		assert.Equal(t, map[string]int{
			langstrothDeepStockKey: 1, langstrothDeepCombStockKey: 2, langstrothDeepFeederStockKey: 1,
		}, warehouseStock(t, fx))
		assert.Zero(t, activeFrameCount(t, fx))
		box, err := (&model.Box{Db: fx.resolver.Db, UserID: fx.userID}).Get(boxID)
		require.NoError(t, err)
		assert.Nil(t, box)

		logs, err := fx.query.HiveLogs(fx.ctx, hiveID, nil)
		require.NoError(t, err)
		require.Len(t, logs, 2)
		assert.Equal(t, "Frames: 2. Honey: 12.5 kg.", *logs[1].Details)
		assert.Contains(t, logs[1].CreatedAt, day)

		// Repeating the same request must not count the stock twice
		_, err = fx.mutation.HarvestHoney(fx.ctx, model.HarvestHoneyInput{HiveID: hiveID, BoxIds: []string{boxID}, HarvestedOn: day})
		require.ErrorContains(t, err, "section not found")
		assert.Equal(t, 1, warehouseStock(t, fx)[langstrothDeepStockKey])
	})

	t.Run("takes separate frames, then weighs and deletes the harvest", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		stranger := newSchemaResolverFixture(t, false)
		ids := addTypedFrames(t, fx, model.FrameTypeEmptyComb, model.FrameTypeEmptyComb)
		hiveID := strconv.Itoa(fx.hiveID)

		// ACT
		harvest, err := fx.mutation.HarvestHoney(fx.ctx, model.HarvestHoneyInput{HiveID: hiveID, FrameIds: ids, HarvestedOn: today})

		// ASSERT
		require.NoError(t, err)
		assert.Equal(t, 2, harvest.FrameCount)
		assert.Nil(t, harvest.HoneyKg)
		assert.Equal(t, map[string]int{langstrothDeepCombStockKey: 2}, warehouseStock(t, fx))
		assert.Equal(t, 1, activeFrameCount(t, fx))

		_, err = stranger.mutation.SetHoneyHarvestWeight(stranger.ctx, harvest.ID, ptr(1.0))
		require.ErrorContains(t, err, "not found")
		deleted, err := stranger.mutation.DeleteHoneyHarvest(stranger.ctx, harvest.ID)
		require.NoError(t, err)
		assert.False(t, deleted)
		_, err = fx.mutation.SetHoneyHarvestWeight(fx.ctx, harvest.ID, ptr(-1.0))
		require.Error(t, err)

		weighed, err := fx.mutation.SetHoneyHarvestWeight(fx.ctx, harvest.ID, ptr(4.25))
		require.NoError(t, err)
		assert.Equal(t, 4.25, *weighed.HoneyKg)
		logs, err := fx.query.HiveLogs(fx.ctx, hiveID, nil)
		require.NoError(t, err)
		assert.Equal(t, "Frames: 2. Honey: 4.25 kg.", *logs[0].Details)

		listed, err := fx.query.HoneyHarvests(fx.ctx, &hiveID)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, weighed, listed[0])
		others, err := stranger.query.HoneyHarvests(stranger.ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, others)

		deleted, err = fx.mutation.DeleteHoneyHarvest(fx.ctx, harvest.ID)
		require.NoError(t, err)
		assert.True(t, deleted)
		listed, err = fx.query.HoneyHarvests(fx.ctx, nil)
		require.NoError(t, err)
		assert.Empty(t, listed)
		logs, err = fx.query.HiveLogs(fx.ctx, hiveID, nil)
		require.NoError(t, err)
		assert.Len(t, logs, 1)
	})

	t.Run("rejects invalid harvests without changing anything", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newSchemaResolverFixture(t, true)
		stranger := newSchemaResolverFixture(t, true)
		feeder := addTypedFrames(t, fx, model.FrameTypeFeeder)[0]
		hiveID, boxID, frameID := strconv.Itoa(fx.hiveID), strconv.Itoa(fx.boxID), strconv.Itoa(fx.frameID)
		strangerFrame, strangerBox := strconv.Itoa(stranger.frameID), strconv.Itoa(stranger.boxID)

		for name, input := range map[string]model.HarvestHoneyInput{
			"nothing selected":  {HiveID: hiveID, HarvestedOn: today},
			"feeder frame":      {HiveID: hiveID, FrameIds: []string{frameID, feeder}, HarvestedOn: today},
			"frame of stranger": {HiveID: hiveID, FrameIds: []string{frameID, strangerFrame}, HarvestedOn: today},
			"box of stranger":   {HiveID: hiveID, BoxIds: []string{boxID, strangerBox}, HarvestedOn: today},
			"hive of stranger":  {HiveID: strconv.Itoa(stranger.hiveID), BoxIds: []string{strangerBox}, HarvestedOn: today},
			"bad date":          {HiveID: hiveID, BoxIds: []string{boxID}, HarvestedOn: "25.12.2026"},
			"future date":       {HiveID: hiveID, BoxIds: []string{boxID}, HarvestedOn: time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")},
			"too much honey":    {HiveID: hiveID, BoxIds: []string{boxID}, HarvestedOn: today, HoneyKg: ptr(1001.0)},
		} {
			_, err := fx.mutation.HarvestHoney(fx.ctx, input)
			assert.Error(t, err, name)
		}

		// ASSERT
		assert.Equal(t, 2, activeFrameCount(t, fx))
		assert.Empty(t, warehouseStock(t, fx))
	})

	t.Run("keeps the body of a horizontal hive", func(t *testing.T) {
		t.Parallel()

		fx := newSchemaResolverFixture(t, true)
		_, err := fx.resolver.Db.Exec("UPDATE hives SET hive_type='HORIZONTAL' WHERE id=$1", fx.hiveID)
		require.NoError(t, err)
		hiveID := strconv.Itoa(fx.hiveID)

		_, err = fx.mutation.HarvestHoney(fx.ctx, model.HarvestHoneyInput{HiveID: hiveID, BoxIds: []string{strconv.Itoa(fx.boxID)}, HarvestedOn: today})
		require.ErrorContains(t, err, "vertical")

		harvest, err := fx.mutation.HarvestHoney(fx.ctx, model.HarvestHoneyInput{HiveID: hiveID, FrameIds: []string{strconv.Itoa(fx.frameID)}, HarvestedOn: today})
		require.NoError(t, err)
		assert.Equal(t, 1, harvest.FrameCount)
	})
}
