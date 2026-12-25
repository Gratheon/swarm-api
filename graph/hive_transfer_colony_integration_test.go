//go:build integration
// +build integration

package graph

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newColonyTransferFixture(t *testing.T) (*hiveTransferFixture, int) {
	t.Helper()
	fx := newHiveTransferFixture(t)
	scope := model.HiveTransferScopeColony
	fx.scope = &scope
	return fx, createTestQueen(t, fx.resolver.Db, fx.userID, fx.hiveID)
}

func (fx *hiveTransferFixture) accept(t *testing.T) *model.Hive {
	t.Helper()
	hive, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, fx.invite(t), fx.recipientApiaryID)
	require.NoError(t, err)
	require.NotNil(t, hive)
	return hive
}

func TestColonyTransfer(t *testing.T) {
	t.Parallel()

	t.Run("moves the queen, copies the history and leaves the hive to the sender", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx, familyID := newColonyTransferFixture(t)
		db := fx.resolver.Db
		boxID := createTestBox(t, db, fx.userID, fx.hiveID)
		left, right := createTestFrameSide(t, db, fx.userID), createTestFrameSide(t, db, fx.userID)
		createTestFrameWithSides(t, db, fx.userID, boxID, 0, left, right)
		earlierHiveID := createTestHive(t, db, fx.userID, fx.apiaryID)
		formerQueenID := createTestQueen(t, db, fx.userID, fx.hiveID)
		fx.exec(t, "UPDATE families SET active=FALSE WHERE id=$1", formerQueenID)
		var inspectionID int
		require.NoError(t, db.Get(&inspectionID, `INSERT INTO inspections (user_id, hive_id, data, added)
			VALUES ($1, $2, '{"boxes": [7]}', '2026-05-01') RETURNING id`, fx.userID, fx.hiveID))
		inspectionKey := "inspection:" + strconv.Itoa(inspectionID)
		fx.exec(t, "INSERT INTO treatments (user_id, hive_id, box_id, family_id, type) VALUES ($1, $2, $3, $4, 'oxalic'), ($1, $5, NULL, $4, 'thymol'), ($1, $2, NULL, $6, 'formic')",
			fx.userID, fx.hiveID, boxID, familyID, earlierHiveID, formerQueenID)
		fx.exec(t, "INSERT INTO family_moves (user_id, family_id, from_hive_id, to_hive_id, moved_at) VALUES ($1, $2, $3, $4, '2026-04-01')", fx.userID, familyID, earlierHiveID, fx.hiveID)
		fx.exec(t, "INSERT INTO honey_harvests (user_id, hive_id, harvested_on, frame_count) VALUES ($1, $2, '2026-07-01', 3)", fx.userID, fx.hiveID)
		fx.exec(t, `INSERT INTO hive_logs (user_id, hive_id, action, title, dedupe_key, created_at, active) VALUES
			($1, $2, 'INSPECTION', 'inspected', $3, '2026-05-01', TRUE),
			($1, $2, 'NOTE', 'note', 'lineage:1', '2026-06-01', TRUE),
			($1, $2, 'NOTE', 'deleted', NULL, '2026-06-02', FALSE)`, fx.userID, fx.hiveID, inspectionKey)
		fx.exec(t, "INSERT INTO hive_placements (user_id, apiary_id, hive_id) VALUES ($1, $2, $3)", fx.userID, fx.apiaryID, fx.hiveID)
		fx.exec(t, "INSERT INTO devices (user_id, name, type, api_token, hive_id, box_id) VALUES ($1, 'scale', 'IOT_SENSOR', $2, $3, $4)", fx.userID, "token-"+fx.userID, fx.hiveID, boxID)
		t.Cleanup(func() { db.Exec("DELETE FROM devices WHERE user_id=$1", fx.userID) })
		recipientHiveID := createTestHive(t, db, fx.recipientID, 0)
		fx.exec(t, "UPDATE hives SET hive_number=7 WHERE id=$1", recipientHiveID)

		// ACT
		hive := fx.accept(t)

		// ASSERT
		newHiveID, err := strconv.Atoi(hive.ID)
		require.NoError(t, err)
		require.NotEqual(t, fx.hiveID, newHiveID)
		assert.Equal(t, fx.recipientApiaryID, strconv.Itoa(hive.ApiaryID))
		assert.Equal(t, 8, *hive.HiveNumber)

		// The new hive is ready for use: a section with frames, a roof and a bottom
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM boxes WHERE hive_id=$1 AND user_id=$2 AND type='ROOF' AND position=1", newHiveID, fx.recipientID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM boxes WHERE hive_id=$1 AND user_id=$2 AND type='BOTTOM' AND position=-1", newHiveID, fx.recipientID))
		assert.Equal(t, 10, fx.count(t, `SELECT COUNT(DISTINCT f.position) FROM boxes b
			INNER JOIN frames f ON f.box_id = b.id AND f.user_id = b.user_id AND f.frame_spec_id IS NOT NULL
			INNER JOIN frames_sides l ON l.id = f.left_id AND l.user_id = b.user_id
			INNER JOIN frames_sides r ON r.id = f.right_id AND r.user_id = b.user_id AND r.id <> l.id
			WHERE b.hive_id=$1 AND b.user_id=$2 AND b.type='DEEP' AND b.box_spec_id IS NOT NULL`, newHiveID, fx.recipientID))

		// Queen with treatments and moves
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM families WHERE id=$1 AND hive_id=$2 AND user_id=$3 AND active", familyID, newHiveID, fx.recipientID))
		assert.Equal(t, 2, fx.count(t, "SELECT COUNT(*) FROM treatments WHERE family_id=$1 AND hive_id=$2 AND box_id IS NULL AND user_id=$3", familyID, newHiveID, fx.recipientID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM family_moves WHERE family_id=$1 AND from_hive_id=$2 AND to_hive_id=$3 AND user_id=$4", familyID, earlierHiveID, newHiveID, fx.recipientID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM family_moves WHERE family_id=$1 AND from_hive_id IS NULL AND to_hive_id=$2 AND user_id=$3 AND move_type='TRANSFERRED'", familyID, newHiveID, fx.recipientID))
		assert.Zero(t, fx.count(t, "SELECT COUNT(*) FROM family_moves WHERE family_id=$1 AND user_id=$2", familyID, fx.userID))

		// Copies of inspections and of the log keep their dates
		var copiedID int
		require.NoError(t, db.Get(&copiedID, `SELECT id FROM inspections WHERE hive_id=$1 AND user_id=$2 AND data='{"boxes": [7]}' AND added='2026-05-01'`, newHiveID, fx.recipientID))
		assert.NotEqual(t, inspectionID, copiedID)
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM hive_logs WHERE hive_id=$1 AND user_id=$2 AND title='inspected' AND created_at='2026-05-01' AND dedupe_key=$3", newHiveID, fx.recipientID, "inspection:"+strconv.Itoa(copiedID)))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM hive_logs WHERE hive_id=$1 AND user_id=$2 AND title='note' AND dedupe_key IS NULL", newHiveID, fx.recipientID))
		assert.Equal(t, 3, fx.count(t, "SELECT COUNT(*) FROM hive_logs WHERE hive_id=$1 AND user_id=$2", newHiveID, fx.recipientID))

		// The sender keeps the hive with its history, only the colony is gone
		senderView, err := fx.query.Hive(fx.ctx, fx.hive)
		require.NoError(t, err)
		require.NotNil(t, senderView)
		for table, want := range map[string]int{
			"boxes": 1, "inspections": 1, "honey_harvests": 1, "hive_placements": 1, "devices": 1, "hive_logs": 4, "treatments": 1, "families": 1,
		} {
			assert.Equal(t, want, fx.count(t, "SELECT COUNT(*) FROM "+table+" WHERE hive_id=$1 AND user_id=$2", fx.hiveID, fx.userID), table)
		}
		assert.Zero(t, fx.count(t, "SELECT COUNT(*) FROM families WHERE hive_id=$1 AND active", fx.hiveID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM frames WHERE box_id=$1 AND user_id=$2", boxID, fx.userID))
		recipientView, err := fx.query.Hive(fx.recipientCtx, fx.hive)
		require.NoError(t, err)
		assert.Nil(t, recipientView)

		transfers, err := fx.query.HiveTransfers(fx.ctx)
		require.NoError(t, err)
		require.Len(t, transfers, 1)
		assert.Equal(t, model.HiveTransferScopeColony, transfers[0].Scope)
		assert.Equal(t, fx.hive, transfers[0].HiveID)

		fx.waitForServices(t)
		assert.Nil(t, fx.services.payload("transfer-hive-media"))
		media := fx.services.payload("copy-inspection-media").(model.HiveTransferMedia)
		assert.Equal(t, newHiveID, media.HiveID)
		assert.Equal(t, []model.InspectionCopy{{FromID: inspectionID, ToID: copiedID}}, media.InspectionCopies)
		assert.Equal(t, []string{fx.userID, fx.recipientID}, []string{strconv.Itoa(media.FromUserID), strconv.Itoa(media.ToUserID)})
		for _, mail := range []string{"hive-transfer-invitation", "hive-transfer-accepted"} {
			assert.Equal(t, model.HiveTransferScopeColony, fx.services.payload(mail).(map[string]interface{})["scope"], mail)
		}
	})

	t.Run("both the received and the emptied hive can be transferred further", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx, _ := newColonyTransferFixture(t)
		fx.exec(t, "INSERT INTO inspections (user_id, hive_id, data) VALUES ($1, $2, '{}')", fx.userID, fx.hiveID)
		received := fx.accept(t)
		fx.waitForServices(t)

		// ACT
		_, err := fx.mutation.CreateHiveTransfer(fx.recipientCtx, received.ID, "third@example.com", nil)
		require.NoError(t, err)
		returned, err := fx.mutation.AcceptHiveTransfer(fx.ctx, fx.services.token(t), strconv.Itoa(fx.apiaryID))
		require.NoError(t, err)
		fx.scope = nil
		emptied := fx.accept(t)

		// ASSERT
		assert.Equal(t, received.ID, returned.ID)
		assert.Equal(t, fx.hive, emptied.ID)
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM inspections WHERE hive_id=$1 AND user_id=$2", received.ID, fx.userID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM inspections WHERE hive_id=$1 AND user_id=$2", fx.hiveID, fx.recipientID))
	})

	t.Run("requires a queen when sent and when accepted", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx, familyID := newColonyTransferFixture(t)
		token := fx.invite(t)
		preview, err := fx.query.HiveTransferPreview(fx.recipientCtx, token)
		require.NoError(t, err)
		require.NotNil(t, preview)
		assert.Equal(t, model.HiveTransferScopeColony, preview.Scope)
		assert.Equal(t, "Test Queen", *preview.QueenName)

		// ACT
		fx.exec(t, "UPDATE families SET hive_id=NULL WHERE id=$1", familyID)

		// ASSERT
		preview, err = fx.query.HiveTransferPreview(fx.recipientCtx, token)
		require.NoError(t, err)
		assert.Nil(t, preview)
		_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)
		assert.EqualError(t, err, "transfer is expired or already used")
		transfers, err := fx.query.HiveTransfers(fx.ctx)
		require.NoError(t, err)
		_, err = fx.mutation.CancelHiveTransfer(fx.ctx, transfers[0].ID)
		require.NoError(t, err)
		_, err = fx.mutation.CreateHiveTransfer(fx.ctx, fx.hive, fx.email, fx.scope)
		assert.EqualError(t, err, "hive has no queen, only the whole hive can be transferred")
	})

	t.Run("respects the plan limit and changes nothing on refusal", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx, familyID := newColonyTransferFixture(t)
		token := fx.invite(t)
		apiaryID, _ := strconv.Atoi(fx.recipientApiaryID)
		for i := 0; i < 3; i++ {
			createTestHive(t, fx.resolver.Db, fx.recipientID, apiaryID)
		}

		// ACT
		_, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)

		// ASSERT
		assert.EqualError(t, err, "hive limit reached for free plan (3)")
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM families WHERE id=$1 AND hive_id=$2 AND user_id=$3", familyID, fx.hiveID, fx.userID))

		upgraded := context.WithValue(fx.recipientCtx, "billingPlan", "hobbyist") //nolint:staticcheck // resolvers read this key
		_, err = fx.mutation.AcceptHiveTransfer(upgraded, token, fx.recipientApiaryID)
		assert.NoError(t, err)

		// image-splitter requires the list even if there were no inspections, otherwise the call is retried forever
		fx.waitForServices(t)
		payload, err := json.Marshal(fx.services.payload("copy-inspection-media"))
		require.NoError(t, err)
		assert.Contains(t, string(payload), `"inspectionCopies":[]`)
	})

	t.Run("photos are copied later if image-splitter is down", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx, _ := newColonyTransferFixture(t)
		fx.exec(t, "INSERT INTO inspections (user_id, hive_id, data) VALUES ($1, $2, '{}')", fx.userID, fx.hiveID)
		fx.services.setFailure("copy-inspection-media", errors.New("connection refused"))
		received := fx.accept(t)
		fx.waitForServices(t)
		fx.services.setFailure("copy-inspection-media", nil)

		// ACT
		pending, err := (&model.HiveTransfer{Db: fx.resolver.Db}).ListPendingMedia(context.Background())
		require.NoError(t, err)
		for _, item := range pending {
			if strconv.Itoa(item.Media.HiveID) == received.ID {
				fx.resolver.syncHiveTransferMedia(context.Background(), item)
			}
		}

		// ASSERT
		media, ok := fx.services.payload("copy-inspection-media").(model.HiveTransferMedia)
		require.True(t, ok)
		assert.Len(t, media.InspectionCopies, 1)
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM hive_transfers WHERE hive_id=$1 AND media_synced_at IS NOT NULL", fx.hiveID))
	})
}

