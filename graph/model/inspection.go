package model

import (
	"database/sql"
	"strconv"
	"time"

	"github.com/Gratheon/swarm-api/publicerror"
	"github.com/jmoiron/sqlx"
)

type Inspection struct {
	Db     *sqlx.DB
	ID     string `json:"id" db:"id"`
	UserID string `db:"user_id"`
	HiveID string `json:"hiveId" db:"hive_id"`
	Data   string `json:"data" db:"data"`
	Added  string `json:"added" db:"added"`
}

func (r *Inspection) Get(ID string) (*Inspection, error) {
	currentInspection := Inspection{}
	err := r.Db.Get(&currentInspection,
		`SELECT *
		FROM inspections
		WHERE id=$1 AND user_id=$2
		LIMIT 1`, ID, r.UserID)

	if err == sql.ErrNoRows {
		return nil, nil
	}

	return &currentInspection, err
}

func (r *Inspection) GetLatestByHiveId(hiveID string) (*Inspection, error) {
	currentInspection := Inspection{}
	err := r.Db.Get(&currentInspection,
		`SELECT *
			FROM inspections
			WHERE hive_id=$1 AND user_id=$2
			ORDER BY added DESC, id DESC
			LIMIT 1`, hiveID, r.UserID)

	if err == sql.ErrNoRows {
		return nil, nil
	}

	return &currentInspection, err
}

func (r *Inspection) ListByHiveId(hiveID string) ([]*Inspection, error) {
	list := []*Inspection{}
	err := r.Db.Select(&list,
		`SELECT *
		FROM inspections
		WHERE user_id=$1 AND hive_id=$2
		ORDER BY added DESC`, r.UserID, hiveID)

	return list, err
}

func (r *Inspection) CountByHiveId(hiveID string) (int, error) {
	type InspectionCount struct {
		Count *int `db:"count"`
	}

	result := []*InspectionCount{}
	err := r.Db.Select(&result,
		`SELECT COUNT(*) as count
		FROM inspections
		WHERE user_id=$1 AND hive_id=$2
		LIMIT 1`, r.UserID, hiveID)

	if len(result) == 0 {
		return 0, nil
	}

	return *result[0].Count, err
}

// parseInspectionDate returns the current time when the client did not send a date.
func parseInspectionDate(added *string, now time.Time) (time.Time, error) {
	if added == nil {
		return now, nil
	}

	date, err := time.Parse(time.RFC3339, *added)
	if err != nil {
		return time.Time{}, publicerror.New("invalid inspection date, expected RFC 3339")
	}
	// The current day of the user can be ahead of UTC
	if date.After(now.Add(24 * time.Hour)) {
		return time.Time{}, publicerror.New("inspection date cannot be in the future")
	}
	return date, nil
}

// Create archives the hive state. A nil added means that the hive was inspected now.
func (r *Inspection) Create(data string, hiveID int, added *string) (*string, error) {
	addedAt, err := parseInspectionDate(added, time.Now().UTC())
	if err != nil {
		return nil, err
	}

	id, err := namedInsertReturningID(r.Db,
		`INSERT INTO inspections (user_id, hive_id, data, added)
		VALUES (:userID, :hiveID, :data, :added)
		RETURNING id`,
		map[string]interface{}{
			"userID": r.UserID,
			"data":   data,
			"hiveID": hiveID,
			"added":  addedAt,
		},
	)

	if err != nil {
		return nil, err
	}

	strId := strconv.Itoa(int(id))
	return &strId, nil
}
