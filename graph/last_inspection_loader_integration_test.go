//go:build integration
// +build integration

package graph

import (
	"context"
	"strconv"
	"testing"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDataLoaderLastInspectionMatchesDirectQuery(t *testing.T) {
	t.Parallel()

	// ARRANGE
	db := setupTestDB(t)
	defer db.Close()

	userID := createTestUserID()
	otherUserID := createTestUserID()
	defer cleanupTestData(t, db, userID)
	defer cleanupTestData(t, db, otherUserID)

	apiaryID := createTestApiary(t, db, userID)
	inspected := createTestHive(t, db, userID, apiaryID)
	inspectedOnce := createTestHive(t, db, userID, apiaryID)
	notInspected := createTestHive(t, db, userID, apiaryID)

	insert := "INSERT INTO inspections (user_id, hive_id, data, added) VALUES ($1, $2, '{}', $3)"
	db.MustExec(insert, userID, inspected, "2026-03-05 10:00:00")
	db.MustExec(insert, userID, inspected, "2026-01-05 10:00:00")
	db.MustExec(insert, userID, inspectedOnce, "2026-02-05 10:00:00")
	db.MustExec(insert, otherUserID, inspected, "2026-06-05 10:00:00")
	db.MustExec(insert, otherUserID, notInspected, "2026-06-05 10:00:00")

	resolver := &hiveResolver{Resolver: &Resolver{Db: db}}
	directCtx := context.WithValue(context.Background(), "userID", userID)
	loaderCtx := context.WithValue(directCtx, LoadersKey, &Loaders{
		LastInspectionLoader: NewLastInspectionLoader(db),
	})

	want := "2026-03-05 10:00:00"
	wantOnce := "2026-02-05 10:00:00"
	for hiveID, expected := range map[int]*string{inspected: &want, inspectedOnce: &wantOnce, notInspected: nil} {
		hive := &model.Hive{ID: strconv.Itoa(hiveID)}

		// ACT
		direct, directErr := resolver.LastInspection(directCtx, hive)
		loaded, loadedErr := resolver.LastInspection(loaderCtx, hive)

		// ASSERT
		require.NoError(t, directErr)
		require.NoError(t, loadedErr)
		assert.Equal(t, expected, direct)
		assert.Equal(t, expected, loaded)
	}
}
