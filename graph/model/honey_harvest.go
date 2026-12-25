package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/Gratheon/swarm-api/publicerror"
	"github.com/jmoiron/sqlx"
)

const (
	honeyHarvestDateLayout = "2006-01-02"
	honeyHarvestMaxKg      = 1000
	honeyHarvestLogAction  = "HARVEST"
	honeyHarvestLogTitle   = "Honey harvested"
)

var errHoneyHarvestNotFound = publicerror.New("honey harvest not found")

type HoneyHarvest struct {
	Db     *sqlx.DB
	UserID string

	ID          string   `json:"id" db:"id"`
	HiveID      string   `json:"hiveId" db:"hive_id"`
	HiveNumber  *int     `json:"hiveNumber" db:"hive_number"`
	ApiaryID    *string  `json:"apiaryId" db:"apiary_id"`
	ApiaryName  *string  `json:"apiaryName" db:"apiary_name"`
	HarvestedOn string   `json:"harvestedOn" db:"harvested_on"`
	FrameCount  int      `json:"frameCount" db:"frame_count"`
	HoneyKg     *float64 `json:"honeyKg" db:"honey_kg"`
}

type harvestBoxRow struct {
	ID       int     `db:"id"`
	Type     BoxType `db:"type"`
	SystemID int     `db:"system_id"`
}

type harvestFrameRow struct {
	ID     int           `db:"id"`
	BoxID  int           `db:"box_id"`
	Type   FrameType     `db:"type"`
	SpecID sql.NullInt64 `db:"frame_spec_id"`
}

// WHY: harvests of deactivated hives are kept, the honey was still collected.
const honeyHarvestSelect = `
	SELECT hh.id, hh.hive_id, h.hive_number, h.apiary_id, a.name AS apiary_name,
		to_char(hh.harvested_on, 'YYYY-MM-DD') AS harvested_on, hh.frame_count,
		hh.honey_kg::double precision AS honey_kg
	FROM honey_harvests hh
	INNER JOIN hives h ON h.id = hh.hive_id
	LEFT JOIN apiaries a ON a.id = h.apiary_id
	WHERE hh.user_id=$1 AND hh.active=TRUE`

func (r *HoneyHarvest) List(ctx context.Context, hiveID *string) ([]*HoneyHarvest, error) {
	query, args := honeyHarvestSelect, []interface{}{r.UserID}
	if hiveID != nil {
		query += ` AND hh.hive_id=$2`
		args = append(args, *hiveID)
	}
	rows := []*HoneyHarvest{}
	err := r.Db.SelectContext(ctx, &rows, query+` ORDER BY hh.harvested_on DESC, hh.id DESC`, args...)
	return rows, err
}

func (r *HoneyHarvest) get(ctx context.Context, id string) (*HoneyHarvest, error) {
	row := &HoneyHarvest{}
	err := r.Db.GetContext(ctx, row, honeyHarvestSelect+` AND hh.id=$2`, r.UserID, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errHoneyHarvestNotFound
	}
	return row, err
}

