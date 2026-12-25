package model

import (
	"context"
	"database/sql"

	"github.com/Gratheon/swarm-api/publicerror"
	"github.com/jmoiron/sqlx"
)

var (
	errFrameTypeNotConvertible = publicerror.New("only foundation, comb and empty frames can be converted between each other")
	errFrameNotFound           = publicerror.New("frame not found")
)

type Frame struct {
	Db          *sqlx.DB
	ID          int        `json:"id"`
	UserID      string     `db:"user_id"`
	BoxId       int        `db:"box_id"`
	Position    int        `json:"position"`
	Type        FrameType  `json:"type" db:"type"`
	FrameSpecID *int       `json:"frame_spec_id" db:"frame_spec_id"`
	LeftID      *int       `json:"leftId" db:"left_id"`
	RightID     *int       `json:"rightId" db:"right_id"`
	LeftSide    *FrameSide `json:"leftSide"`
	RightSide   *FrameSide `json:"rightSide"`
	Active      bool       `db:"active"`
}

func (r *Frame) Get(id int64) (*Frame, error) {
	frame := Frame{}
	err := r.Db.Get(&frame,
		`SELECT * 
		FROM frames
		WHERE id=$1 AND user_id=$2 AND active=TRUE
		LIMIT 1`, id, r.UserID)

	if err == sql.ErrNoRows {
		return nil, nil
	}

	return &frame, err
}

func (r *Frame) CreateFramesForBox(boxID *string, frameCount int) error {
	for frameNr := 0; frameNr < frameCount; frameNr++ {
		leftSide := &FrameSide{
			Db:     r.Db,
			UserID: r.UserID,
		}
		rightSide := &FrameSide{
			Db:     r.Db,
			UserID: r.UserID,
		}

		leftID, err := leftSide.CreateSide(leftSide)

		if err != nil {
			return err
		}

		rightID, err := rightSide.CreateSide(rightSide)

		if err != nil {
			return err
		}

		_, err = r.Create(
			boxID,
			frameNr+1,
			FrameTypeEmptyComb,
			leftID,
			rightID,
		)

		if err != nil {
			return err
		}
	}

	return nil
}

