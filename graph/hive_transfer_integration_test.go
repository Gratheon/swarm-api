//go:build integration
// +build integration

package graph

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Gratheon/swarm-api/graph/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeServices struct {
	mu       sync.Mutex
	fail     map[string]error
	payloads map[string]interface{}
}

func (f *fakeServices) Call(_ context.Context, _ string, action string, payload interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail[action]; err != nil {
		return err
	}
	f.payloads[action] = payload
	return nil
}

func (f *fakeServices) payload(action string) interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.payloads[action]
}

func (f *fakeServices) setFailure(action string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[action] = err
}

func (f *fakeServices) token(t *testing.T) string {
	t.Helper()
	invitation, ok := f.payload("hive-transfer-invitation").(map[string]interface{})
	require.True(t, ok, "invitation was not sent")
	return invitation["token"].(string)
}

type hiveTransferFixture struct {
	*schemaResolverFixture
	services          *fakeServices
	scope             *model.HiveTransferScope
	recipientID       string
	recipientCtx      context.Context
	recipientApiaryID string
	hive              string
	email             string
}

func newHiveTransferFixture(t *testing.T) *hiveTransferFixture {
	t.Helper()
	fx := &hiveTransferFixture{schemaResolverFixture: newSchemaResolverFixture(t, false)}
	db := fx.resolver.Db
	fx.services = &fakeServices{fail: map[string]error{}, payloads: map[string]interface{}{}}
	fx.resolver.Services = fx.services
	fx.recipientID = createTestUserID()
	t.Cleanup(func() { cleanupTestData(t, db, fx.recipientID) })
	fx.email = "recipient-" + fx.recipientID + "@example.com"
	fx.recipientCtx = context.WithValue(context.Background(), "userID", fx.recipientID) //nolint:staticcheck // resolvers read this key
	fx.recipientApiaryID = strconv.Itoa(createTestApiary(t, db, fx.recipientID))
	fx.apiaryID = createTestApiary(t, db, fx.userID)
	fx.hiveID = createTestHive(t, db, fx.userID, fx.apiaryID)
	fx.hive = strconv.Itoa(fx.hiveID)
	return fx
}

func (fx *hiveTransferFixture) exec(t *testing.T, query string, args ...interface{}) {
	t.Helper()
	_, err := fx.resolver.Db.Exec(query, args...)
	require.NoError(t, err)
}

func (fx *hiveTransferFixture) count(t *testing.T, query string, args ...interface{}) int {
	t.Helper()
	var count int
	require.NoError(t, fx.resolver.Db.Get(&count, query, args...))
	return count
}

func (fx *hiveTransferFixture) invite(t *testing.T) string {
	t.Helper()
	_, err := fx.mutation.CreateHiveTransfer(fx.ctx, fx.hive, fx.email, fx.scope)
	require.NoError(t, err)
	return fx.services.token(t)
}

// waitForServices waits for the calls made after the commit. The mail is the last one.
func (fx *hiveTransferFixture) waitForServices(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { return fx.services.payload("hive-transfer-accepted") != nil }, 5*time.Second, 20*time.Millisecond)
}

