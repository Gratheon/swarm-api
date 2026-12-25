package model

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jmoiron/sqlx"
)

// The hive body stays with the sender, so the recipient gets the same layout as a new hive in web-app has by default.
const receivedColonyFrameCount = 10

// InspectionCopy links an inspection of the sender with its copy that belongs to the new owner.
type InspectionCopy struct {
	FromID int `json:"fromId" db:"from_id"`
	ToID   int `json:"toId" db:"to_id"`
}

// moveColony puts the queens of the hive into a new hive of the new owner.
// The hive itself stays with the sender together with frames, harvests, devices and the original history.
func moveColony(ctx context.Context, tx *sqlx.Tx, transfer HiveTransfer, toUserID string, apiaryID string) (*HiveTransferMedia, error) {
	familyIDs := []int{}
	if err := tx.SelectContext(ctx, &familyIDs,
		`SELECT id FROM families WHERE hive_id=$1 AND user_id=$2 AND active ORDER BY id FOR UPDATE`,
		transfer.HiveID, transfer.UserID); err != nil {
		return nil, err
	}
	if len(familyIDs) == 0 {
		return nil, errHiveTransferUnavailable
	}

	newHiveID, err := createHiveForColony(ctx, tx, toUserID, apiaryID)
	if err != nil {
		return nil, err
	}

	for _, familyID := range familyIDs {
		if err := moveFamilyToNewOwner(ctx, tx, familyID, transfer, toUserID, newHiveID); err != nil {
			return nil, err
		}
	}

	copies, err := copyHiveHistory(ctx, tx, transfer, toUserID, newHiveID)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO hive_logs (user_id, hive_id, action, title, source, related_hives) VALUES
			($1, $2, 'OWNERSHIP_TRANSFERRED', 'Colony transferred to another beekeeper', 'system', '[]'),
			($3, $4, 'OWNERSHIP_TRANSFERRED', 'Colony received from another beekeeper', 'system', '[]')`,
		transfer.UserID, transfer.HiveID, toUserID, newHiveID); err != nil {
		return nil, err
	}

	media := &HiveTransferMedia{
		HiveID:           newHiveID,
		FrameSideIDs:     []int{},
		BoxIDs:           []int{},
		InspectionIDs:    []int{},
		InspectionCopies: copies,
	}
	if media.FromUserID, err = strconv.Atoi(transfer.UserID); err != nil {
		return nil, err
	}
	if media.ToUserID, err = strconv.Atoi(toUserID); err != nil {
		return nil, err
	}
	return media, nil
}

func moveFamilyToNewOwner(ctx context.Context, tx *sqlx.Tx, familyID int, transfer HiveTransfer, toUserID string, newHiveID int) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE families SET user_id=$1, hive_id=$2 WHERE id=$3`, toUserID, newHiveID, familyID); err != nil {
		return err
	}
	// The new owner cannot open hives of the sender, so the whole treatment history is shown in the new hive
	if _, err := tx.ExecContext(ctx,
		`UPDATE treatments SET user_id=$1, hive_id=$2, box_id=NULL WHERE family_id=$3 AND user_id=$4`,
		toUserID, newHiveID, familyID, transfer.UserID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE family_moves SET user_id=$1,
			from_hive_id = CASE WHEN from_hive_id=$5 THEN $2 ELSE from_hive_id END,
			to_hive_id = CASE WHEN to_hive_id=$5 THEN $2 ELSE to_hive_id END
		WHERE family_id=$3 AND user_id=$4`,
		toUserID, newHiveID, familyID, transfer.UserID, transfer.HiveID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO family_moves (user_id, family_id, to_hive_id, move_type) VALUES ($1, $2, $3, $4)`,
		toUserID, familyID, newHiveID, familyMoveTypeTransferred)
	return err
}

