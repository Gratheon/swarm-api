package model

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Gratheon/swarm-api/publicerror"
	"github.com/jmoiron/sqlx"
)

type warehouseBoxRow struct {
	Type          BoxType `db:"type"`
	HiveType      string  `db:"hive_type"`
	SystemID      int     `db:"system_id"`
	FrameSourceID int     `db:"frame_source_id"`
}

// Finds the box system whose stock a box belongs to:
//   - own: the first active system of the box, its hive, its specification, or the default one.
//     A box keeps the id of a deactivated system, while its hive is moved to the replacement.
//   - system_id: a system with a linked box profile uses the boxes of its source system.
//   - frame_source_id: nucs are counted in the system that supplies their deep frames.
//
// The Warehouse page has no editable count for other systems. Links cannot form a cycle, but
// the depth is still limited. Removed boxes are found too, they are inactive at that moment.
const selectWarehouseBoxSQL = `
	WITH RECURSIVE systems AS (
		SELECT s.id, s.box_profile_source_system_id AS box_source_id,
			(SELECT src.frame_source_system_id
			 FROM box_specs spec
			 INNER JOIN box_spec_frame_sources src ON src.box_spec_id = spec.id
			 WHERE spec.system_id = s.id AND spec.legacy_box_type = 'DEEP' AND spec.active = TRUE
			 ORDER BY spec.id LIMIT 1) AS frame_source_id
		FROM box_systems s
		WHERE s.active = TRUE AND (s.user_id = $2 OR s.user_id IS NULL)
	), box AS (
		SELECT b.type, h.hive_type, b.box_system_id, h.box_system_id AS hive_system_id, spec.system_id AS spec_system_id
		FROM boxes b
		INNER JOIN hives h ON h.id = b.hive_id AND h.user_id = b.user_id
		LEFT JOIN box_specs spec ON spec.id = b.box_spec_id
		WHERE b.id = $1 AND b.user_id = $2
	), own AS (
		SELECT COALESCE(
			(SELECT id FROM systems WHERE id = box.box_system_id),
			(SELECT id FROM systems WHERE id = box.hive_system_id),
			(SELECT id FROM systems WHERE id = box.spec_system_id),
			(SELECT id FROM box_systems WHERE is_default = TRUE AND user_id IS NULL ORDER BY id LIMIT 1)
		) AS id
		FROM box
	), box_sources AS (
		SELECT id, 0 AS depth FROM own
		UNION ALL
		SELECT source.id, link.depth + 1
		FROM box_sources link
		INNER JOIN systems s ON s.id = link.id
		INNER JOIN systems source ON source.id = s.box_source_id AND source.id <> s.id
		WHERE link.depth < 10
	), frame_sources AS (
		SELECT id, 0 AS depth FROM own
		UNION ALL
		SELECT source.id, link.depth + 1
		FROM frame_sources link
		INNER JOIN systems s ON s.id = link.id
		INNER JOIN systems source ON source.id = s.frame_source_id AND source.id <> s.id
		WHERE link.depth < 10
	)
	SELECT box.type, box.hive_type,
		(SELECT id FROM box_sources ORDER BY depth DESC LIMIT 1) AS system_id,
		(SELECT id FROM frame_sources ORDER BY depth DESC LIMIT 1) AS frame_source_id
	FROM box`

// stockPlace returns the module type and the system id of the warehouse_modules row for a box.
// ok is false for parts that are not kept in the warehouse, like entrances.
func (r warehouseBoxRow) stockPlace() (moduleType WarehouseModuleType, systemID int, ok bool) {
	if r.Type == BoxTypeDeep && r.HiveType == HiveTypeNucleus.String() {
		return WarehouseModuleTypeNucs, r.FrameSourceID, true
	}
	moduleType = WarehouseModuleType(r.Type.String())
	if !moduleType.IsValid() {
		return "", 0, false
	}
	// Horizontal hives are counted without a system
	if !isSystemScopedHivePartModuleType(moduleType) {
		return moduleType, 0, true
	}
	return moduleType, r.SystemID, true
}

// adjustWarehouseBoxStock changes the stock of the module a box belongs to and returns its new state,
// or nil if such boxes are not kept in the warehouse. The count never goes below zero.
func adjustWarehouseBoxStock(ctx context.Context, db sqlx.QueryerContext, userID string, boxID string, delta int) (*WarehouseInventoryItem, error) {
	box := warehouseBoxRow{}
	err := sqlx.GetContext(ctx, db, &box, selectWarehouseBoxSQL, boxID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, publicerror.New("section not found")
	}
	if err != nil {
		return nil, err
	}

	moduleType, systemID, ok := box.stockPlace()
	if !ok {
		return nil, nil
	}

	var count int
	err = sqlx.GetContext(ctx, db, &count,
		`INSERT INTO warehouse_modules (user_id, module_type, box_system_id, count)
		 VALUES ($1, $2, $3, GREATEST($4::int, 0))
		 ON CONFLICT (user_id, module_type, box_system_id)
		 DO UPDATE SET count = GREATEST(warehouse_modules.count + $4::int, 0)
		 RETURNING count`,
		userID, moduleType.String(), systemID, delta,
	)
	if err != nil {
		return nil, err
	}

	return &WarehouseInventoryItem{
		Key:         buildBoxInventoryKey(moduleType, &systemID),
		Kind:        WarehouseInventoryItemKindBoxModule,
		Count:       count,
		GroupKey:    mapBoxModuleGroup(moduleType),
		Title:       mapBoxModuleTitle(moduleType),
		Description: mapBoxModuleDescription(moduleType),
		ModuleType:  &moduleType,
	}, nil
}

// AdjustByBox adds delta to the stock of the box system that the box belongs to.
func (r *WarehouseInventory) AdjustByBox(ctx context.Context, boxID string, delta int) (*WarehouseInventoryItem, error) {
	return adjustWarehouseBoxStock(ctx, r.Db, r.UserID, boxID, delta)
}