func TestHiveTransfer(t *testing.T) {
	t.Parallel()

	t.Run("moves the hive with its history and leaves nothing to the sender", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newHiveTransferFixture(t)
		db := fx.resolver.Db
		boxID := createTestBox(t, db, fx.userID, fx.hiveID)
		left, right := createTestFrameSide(t, db, fx.userID), createTestFrameSide(t, db, fx.userID)
		createTestFrameWithSides(t, db, fx.userID, boxID, 0, left, right)
		familyID := createTestQueen(t, db, fx.userID, fx.hiveID)
		otherHiveID := createTestHive(t, db, fx.userID, fx.apiaryID)
		otherBoxID := createTestBox(t, db, fx.userID, otherHiveID)
		formerQueenID := createTestQueen(t, db, fx.userID, otherHiveID)
		fx.exec(t, "INSERT INTO inspections (user_id, hive_id, data) VALUES ($1, $2, '{}')", fx.userID, fx.hiveID)
		fx.exec(t, "INSERT INTO treatments (user_id, hive_id, family_id, type) VALUES ($1, $2, $3, 'oxalic'), ($1, $2, $4, 'formic')", fx.userID, fx.hiveID, familyID, formerQueenID)
		fx.exec(t, "INSERT INTO family_moves (user_id, family_id, to_hive_id) VALUES ($1, $2, $3)", fx.userID, familyID, fx.hiveID)
		fx.exec(t, "INSERT INTO honey_harvests (user_id, hive_id, harvested_on, frame_count) VALUES ($1, $2, '2026-07-01', 3)", fx.userID, fx.hiveID)
		fx.exec(t, "INSERT INTO hive_logs (user_id, hive_id, action, title, dedupe_key) VALUES ($1, $2, 'NOTE', 'mine', 'same-key')", fx.userID, fx.hiveID)
		recipientHiveID := createTestHive(t, db, fx.recipientID, 0)
		fx.exec(t, "INSERT INTO hive_logs (user_id, hive_id, action, title, dedupe_key) VALUES ($1, $2, 'NOTE', 'theirs', 'same-key')", fx.recipientID, recipientHiveID)
		fx.exec(t, "INSERT INTO hive_placements (user_id, apiary_id, hive_id) VALUES ($1, $2, $3)", fx.userID, fx.apiaryID, fx.hiveID)
		fx.exec(t, "INSERT INTO devices (user_id, name, type, api_token, hive_id, box_id) VALUES ($1, 'scale', 'IOT_SENSOR', $2, $3, $4)", fx.userID, "token-"+fx.userID, fx.hiveID, boxID)
		t.Cleanup(func() { db.Exec("DELETE FROM devices WHERE user_id=$1", fx.userID) })
		token := fx.invite(t)

		// ACT
		hive, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)

		// ASSERT
		require.NoError(t, err)
		require.NotNil(t, hive)
		assert.Equal(t, fx.hive, hive.ID)
		assert.Equal(t, fx.recipientApiaryID, strconv.Itoa(hive.ApiaryID))

		for table, want := range map[string]int{
			"boxes": 1, "families": 1, "inspections": 1, "treatments": 2, "honey_harvests": 1, "hive_logs": 2,
		} {
			assert.Equal(t, want, fx.count(t, "SELECT COUNT(*) FROM "+table+" WHERE hive_id=$1 AND user_id=$2", fx.hiveID, fx.recipientID), table)
		}
		for _, table := range []string{"boxes", "families", "inspections", "honey_harvests", "hive_logs", "hive_placements", "devices"} {
			assert.Zero(t, fx.count(t, "SELECT COUNT(*) FROM "+table+" WHERE hive_id=$1 AND user_id=$2", fx.hiveID, fx.userID), table)
		}
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM frames WHERE box_id=$1 AND user_id=$2", boxID, fx.recipientID))
		assert.Equal(t, 2, fx.count(t, "SELECT COUNT(*) FROM frames_sides WHERE id IN ($1, $2) AND user_id=$3", left, right, fx.recipientID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM family_moves WHERE family_id=$1 AND user_id=$2", familyID, fx.recipientID))

		// The device stays with the sender, but no longer reports for the hive
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM devices WHERE user_id=$1 AND hive_id IS NULL AND box_id IS NULL AND active", fx.userID))
		// Neighbour data of the sender is untouched
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM boxes WHERE id=$1 AND user_id=$2", otherBoxID, fx.userID))
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM treatments WHERE family_id=$1 AND user_id=$2", formerQueenID, fx.userID))

		senderView, err := fx.query.Hive(fx.ctx, fx.hive)
		require.NoError(t, err)
		assert.Nil(t, senderView)
		transfers, err := fx.query.HiveTransfers(fx.ctx)
		require.NoError(t, err)
		require.Len(t, transfers, 1)
		assert.Equal(t, model.HiveTransferStatusAccepted, transfers[0].Status)

		require.Eventually(t, func() bool { return fx.services.payload("transfer-hive-media") != nil }, 5*time.Second, 20*time.Millisecond)
		media := fx.services.payload("transfer-hive-media").(model.HiveTransferMedia)
		assert.Equal(t, []int{left, right}, media.FrameSideIDs)
		assert.Equal(t, []int{boxID}, media.BoxIDs)
		assert.Len(t, media.InspectionIDs, 1)
		assert.Empty(t, media.InspectionCopies)
		assert.Equal(t, fx.userID, strconv.Itoa(media.FromUserID))
		assert.Equal(t, fx.recipientID, strconv.Itoa(media.ToUserID))

		_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)
		assert.EqualError(t, err, "transfer is expired or already used")
	})

	t.Run("copies custom box systems and reuses the copy for the next hive", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newHiveTransferFixture(t)
		db := fx.resolver.Db
		for _, userID := range []string{fx.userID, fx.recipientID} {
			t.Cleanup(func() { db.Exec("DELETE FROM box_systems WHERE user_id=$1", userID) })
		}
		profile, err := (&model.BoxSystem{Db: db, UserID: fx.userID}).Create("Profile")
		require.NoError(t, err)
		system, err := (&model.BoxSystem{Db: db, UserID: fx.userID}).Create("Mine")
		require.NoError(t, err)
		fx.exec(t, "UPDATE box_systems SET box_profile_source_system_id=$1 WHERE id=$2", profile.ID, system.ID)
		fx.exec(t, "UPDATE box_spec_frame_sources SET frame_source_system_id=$1 WHERE box_spec_id IN (SELECT id FROM box_specs WHERE system_id=$2)", system.ID, system.ID)

		transferNewHive := func() int {
			hiveID := createTestHive(t, db, fx.userID, fx.apiaryID)
			boxID := createTestBox(t, db, fx.userID, hiveID)
			frames := createTestFrames(t, db, fx.userID, boxID, 1)
			fx.exec(t, "UPDATE hives SET box_system_id=$1 WHERE id=$2", system.ID, hiveID)
			fx.exec(t, "UPDATE boxes SET box_system_id=$1, box_spec_id=(SELECT id FROM box_specs WHERE system_id=$1 AND legacy_box_type='DEEP') WHERE id=$2", system.ID, boxID)
			fx.exec(t, "UPDATE frames SET frame_spec_id=(SELECT id FROM frame_specs WHERE system_id=$1 AND frame_type='EMPTY_COMB' LIMIT 1) WHERE id=$2", system.ID, frames[0])
			fx.hive = strconv.Itoa(hiveID)

			// ACT
			_, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, fx.invite(t), fx.recipientApiaryID)
			require.NoError(t, err)
			return hiveID
		}
		firstHiveID := transferNewHive()
		secondHiveID := transferNewHive()

		// ASSERT
		for _, hiveID := range []int{firstHiveID, secondHiveID} {
			assert.Equal(t, 1, fx.count(t, `SELECT COUNT(*) FROM hives h
				INNER JOIN box_systems s ON s.id = h.box_system_id AND s.user_id = h.user_id AND s.name = 'Mine'
				INNER JOIN box_systems p ON p.id = s.box_profile_source_system_id AND p.user_id = h.user_id
				INNER JOIN boxes b ON b.hive_id = h.id AND b.box_system_id = s.id
				INNER JOIN box_specs bs ON bs.id = b.box_spec_id AND bs.system_id = s.id AND bs.legacy_box_type = 'DEEP'
				INNER JOIN box_spec_frame_sources src ON src.box_spec_id = bs.id AND src.frame_source_system_id = s.id
				INNER JOIN frames f ON f.box_id = b.id
				INNER JOIN frame_specs fs ON fs.id = f.frame_spec_id AND fs.system_id = s.id
				INNER JOIN frame_spec_compatibility c ON c.box_spec_id = bs.id AND c.frame_spec_id = fs.id
				WHERE h.id=$1 AND h.user_id=$2`, hiveID, fx.recipientID))
		}
		assert.Equal(t, 2, fx.count(t, "SELECT COUNT(*) FROM box_systems WHERE user_id=$1", fx.recipientID))
		assert.Equal(t, 2, fx.count(t, "SELECT COUNT(*) FROM box_systems WHERE user_id=$1", fx.userID))
	})

	t.Run("renumbers the hive only when the number is taken", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newHiveTransferFixture(t)
		ownHiveID := createTestHive(t, fx.resolver.Db, fx.recipientID, 0)
		fx.exec(t, "UPDATE hives SET hive_number=7 WHERE id IN ($1, $2)", fx.hiveID, ownHiveID)

		// ACT
		hive, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, fx.invite(t), fx.recipientApiaryID)

		// ASSERT
		require.NoError(t, err)
		assert.Equal(t, 8, *hive.HiveNumber)
	})

	t.Run("rejects wrong people and places", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newHiveTransferFixture(t)

		// ACT + ASSERT
		_, err := fx.mutation.CreateHiveTransfer(fx.recipientCtx, fx.hive, fx.email, nil)
		assert.EqualError(t, err, "hive not found")
		_, err = fx.mutation.CreateHiveTransfer(fx.ctx, fx.hive, "Name <a@example.com>", nil)
		assert.EqualError(t, err, "invalid email")

		token := fx.invite(t)
		_, err = fx.mutation.CreateHiveTransfer(fx.ctx, fx.hive, fx.email, nil)
		assert.EqualError(t, err, "hive already has a pending transfer")
		_, err = fx.mutation.AcceptHiveTransfer(fx.ctx, token, strconv.Itoa(fx.apiaryID))
		assert.EqualError(t, err, "you already own this hive")
		_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, strconv.Itoa(fx.apiaryID))
		assert.EqualError(t, err, "apiary not found")
		_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token+"x", fx.recipientApiaryID)
		assert.EqualError(t, err, "transfer is expired or already used")

		// Billing limit of the recipient: the free plan has 3 hives. The invitation survives the refusal.
		for i := 0; i < 3; i++ {
			apiaryID, _ := strconv.Atoi(fx.recipientApiaryID)
			createTestHive(t, fx.resolver.Db, fx.recipientID, apiaryID)
		}
		_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)
		assert.EqualError(t, err, "hive limit reached for free plan (3)")
		preview, err := fx.query.HiveTransferPreview(fx.recipientCtx, token)
		require.NoError(t, err)
		assert.NotNil(t, preview)
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM hives WHERE id=$1 AND user_id=$2", fx.hiveID, fx.userID))
	})

	t.Run("closed and expired links do not work", func(t *testing.T) {
		t.Parallel()

		close := map[string]func(fx *hiveTransferFixture, token string){
			"cancelled": func(fx *hiveTransferFixture, _ string) {
				transfers, _ := fx.query.HiveTransfers(fx.ctx)
				foreign, _ := fx.mutation.CancelHiveTransfer(fx.recipientCtx, transfers[0].ID)
				assert.False(t, foreign)
				done, err := fx.mutation.CancelHiveTransfer(fx.ctx, transfers[0].ID)
				assert.NoError(t, err)
				assert.True(t, done)
			},
			"declined": func(fx *hiveTransferFixture, token string) {
				done, err := fx.mutation.DeclineHiveTransfer(fx.recipientCtx, token)
				assert.NoError(t, err)
				assert.True(t, done)
			},
			"expired": func(fx *hiveTransferFixture, _ string) {
				_, err := fx.resolver.Db.Exec("UPDATE hive_transfers SET expires_at=NOW() - INTERVAL '1 hour' WHERE hive_id=$1", fx.hiveID)
				assert.NoError(t, err)
				transfers, _ := fx.query.HiveTransfers(fx.ctx)
				assert.Equal(t, model.HiveTransferStatusExpired, transfers[0].Status)
			},
			"hive deleted": func(fx *hiveTransferFixture, _ string) {
				_, err := fx.resolver.Db.Exec("UPDATE hives SET active=FALSE WHERE id=$1", fx.hiveID)
				assert.NoError(t, err)
			},
		}
		for name, closeTransfer := range close {
			fx := newHiveTransferFixture(t)
			token := fx.invite(t)
			closeTransfer(fx, token)

			preview, err := fx.query.HiveTransferPreview(fx.recipientCtx, token)
			require.NoError(t, err, name)
			assert.Nil(t, preview, name)
			_, err = fx.mutation.AcceptHiveTransfer(fx.recipientCtx, token, fx.recipientApiaryID)
			assert.EqualError(t, err, "transfer is expired or already used", name)

			if name != "hive deleted" {
				_, err = fx.mutation.CreateHiveTransfer(fx.ctx, fx.hive, fx.email, nil)
				assert.NoError(t, err, name)
			}
		}
	})

	t.Run("a failed email does not block the next attempt", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newHiveTransferFixture(t)
		fx.services.setFailure("hive-transfer-invitation", errors.New("connection refused"))

		// ACT
		_, err := fx.mutation.CreateHiveTransfer(fx.ctx, fx.hive, fx.email, nil)

		// ASSERT
		assert.EqualError(t, err, "could not send the invitation, try again later")
		fx.services.setFailure("hive-transfer-invitation", nil)
		fx.invite(t)
	})

	t.Run("photos are handed over later if image-splitter is down", func(t *testing.T) {
		t.Parallel()

		// ARRANGE
		fx := newHiveTransferFixture(t)
		fx.services.setFailure("transfer-hive-media", errors.New("connection refused"))
		_, err := fx.mutation.AcceptHiveTransfer(fx.recipientCtx, fx.invite(t), fx.recipientApiaryID)
		require.NoError(t, err)
		fx.waitForServices(t)
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM hive_transfers WHERE hive_id=$1 AND media_synced_at IS NULL", fx.hiveID))
		fx.services.setFailure("transfer-hive-media", nil)

		// ACT
		pending, err := (&model.HiveTransfer{Db: fx.resolver.Db}).ListPendingMedia(context.Background())
		require.NoError(t, err)
		for _, item := range pending {
			if item.Media.HiveID == fx.hiveID {
				fx.resolver.syncHiveTransferMedia(context.Background(), item)
			}
		}

		// ASSERT
		assert.Equal(t, 1, fx.count(t, "SELECT COUNT(*) FROM hive_transfers WHERE hive_id=$1 AND media_synced_at IS NOT NULL", fx.hiveID))
	})
}