// copyHiveHistory gives the new owner inspections and the log of the hive, the originals are not changed.
func copyHiveHistory(ctx context.Context, tx *sqlx.Tx, transfer HiveTransfer, toUserID string, newHiveID int) ([]InspectionCopy, error) {
	copies := []InspectionCopy{}
	if err := tx.SelectContext(ctx, &copies,
		`WITH source AS MATERIALIZED (
			SELECT id AS from_id, nextval(pg_get_serial_sequence('inspections', 'id'))::int AS to_id, data, added
			FROM inspections WHERE hive_id=$1 AND user_id=$2
		), copied AS (
			INSERT INTO inspections (id, user_id, hive_id, data, added)
			SELECT to_id, $3::int, $4::int, data, added FROM source
		)
		SELECT from_id, to_id FROM source ORDER BY from_id`,
		transfer.HiveID, transfer.UserID, toUserID, newHiveID); err != nil {
		return nil, err
	}

	// web-app logs every inspection it loads under the key "inspection:<id>".
	// Copied entries must point to copied inspections, otherwise they would be logged again with today's date.
	// Other keys contain ids of the sender's hives and are dropped.
	mapping, err := json.Marshal(copies)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO hive_logs (user_id, hive_id, action, title, details, source, related_hives, dedupe_key, created_at, updated_at)
		SELECT $3::int, $4::int, l.action, l.title, l.details, l.source, l.related_hives,
			'inspection:' || m."toId", l.created_at, l.updated_at
		FROM hive_logs l
		LEFT JOIN jsonb_to_recordset($5::jsonb) AS m("fromId" int, "toId" int) ON l.dedupe_key = 'inspection:' || m."fromId"
		WHERE l.hive_id=$1 AND l.user_id=$2 AND l.active
		ORDER BY l.id`,
		transfer.HiveID, transfer.UserID, toUserID, newHiveID, string(mapping))
	return copies, err
}

func createHiveForColony(ctx context.Context, tx *sqlx.Tx, userID string, apiaryID string) (int, error) {
	boxSystemID, err := defaultBoxSystemID(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	hiveID, err := insertReturningIDContext(ctx, tx,
		`INSERT INTO hives (user_id, apiary_id, box_system_id, hive_type, added, hive_number)
		SELECT $1::int, $2::int, $3::int, 'VERTICAL', NOW(), COALESCE(MAX(hive_number), 0) + 1
		FROM hives WHERE user_id=$1 AND active
		RETURNING id`, userID, apiaryID, boxSystemID)
	if err != nil {
		return 0, err
	}

	boxes := &Box{UserID: userID}
	id := strconv.FormatInt(hiveID, 10)
	boxID, err := boxes.insertSingleBox(ctx, tx, id, 0, "#ffc848", BoxTypeDeep)
	if err != nil {
		return 0, err
	}
	if _, err := boxes.insertSingleBox(ctx, tx, id, 1, "#363636", BoxTypeRoof); err != nil {
		return 0, err
	}
	if _, err := boxes.insertSingleBox(ctx, tx, id, -1, "#4a4a4a", BoxTypeBottom); err != nil {
		return 0, err
	}

	frameSpecID, err := resolveFrameSpecForTargetBoxContext(ctx, tx, userID, boxID, FrameTypeEmptyComb)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx,
		`WITH positions AS MATERIALIZED (
			SELECT position,
				nextval(pg_get_serial_sequence('frames_sides', 'id'))::int AS left_id,
				nextval(pg_get_serial_sequence('frames_sides', 'id'))::int AS right_id
			FROM generate_series(1, $4::int) AS position
		), sides AS (
			INSERT INTO frames_sides (id, user_id)
			SELECT left_id, $1::int FROM positions UNION ALL SELECT right_id, $1::int FROM positions
		)
		INSERT INTO frames (user_id, box_id, position, type, frame_spec_id, left_id, right_id)
		SELECT $1::int, $2::int, position, 'EMPTY_COMB', $3::int, left_id, right_id FROM positions`,
		userID, boxID, frameSpecID, receivedColonyFrameCount)
	return int(hiveID), err
}
