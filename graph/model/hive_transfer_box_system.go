package model

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jmoiron/sqlx"
)

// cloneCustomBoxSystems gives the new owner copies of the sender's own box systems used by the hive
// and points the hive to them. Global systems (user_id IS NULL) are visible to everyone and stay as is.
func cloneCustomBoxSystems(ctx context.Context, tx *sqlx.Tx, hiveID string, fromUserID string, toUserID string) error {
	// Systems refer to each other as the source of box profiles and of frames
	systemIDs := []int{}
	if err := tx.SelectContext(ctx, &systemIDs,
		`WITH RECURSIVE used AS (
			SELECT ref.system_id FROM (
				SELECT box_system_id AS system_id FROM hives WHERE id=$1
				UNION SELECT box_system_id FROM boxes WHERE hive_id=$1 AND user_id=$2
				UNION SELECT s.system_id FROM boxes b INNER JOIN box_specs s ON s.id = b.box_spec_id
					WHERE b.hive_id=$1 AND b.user_id=$2
				UNION SELECT s.system_id FROM boxes b INNER JOIN frames f ON f.box_id = b.id
					INNER JOIN frame_specs s ON s.id = f.frame_spec_id
					WHERE b.hive_id=$1 AND b.user_id=$2
			) ref INNER JOIN box_systems o ON o.id = ref.system_id AND o.user_id=$2
			UNION
			SELECT next.id FROM used
			INNER JOIN LATERAL (
				SELECT box_profile_source_system_id AS id FROM box_systems WHERE id = used.system_id
				UNION SELECT src.frame_source_system_id FROM box_spec_frame_sources src
					INNER JOIN box_specs s ON s.id = src.box_spec_id WHERE s.system_id = used.system_id
				UNION SELECT fs.system_id FROM frame_spec_compatibility c
					INNER JOIN box_specs s ON s.id = c.box_spec_id
					INNER JOIN frame_specs fs ON fs.id = c.frame_spec_id WHERE s.system_id = used.system_id
			) next ON TRUE
			INNER JOIN box_systems o ON o.id = next.id AND o.user_id=$2
		)
		SELECT system_id FROM used ORDER BY system_id`, hiveID, fromUserID); err != nil {
		return err
	}
	if len(systemIDs) == 0 {
		return nil
	}

	if _, err := tx.ExecContext(ctx,
		`CREATE TEMP TABLE hive_transfer_systems (old_id INTEGER PRIMARY KEY, new_id INTEGER NOT NULL, is_new BOOLEAN NOT NULL) ON COMMIT DROP`); err != nil {
		return err
	}
	for _, systemID := range systemIDs {
		newID, isNew, err := findOrCopyBoxSystem(ctx, tx, systemID, toUserID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO hive_transfer_systems VALUES ($1, $2, $3)`, systemID, newID, isNew); err != nil {
			return err
		}
	}

	// Links between systems, only for fresh copies. References to global systems are kept.
	for _, statement := range []string{
		`UPDATE box_systems copy SET box_profile_source_system_id = COALESCE(src.new_id, original.box_profile_source_system_id)
		FROM hive_transfer_systems m
		INNER JOIN box_systems original ON original.id = m.old_id
		LEFT JOIN hive_transfer_systems src ON src.old_id = original.box_profile_source_system_id
		WHERE copy.id = m.new_id AND m.is_new`,

		`INSERT INTO box_spec_frame_sources (box_spec_id, frame_source_system_id)
		SELECT nb.id, COALESCE(src.new_id, s.frame_source_system_id)
		FROM hive_transfer_systems m
		INNER JOIN box_specs ob ON ob.system_id = m.old_id
		INNER JOIN box_specs nb ON nb.system_id = m.new_id AND nb.code = ob.code
		INNER JOIN box_spec_frame_sources s ON s.box_spec_id = ob.id
		LEFT JOIN hive_transfer_systems src ON src.old_id = s.frame_source_system_id
		WHERE m.is_new`,

		`INSERT INTO frame_spec_compatibility (frame_spec_id, box_spec_id)
		SELECT COALESCE(nf.id, f.id), nb.id
		FROM hive_transfer_systems m
		INNER JOIN box_specs ob ON ob.system_id = m.old_id
		INNER JOIN box_specs nb ON nb.system_id = m.new_id AND nb.code = ob.code
		INNER JOIN frame_spec_compatibility c ON c.box_spec_id = ob.id
		INNER JOIN frame_specs f ON f.id = c.frame_spec_id
		LEFT JOIN hive_transfer_systems fm ON fm.old_id = f.system_id
		LEFT JOIN frame_specs nf ON nf.system_id = fm.new_id AND nf.code = f.code
		WHERE m.is_new
		ON CONFLICT DO NOTHING`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}

	for _, statement := range []string{
		`UPDATE frames f SET frame_spec_id = ns.id
		FROM boxes b, frame_specs os
		INNER JOIN hive_transfer_systems m ON m.old_id = os.system_id
		INNER JOIN frame_specs ns ON ns.system_id = m.new_id AND ns.code = os.code
		WHERE b.id = f.box_id AND b.hive_id=$1 AND b.user_id=$2 AND os.id = f.frame_spec_id`,

		`UPDATE boxes b SET box_spec_id = ns.id
		FROM box_specs os
		INNER JOIN hive_transfer_systems m ON m.old_id = os.system_id
		INNER JOIN box_specs ns ON ns.system_id = m.new_id AND ns.code = os.code
		WHERE b.hive_id=$1 AND b.user_id=$2 AND os.id = b.box_spec_id`,

		`UPDATE boxes b SET box_system_id = m.new_id FROM hive_transfer_systems m
		WHERE b.hive_id=$1 AND b.user_id=$2 AND m.old_id = b.box_system_id`,

		`UPDATE hives h SET box_system_id = m.new_id FROM hive_transfer_systems m
		WHERE h.id=$1 AND h.user_id=$2 AND m.old_id = h.box_system_id`,
	} {
		if _, err := tx.ExecContext(ctx, statement, hiveID, fromUserID); err != nil {
			return err
		}
	}
	return nil
}

// findOrCopyBoxSystem reuses an equal system of the new owner, so that several hives
// received from the same beekeeper do not produce several copies.
func findOrCopyBoxSystem(ctx context.Context, tx *sqlx.Tx, systemID int, toUserID string) (int, bool, error) {
	const boxColumns = `code, legacy_box_type, internal_width_mm, internal_length_mm, internal_height_mm,
		external_width_mm, external_length_mm, frame_width_mm, frame_height_mm`

	var existingID int
	err := tx.GetContext(ctx, &existingID,
		`SELECT s.id FROM box_systems s
		INNER JOIN box_systems original ON original.id=$1 AND original.name = s.name
		WHERE s.user_id=$2 AND s.active
		  AND NOT EXISTS (
			SELECT `+boxColumns+` FROM box_specs WHERE system_id=$1
			EXCEPT SELECT `+boxColumns+` FROM box_specs WHERE system_id = s.id)
		  AND NOT EXISTS (
			SELECT code, frame_type FROM frame_specs WHERE system_id=$1
			EXCEPT SELECT code, frame_type FROM frame_specs WHERE system_id = s.id)
		ORDER BY s.id LIMIT 1`, systemID, toUserID)
	if err == nil {
		return existingID, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}

	newID, err := insertReturningIDContext(ctx, tx,
		`INSERT INTO box_systems (user_id, name, is_default, active)
		SELECT $2::int, name, FALSE, TRUE FROM box_systems WHERE id=$1 RETURNING id`, systemID, toUserID)
	if err != nil {
		return 0, false, err
	}
	for _, statement := range []string{
		`INSERT INTO box_specs (system_id, display_name, active, ` + boxColumns + `)
		SELECT $2::int, display_name, active, ` + boxColumns + ` FROM box_specs WHERE system_id=$1`,
		`INSERT INTO frame_specs (system_id, code, frame_type, display_name, active)
		SELECT $2::int, code, frame_type, display_name, active FROM frame_specs WHERE system_id=$1`,
	} {
		if _, err := tx.ExecContext(ctx, statement, systemID, newID); err != nil {
			return 0, false, err
		}
	}
	return int(newID), true, nil
}