func (r *Frame) Create(boxID *string, position int, frameType FrameType, leftID *int64, rightID *int64) (*int64, error) {
	if boxID == nil {
		return nil, errNoCompatibleFrameSpec
	}

	tx := r.Db.MustBegin()
	frameSpecID, err := resolveFrameSpecForTargetBox(tx, r.UserID, *boxID, frameType)
	if err != nil {
		tx.Rollback()
		return nil, err
	}

	id, err := namedInsertReturningID(tx,
		`INSERT INTO frames (box_id, position, left_id, right_id, user_id, type, frame_spec_id) 
		VALUES (:boxID, :position, :left_id, :right_id, :userID, :frameType, :frameSpecID)
		RETURNING id`,
		map[string]interface{}{
			"boxID":       boxID,
			"position":    position,
			"left_id":     leftID,
			"right_id":    rightID,
			"userID":      r.UserID,
			"frameType":   frameType,
			"frameSpecID": frameSpecID,
		},
	)

	if err != nil {
		tx.Rollback()
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &id, err
}

func (r *Frame) IsFrameWithSides(frameType FrameType) bool {
	return (frameType == `FOUNDATION` || frameType == `EMPTY_COMB` || frameType == `VOID`)
}

func (r *Frame) Update(frameID string, boxID string, position int) (*int64, error) {
	var frameType FrameType
	err := r.Db.Get(
		&frameType,
		`SELECT type
		FROM frames
		WHERE id=$1 AND user_id=$2 AND active=TRUE
		LIMIT 1`,
		frameID, r.UserID,
	)
	if err != nil {
		return nil, err
	}

	frameSpecID, err := resolveFrameSpecForTargetBox(r.Db, r.UserID, boxID, frameType)
	if err != nil {
		return nil, err
	}

	_, err = r.Db.NamedExec(
		`UPDATE frames 
		SET box_id=:boxID, position=:position, frame_spec_id=:frameSpecID
		WHERE id=:id AND user_id=:userID`,
		map[string]interface{}{
			"id":          frameID,
			"boxID":       boxID,
			"position":    position,
			"frameSpecID": frameSpecID,
			"userID":      r.UserID,
		},
	)

	if err != nil {
		return nil, err
	}

	return nil, err
}

// UpdateType changes the type of several frames in one transaction, so a partial
// failure never leaves a section half-converted. Partition and feeder frames have no
// sides, converting them would require creating or orphaning frame sides.
func (r *Frame) UpdateType(frameIDs []string, targetType FrameType) error {
	if !r.IsFrameWithSides(targetType) {
		return errFrameTypeNotConvertible
	}

	tx, err := r.Db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	specIDByBox := map[string]int{}
	for _, frameID := range frameIDs {
		var current struct {
			Type  FrameType `db:"type"`
			BoxID string    `db:"box_id"`
		}
		err := tx.Get(
			&current,
			`SELECT type, box_id
			FROM frames
			WHERE id=$1 AND user_id=$2 AND active=TRUE
			LIMIT 1
			FOR UPDATE`,
			frameID, r.UserID,
		)
		if err == sql.ErrNoRows {
			return errFrameNotFound
		}
		if err != nil {
			return err
		}
		if !r.IsFrameWithSides(current.Type) {
			return errFrameTypeNotConvertible
		}

		frameSpecID, ok := specIDByBox[current.BoxID]
		if !ok {
			frameSpecID, err = resolveFrameSpecForTargetBox(tx, r.UserID, current.BoxID, targetType)
			if err != nil {
				return err
			}
			specIDByBox[current.BoxID] = frameSpecID
		}

		if _, err := tx.Exec(
			`UPDATE frames
			SET type=$1, frame_spec_id=$2
			WHERE id=$3 AND user_id=$4 AND active=TRUE`,
			targetType.String(), frameSpecID, frameID, r.UserID,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (r *Frame) DeactivateFrames(boxId *string) error {
	_, err := r.Db.NamedExec(
		`UPDATE frames 
		SET active = FALSE
		WHERE box_id=:boxID AND user_id=:userID`,
		map[string]interface{}{
			"boxID":  boxId,
			"userID": r.UserID,
		},
	)

	return err
}

func (r *Frame) ListByBox(boxId *string) ([]*Frame, error) {
	frames := []*Frame{}
	err := r.Db.Select(&frames,
		`SELECT id, position, left_id, right_id, type
	FROM frames
	WHERE frames.box_id =$1 AND user_id=$2 AND active=TRUE
	ORDER BY position NULLS FIRST`, boxId, r.UserID)

	return frames, err
}

func (r *Frame) Deactivate(id string) (*bool, error) {
	success := true
	tx := r.Db.MustBegin()

	_, err := tx.NamedExec(
		`UPDATE frames 
		SET active = FALSE
		WHERE id=:id AND user_id=:userID`,
		map[string]interface{}{
			"id":     id,
			"userID": r.UserID,
		},
	)

	err = tx.Commit()

	if err != nil {
		success = false
	}

	return &success, err
}

// GetFrameBySideID finds the parent Frame ID for a given FrameSide ID.
func (r *Frame) GetFrameBySideID(sideID int) (*int, error) {
	var frameId int
	err := r.Db.Get(&frameId,
		`SELECT id
		FROM frames
		WHERE (left_id = $1 OR right_id = $2) AND user_id = $3 AND active = TRUE
		LIMIT 1`, sideID, sideID, r.UserID)

	if err == sql.ErrNoRows {
		// No frame found for this side ID, might be an orphan or error
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	return &frameId, nil
}

func (r *Frame) MoveFramesToBox(frameIDs []string, targetBoxID string) error {
	tx := r.Db.MustBegin()

	for i, frameID := range frameIDs {
		var frameType FrameType
		err := tx.Get(
			&frameType,
			`SELECT type
			FROM frames
			WHERE id=$1 AND user_id=$2 AND active=TRUE
			LIMIT 1`,
			frameID, r.UserID,
		)
		if err != nil {
			tx.Rollback()
			return err
		}

		frameSpecID, err := resolveFrameSpecForTargetBox(tx, r.UserID, targetBoxID, frameType)
		if err != nil {
			tx.Rollback()
			return err
		}

		_, err = tx.NamedExec(
			`UPDATE frames 
			SET box_id=:boxID, position=:position, frame_spec_id=:frameSpecID
			WHERE id=:id AND user_id=:userID AND active=TRUE`,
			map[string]interface{}{
				"id":          frameID,
				"boxID":       targetBoxID,
				"position":    i + 1,
				"frameSpecID": frameSpecID,
				"userID":      r.UserID,
			},
		)
		if err != nil {
			tx.Rollback()
			return err
		}
	}

	return tx.Commit()
}

// ListSideIDs returns ids of both sides of the given frames.
func (r *Frame) ListSideIDs(ctx context.Context, frameIDs []string) ([]int, error) {
	sideIDs := []int{}
	query, args, err := sqlx.In(
		`SELECT side.id
		FROM frames f
		CROSS JOIN LATERAL (VALUES (f.left_id), (f.right_id)) AS side(id)
		WHERE f.user_id = ? AND f.id IN (?) AND side.id IS NOT NULL
		ORDER BY side.id`, r.UserID, frameIDs)
	if err != nil {
		return nil, err
	}
	err = r.Db.SelectContext(ctx, &sideIDs, r.Db.Rebind(query), args...)
	return sideIDs, err
}