// Not parallel: it changes a table that other tests use
func TestColonyTransferRollsBackIfLateStepFails(t *testing.T) {
	// ARRANGE
	fx, familyID := newColonyTransferFixture(t)
	fx.exec(t, "INSERT INTO inspections (user_id, hive_id, data) VALUES ($1, $2, '{}')", fx.userID, fx.hiveID)
	token := fx.invite(t)
	// The log is written last, and this constraint only concerns this recipient
	constraint := "colony_test_" + fx.recipientID
	fx.exec(t, "ALTER TABLE hive_logs ADD CONSTRAINT "+constraint+" CHECK (user_id <> "+fx.recipientID+") NOT VALID")
	drop := func() { fx.resolver.Db.Exec("ALTER TABLE hive_logs DROP CONSTRAINT IF EXISTS " + constraint) }
	t.Cleanup(drop)

	// ACT
	_, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)

	// ASSERT
	require.Error(t, err)
	assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM families WHERE id=$1 AND hive_id=$2 AND user_id=$3", familyID, fx.hiveID, fx.userID))
	for _, table := range []string{"hives", "boxes", "frames", "inspections", "families"} {
		assert.Zero(t, fx.count(t, "SELECT COUNT(*) FROM "+table+" WHERE user_id=$1", fx.recipientID), table)
	}
	drop()
	_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)
	assert.NoError(t, err)
}