func (r *HoneyHarvest) Create(ctx context.Context, input HarvestHoneyInput) (*HoneyHarvest, error) {
	now := time.Now().UTC()
	date, err := validateHoneyHarvest(input, now)
	if err != nil {
		return nil, err
	}

	tx, err := r.Db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	boxes, err := r.lockBoxes(ctx, tx, input)
	if err != nil {
		return nil, err
	}
	frames, err := r.lockFrames(ctx, tx, input)
	if err != nil {
		return nil, err
	}

	frameCount := 0
	for _, frame := range frames {
		if isHarvestableFrame(frame.Type) {
			frameCount++
		}
	}
	if frameCount == 0 {
		return nil, publicerror.New("there are no frames with comb to harvest")
	}

	// Stock is updated first: resolving a frame spec requires the section to be active
	if err := r.moveToWarehouse(ctx, tx, boxes, frames); err != nil {
		return nil, err
	}
	if err := r.deactivate(ctx, tx, boxes, frames); err != nil {
		return nil, err
	}

	id, err := insertReturningIDContext(ctx, tx,
		`INSERT INTO honey_harvests (user_id, hive_id, harvested_on, frame_count, honey_kg)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		r.UserID, input.HiveID, input.HarvestedOn, frameCount, input.HoneyKg,
	)
	if err != nil {
		return nil, err
	}

	// Harvests entered later must still appear on their own day in the log and the calendar
	loggedAt := now
	if date.Format(honeyHarvestDateLayout) != now.Format(honeyHarvestDateLayout) {
		loggedAt = date.Add(12 * time.Hour)
	}
	harvestID := strconv.FormatInt(id, 10)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO hive_logs (user_id, hive_id, action, title, details, source, related_hives, dedupe_key, created_at)
		 VALUES ($1, $2, $3, $4, $5, 'system', '[]', $6, $7)`,
		r.UserID, input.HiveID, honeyHarvestLogAction, honeyHarvestLogTitle,
		honeyHarvestLogDetails(frameCount, input.HoneyKg), honeyHarvestLogKey(harvestID), loggedAt,
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return r.get(ctx, harvestID)
}

func (r *HoneyHarvest) SetWeight(ctx context.Context, id string, honeyKg *float64) (*HoneyHarvest, error) {
	if err := validateHoneyKg(honeyKg); err != nil {
		return nil, err
	}

	tx, err := r.Db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	var frameCount int
	err = tx.GetContext(ctx, &frameCount,
		`UPDATE honey_harvests SET honey_kg=$1 WHERE id=$2 AND user_id=$3 AND active=TRUE RETURNING frame_count`,
		honeyKg, id, r.UserID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errHoneyHarvestNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE hive_logs SET details=$1 WHERE user_id=$2 AND dedupe_key=$3`,
		honeyHarvestLogDetails(frameCount, honeyKg), r.UserID, honeyHarvestLogKey(id),
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return r.get(ctx, id)
}

func (r *HoneyHarvest) Delete(ctx context.Context, id string) (bool, error) {
	tx, err := r.Db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	result, err := tx.ExecContext(ctx,
		`UPDATE honey_harvests SET active=FALSE WHERE id=$1 AND user_id=$2 AND active=TRUE`, id, r.UserID,
	)
	if err != nil {
		return false, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE hive_logs SET active=FALSE WHERE user_id=$1 AND dedupe_key=$2`, r.UserID, honeyHarvestLogKey(id),
	); err != nil {
		return false, err
	}
	return deleted > 0, tx.Commit()
}

func (r *HoneyHarvest) lockBoxes(ctx context.Context, tx *sqlx.Tx, input HarvestHoneyInput) ([]harvestBoxRow, error) {
	var hiveType string
	err := tx.GetContext(ctx, &hiveType,
		`SELECT hive_type FROM hives WHERE id=$1 AND user_id=$2 AND active=TRUE FOR UPDATE`, input.HiveID, r.UserID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, publicerror.New("hive not found")
	}
	if err != nil {
		return nil, err
	}

	boxes := []harvestBoxRow{}
	if len(input.BoxIds) == 0 {
		return boxes, nil
	}
	// Sections of horizontal hives and nucs are the hive body itself, only their frames can be taken
	if hiveType != HiveTypeVertical.String() {
		return nil, publicerror.New("only sections of vertical hives can be harvested as a whole")
	}
	err = selectIn(ctx, tx, &boxes,
		`SELECT b.id, b.type, COALESCE(b.box_system_id, h.box_system_id, bs.system_id,
			(SELECT id FROM box_systems WHERE is_default=TRUE AND user_id IS NULL ORDER BY id LIMIT 1)) AS system_id
		FROM boxes b
		INNER JOIN hives h ON h.id = b.hive_id
		LEFT JOIN box_specs bs ON bs.id = b.box_spec_id
		WHERE b.hive_id=? AND b.user_id=? AND b.active=TRUE AND b.id IN (?)
		ORDER BY b.id
		FOR UPDATE OF b`,
		input.HiveID, r.UserID, input.BoxIds,
	)
	if err != nil {
		return nil, err
	}
	if len(boxes) != countUnique(input.BoxIds) {
		return nil, publicerror.New("section not found")
	}
	for _, box := range boxes {
		if box.Type != BoxTypeSuper && box.Type != BoxTypeDeep {
			return nil, publicerror.New("only deep and super sections can be harvested")
		}
	}
	return boxes, nil
}

func (r *HoneyHarvest) lockFrames(ctx context.Context, tx *sqlx.Tx, input HarvestHoneyInput) ([]harvestFrameRow, error) {
	const selectFrames = `
		SELECT f.id, f.box_id, f.type, f.frame_spec_id
		FROM frames f
		INNER JOIN boxes b ON b.id = f.box_id AND b.active=TRUE
		WHERE b.hive_id=? AND f.user_id=? AND f.active=TRUE AND `

	picked := []harvestFrameRow{}
	if len(input.FrameIds) > 0 {
		err := selectIn(ctx, tx, &picked, selectFrames+`f.id IN (?) ORDER BY f.id FOR UPDATE OF f`,
			input.HiveID, r.UserID, input.FrameIds)
		if err != nil {
			return nil, err
		}
		if len(picked) != countUnique(input.FrameIds) {
			return nil, errFrameNotFound
		}
		for _, frame := range picked {
			if !isHarvestableFrame(frame.Type) {
				return nil, publicerror.New("only frames with comb or foundation can be harvested")
			}
		}
	}
	if len(input.BoxIds) == 0 {
		return picked, nil
	}

	frames := []harvestFrameRow{}
	err := selectIn(ctx, tx, &frames, selectFrames+`f.box_id IN (?) ORDER BY f.id FOR UPDATE OF f`,
		input.HiveID, r.UserID, input.BoxIds)
	if err != nil {
		return nil, err
	}
	// A frame can be picked both separately and with its section
	seen := map[int]bool{}
	for _, frame := range frames {
		seen[frame.ID] = true
	}
	for _, frame := range picked {
		if !seen[frame.ID] {
			frames = append(frames, frame)
		}
	}
	return frames, nil
}

func (r *HoneyHarvest) moveToWarehouse(ctx context.Context, tx *sqlx.Tx, boxes []harvestBoxRow, frames []harvestFrameRow) error {
	for _, box := range boxes {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO warehouse_modules (user_id, module_type, box_system_id, count) VALUES ($1, $2, $3, 1)
			 ON CONFLICT (user_id, module_type, box_system_id) DO UPDATE SET count = warehouse_modules.count + 1`,
			r.UserID, box.Type.String(), box.SystemID,
		); err != nil {
			return err
		}
	}

	for _, frame := range frames {
		specID := int(frame.SpecID.Int64)
		if isHarvestableFrame(frame.Type) {
			// Bees have already built comb on a foundation that is full of honey
			var err error
			specID, err = resolveFrameSpecForTargetBoxContext(ctx, tx, r.UserID, strconv.Itoa(frame.BoxID), FrameTypeEmptyComb)
			if err != nil && !errors.Is(err, errNoCompatibleFrameSpec) {
				return err
			}
		}
		// Old sections may have no specification. The harvest matters more than the stock count
		if specID == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO warehouse_frame_inventory (user_id, frame_spec_id, count) VALUES ($1, $2, 1)
			 ON CONFLICT (user_id, frame_spec_id) DO UPDATE SET count = warehouse_frame_inventory.count + 1`,
			r.UserID, specID,
		); err != nil {
			return err
		}
	}
	return nil
}

func (r *HoneyHarvest) deactivate(ctx context.Context, tx *sqlx.Tx, boxes []harvestBoxRow, frames []harvestFrameRow) error {
	for _, frame := range frames {
		if _, err := tx.ExecContext(ctx, `UPDATE frames SET active=FALSE WHERE id=$1 AND user_id=$2`, frame.ID, r.UserID); err != nil {
			return err
		}
	}
	for _, box := range boxes {
		if _, err := tx.ExecContext(ctx, `UPDATE boxes SET active=FALSE WHERE id=$1 AND user_id=$2`, box.ID, r.UserID); err != nil {
			return err
		}
	}
	return nil
}

func isHarvestableFrame(frameType FrameType) bool {
	return frameType == FrameTypeEmptyComb || frameType == FrameTypeFoundation
}

func validateHoneyHarvest(input HarvestHoneyInput, now time.Time) (time.Time, error) {
	date, err := time.Parse(honeyHarvestDateLayout, input.HarvestedOn)
	if err != nil {
		return time.Time{}, publicerror.New("invalid harvest date, expected YYYY-MM-DD")
	}
	// Clients send their local day, which can be ahead of UTC
	if date.After(now.Add(14 * time.Hour)) {
		return time.Time{}, publicerror.New("harvest date cannot be in the future")
	}
	if date.Year() < 2000 {
		return time.Time{}, publicerror.New("harvest date is too old")
	}
	return date, validateHoneyKg(input.HoneyKg)
}

func validateHoneyKg(honeyKg *float64) error {
	if honeyKg == nil {
		return nil
	}
	if math.IsNaN(*honeyKg) || *honeyKg < 0 || *honeyKg > honeyHarvestMaxKg {
		return publicerror.Errorf("honey weight must be between 0 and %d kg", honeyHarvestMaxKg)
	}
	return nil
}

func honeyHarvestLogKey(id string) string {
	return "honey-harvest:" + id
}

func honeyHarvestLogDetails(frameCount int, honeyKg *float64) string {
	if honeyKg == nil {
		return fmt.Sprintf("Frames: %d.", frameCount)
	}
	return fmt.Sprintf("Frames: %d. Honey: %s kg.", frameCount, strconv.FormatFloat(math.Round(*honeyKg*100)/100, 'f', -1, 64))
}

func countUnique(ids []string) int {
	unique := map[string]bool{}
	for _, id := range ids {
		unique[id] = true
	}
	return len(unique)
}

// selectIn runs a query with "?" placeholders, where slice arguments expand to IN lists.
func selectIn(ctx context.Context, tx *sqlx.Tx, dest interface{}, query string, args ...interface{}) error {
	query, args, err := sqlx.In(query, args...)
	if err != nil {
		return err
	}
	return tx.SelectContext(ctx, dest, sqlx.Rebind(sqlx.DOLLAR, query), args...)
}
