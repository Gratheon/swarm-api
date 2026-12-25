package model

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"

	"github.com/Gratheon/swarm-api/publicerror"
	"github.com/jmoiron/sqlx"
)

const (
	hiveTransferTTLDays = 14
	// Every transfer sends an email to an arbitrary address, so both sides are limited
	maxHiveTransfersPerSenderPerDay    = 20
	maxHiveTransfersPerRecipientPerDay = 10
)

var errHiveTransferUnavailable = publicerror.New("transfer is expired or already used")

type HiveTransfer struct {
	Db *sqlx.DB `db:"-"`

	ID             string             `json:"id" db:"id"`
	Scope          HiveTransferScope  `json:"scope" db:"scope"`
	HiveID         string             `json:"hiveId" db:"hive_id"`
	HiveNumber     *int               `json:"hiveNumber" db:"hive_number"`
	UserID         string             `db:"from_user_id"`
	RecipientEmail string             `json:"recipientEmail" db:"recipient_email"`
	Status         HiveTransferStatus `json:"status" db:"status"`
	ExpiresAt      string             `json:"expiresAt" db:"expires_at"`
	CreatedAt      string             `json:"createdAt" db:"created_at"`
	AcceptedAt     *string            `json:"acceptedAt" db:"accepted_at"`
}

// HiveTransferMedia lists what image-splitter has to hand over to the new owner.
type HiveTransferMedia struct {
	FromUserID int `json:"fromUserId"`
	ToUserID   int `json:"toUserId"`
	// Hive of the new owner. It is a new one when only the colony is transferred.
	HiveID        int   `json:"hiveId"`
	FrameSideIDs  []int `json:"frameSideIds"`
	BoxIDs        []int `json:"boxIds"`
	InspectionIDs []int `json:"inspectionIds"`
	// Only for a colony: the sender keeps the photos, the new owner gets copies.
	// No omitempty: image-splitter rejects a colony without this list, even if it is empty.
	InspectionCopies []InspectionCopy `json:"inspectionCopies"`
}

// PendingHiveTransferMedia is an accepted transfer whose photos are not handed over yet.
type PendingHiveTransferMedia struct {
	TransferID string
	Scope      HiveTransferScope
	Media      HiveTransferMedia
}

// Overdue rows stay PENDING in the table until the next transfer of the same hive
const hiveTransferColumns = `id, scope, hive_id, hive_number, from_user_id, recipient_email,
	CASE WHEN status = 'PENDING' AND expires_at <= NOW() THEN 'EXPIRED' ELSE status END AS status,
	expires_at, created_at, accepted_at`

func hashHiveTransferToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func normalizeRecipientEmail(email string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	address, err := mail.ParseAddress(normalized)
	// ParseAddress also accepts "Name <a@b.c>", only the bare form is wanted
	if err != nil || address.Address != normalized || len(normalized) > 254 {
		return "", publicerror.New("invalid email")
	}
	return normalized, nil
}

// List returns transfers started by the user, including the finished ones.
func (r *HiveTransfer) List(ctx context.Context) ([]*HiveTransfer, error) {
	transfers := []*HiveTransfer{}
	err := r.Db.SelectContext(ctx, &transfers,
		`SELECT `+hiveTransferColumns+` FROM hive_transfers WHERE from_user_id=$1 ORDER BY id DESC LIMIT 200`,
		r.UserID)
	return transfers, err
}

func (r *HiveTransfer) get(ctx context.Context, id int64) (*HiveTransfer, error) {
	transfer := HiveTransfer{}
	err := r.Db.GetContext(ctx, &transfer,
		`SELECT `+hiveTransferColumns+` FROM hive_transfers WHERE id=$1 AND from_user_id=$2`, id, r.UserID)
	return &transfer, err
}

// Create stores a pending transfer and returns it with the secret token for the invitation link.
func (r *HiveTransfer) Create(ctx context.Context, hiveID string, recipientEmail string, scope HiveTransferScope) (*HiveTransfer, string, error) {
	email, err := normalizeRecipientEmail(recipientEmail)
	if err != nil {
		return nil, "", err
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)

	tx, err := r.Db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback() }()

	var hiveNumber *int
	err = tx.GetContext(ctx, &hiveNumber,
		`SELECT hive_number FROM hives
		WHERE id=$1 AND user_id=$2 AND active=TRUE AND collapse_date IS NULL AND merged_into_hive_id IS NULL
		FOR UPDATE`, hiveID, r.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", publicerror.New("hive not found")
	}
	if err != nil {
		return nil, "", err
	}

	if scope == HiveTransferScopeColony {
		var hasColony bool
		if err := tx.GetContext(ctx, &hasColony,
			`SELECT EXISTS (SELECT 1 FROM families WHERE hive_id=$1 AND user_id=$2 AND active)`, hiveID, r.UserID); err != nil {
			return nil, "", err
		}
		if !hasColony {
			return nil, "", publicerror.New("hive has no queen, only the whole hive can be transferred")
		}
	}

	var sent struct {
		BySender    int `db:"by_sender"`
		ToRecipient int `db:"to_recipient"`
	}
	err = tx.GetContext(ctx, &sent,
		`SELECT COUNT(*) FILTER (WHERE from_user_id=$1) AS by_sender,
			COUNT(*) FILTER (WHERE recipient_email=$2) AS to_recipient
		FROM hive_transfers
		WHERE (from_user_id=$1 OR recipient_email=$2) AND created_at > NOW() - INTERVAL '1 day'`,
		r.UserID, email)
	if err != nil {
		return nil, "", err
	}
	if sent.BySender >= maxHiveTransfersPerSenderPerDay || sent.ToRecipient >= maxHiveTransfersPerRecipientPerDay {
		return nil, "", publicerror.New("too many transfers, try again tomorrow")
	}

	if _, err = tx.ExecContext(ctx,
		`UPDATE hive_transfers SET status='EXPIRED' WHERE hive_id=$1 AND status='PENDING' AND expires_at <= NOW()`,
		hiveID); err != nil {
		return nil, "", err
	}

	id, err := insertReturningIDContext(ctx, tx,
		`INSERT INTO hive_transfers (token_hash, hive_id, hive_number, from_user_id, recipient_email, expires_at, scope)
		VALUES ($1, $2, $3, $4, $5, NOW() + make_interval(days => $6::int), $7)
		RETURNING id`,
		hashHiveTransferToken(token), hiveID, hiveNumber, r.UserID, email, hiveTransferTTLDays, scope)
	if isUniqueViolation(err) {
		return nil, "", publicerror.New("hive already has a pending transfer")
	}
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}

	transfer, err := r.get(ctx, id)
	return transfer, token, err
}

// Cancel withdraws a transfer that was not accepted yet.
func (r *HiveTransfer) Cancel(ctx context.Context, id string) (bool, error) {
	return r.closePending(ctx, `UPDATE hive_transfers SET status='CANCELLED' WHERE id=$1 AND from_user_id=$2 AND status='PENDING'`, id, r.UserID)
}

// Decline lets the holder of the invitation link refuse the hive.
func (r *HiveTransfer) Decline(ctx context.Context, token string) (bool, error) {
	return r.closePending(ctx, `UPDATE hive_transfers SET status='DECLINED' WHERE token_hash=$1 AND from_user_id<>$2 AND status='PENDING'`, hashHiveTransferToken(token), r.UserID)
}

func (r *HiveTransfer) closePending(ctx context.Context, query string, args ...interface{}) (bool, error) {
	result, err := r.Db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// Preview shows what is being transferred. Returns nil if the link does not work anymore.
func (r *HiveTransfer) Preview(ctx context.Context, token string) (*HiveTransferPreview, error) {
	row := struct {
		Scope           HiveTransferScope `db:"scope"`
		HiveNumber      *int              `db:"hive_number"`
		QueenName       *string           `db:"queen_name"`
		BoxCount        int               `db:"box_count"`
		InspectionCount int               `db:"inspection_count"`
		ExpiresAt       string            `db:"expires_at"`
		IsOwn           bool              `db:"is_own"`
	}{}
	err := r.Db.GetContext(ctx, &row,
		`SELECT t.scope, h.hive_number, t.expires_at, t.from_user_id = $2::int AS is_own,
			(SELECT f.name FROM families f WHERE f.hive_id = h.id AND f.user_id = h.user_id AND f.active ORDER BY f.id DESC LIMIT 1) AS queen_name,
			(SELECT COUNT(*) FROM boxes b WHERE b.hive_id = h.id AND b.user_id = h.user_id AND b.active) AS box_count,
			(SELECT COUNT(*) FROM inspections i WHERE i.hive_id = h.id AND i.user_id = h.user_id) AS inspection_count
		FROM hive_transfers t
		INNER JOIN hives h ON h.id = t.hive_id AND h.user_id = t.from_user_id
		WHERE t.token_hash = $1 AND t.status = 'PENDING' AND t.expires_at > NOW()
		  AND h.active AND h.collapse_date IS NULL AND h.merged_into_hive_id IS NULL
		  AND (t.scope = 'HIVE' OR EXISTS (
			SELECT 1 FROM families f WHERE f.hive_id = h.id AND f.user_id = h.user_id AND f.active))`,
		hashHiveTransferToken(token), r.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &HiveTransferPreview{
		Scope:           row.Scope,
		HiveNumber:      row.HiveNumber,
		QueenName:       row.QueenName,
		BoxCount:        row.BoxCount,
		InspectionCount: row.InspectionCount,
		ExpiresAt:       row.ExpiresAt,
		IsOwn:           row.IsOwn,
	}, nil
}

// Accept makes r.UserID the owner of the hive or of its colony, together with the history. All or nothing.
func (r *HiveTransfer) Accept(ctx context.Context, token string, apiaryID string) (*HiveTransfer, *PendingHiveTransferMedia, error) {
	tx, err := r.Db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	transfer := HiveTransfer{}
	err = tx.GetContext(ctx, &transfer,
		`SELECT `+hiveTransferColumns+` FROM hive_transfers
		WHERE token_hash=$1 AND status='PENDING' AND expires_at > NOW() FOR UPDATE`, hashHiveTransferToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errHiveTransferUnavailable
	}
	if err != nil {
		return nil, nil, err
	}
	if transfer.UserID == r.UserID {
		return nil, nil, publicerror.New("you already own this hive")
	}

	var apiaryExists bool
	if err := tx.GetContext(ctx, &apiaryExists,
		`SELECT EXISTS (SELECT 1 FROM apiaries WHERE id=$1 AND user_id=$2 AND active=TRUE)`, apiaryID, r.UserID); err != nil {
		return nil, nil, err
	}
	if !apiaryExists {
		return nil, nil, publicerror.New("apiary not found")
	}

	var lockedHiveID int
	err = tx.GetContext(ctx, &lockedHiveID,
		`SELECT id FROM hives
		WHERE id=$1 AND user_id=$2 AND active=TRUE AND collapse_date IS NULL AND merged_into_hive_id IS NULL
		FOR UPDATE`, transfer.HiveID, transfer.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errHiveTransferUnavailable
	}
	if err != nil {
		return nil, nil, err
	}

	var media *HiveTransferMedia
	if transfer.Scope == HiveTransferScopeColony {
		media, err = moveColony(ctx, tx, transfer, r.UserID, apiaryID)
	} else {
		media, err = moveHive(ctx, tx, transfer, r.UserID, apiaryID)
	}
	if err != nil {
		return nil, nil, err
	}

	payload, err := json.Marshal(media)
	if err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE hive_transfers SET status='ACCEPTED', to_user_id=$1, accepted_at=NOW(), media_payload=$2 WHERE id=$3`,
		r.UserID, string(payload), transfer.ID); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}

	transfer.Status = HiveTransferStatusAccepted
	return &transfer, &PendingHiveTransferMedia{TransferID: transfer.ID, Scope: transfer.Scope, Media: *media}, nil
}

func moveHive(ctx context.Context, tx *sqlx.Tx, transfer HiveTransfer, toUserID string, apiaryID string) (*HiveTransferMedia, error) {
	media, err := collectHiveTransferMedia(ctx, tx, transfer.HiveID, transfer.UserID, toUserID)
	if err != nil {
		return nil, err
	}
	if err := cloneCustomBoxSystems(ctx, tx, transfer.HiveID, transfer.UserID, toUserID); err != nil {
		return nil, err
	}
	return media, moveHiveRows(ctx, tx, transfer.HiveID, transfer.UserID, toUserID, apiaryID)
}

func collectHiveTransferMedia(ctx context.Context, tx *sqlx.Tx, hiveID string, fromUserID string, toUserID string) (*HiveTransferMedia, error) {
	media := &HiveTransferMedia{FrameSideIDs: []int{}, BoxIDs: []int{}, InspectionIDs: []int{}}
	if err := tx.QueryRowxContext(ctx, `SELECT $1::int, $2::int, $3::int`, fromUserID, toUserID, hiveID).
		Scan(&media.FromUserID, &media.ToUserID, &media.HiveID); err != nil {
		return nil, err
	}
	if err := tx.SelectContext(ctx, &media.BoxIDs,
		`SELECT id FROM boxes WHERE hive_id=$1 AND user_id=$2 ORDER BY id`, hiveID, fromUserID); err != nil {
		return nil, err
	}
	if err := tx.SelectContext(ctx, &media.InspectionIDs,
		`SELECT id FROM inspections WHERE hive_id=$1 AND user_id=$2 ORDER BY id`, hiveID, fromUserID); err != nil {
		return nil, err
	}
	err := tx.SelectContext(ctx, &media.FrameSideIDs,
		`SELECT s.id FROM frames_sides s
		INNER JOIN frames f ON s.id IN (f.left_id, f.right_id)
		INNER JOIN boxes b ON b.id = f.box_id
		WHERE b.hive_id=$1 AND b.user_id=$2 AND s.user_id=$2
		ORDER BY s.id`, hiveID, fromUserID)
	return media, err
}

// moveHiveRows changes the owner of the hive and of everything that describes it.
// Not moved: devices (their tokens belong to the sender's account), alerts and warehouse stock.
func moveHiveRows(ctx context.Context, tx *sqlx.Tx, hiveID string, fromUserID string, toUserID string, apiaryID string) error {
	// $1 - hive, $2 - previous owner, $3 - new owner. Children go before the tables they are found through.
	statements := []string{
		`UPDATE frames_sides s SET user_id=$3
		FROM frames f INNER JOIN boxes b ON b.id = f.box_id
		WHERE s.id IN (f.left_id, f.right_id) AND b.hive_id=$1 AND b.user_id=$2 AND s.user_id=$2`,

		`UPDATE frames f SET user_id=$3 FROM boxes b
		WHERE b.id = f.box_id AND b.hive_id=$1 AND b.user_id=$2 AND f.user_id=$2`,

		// Treatments follow the queen. Those of queens that left the hive stay with the sender,
		// the new owner gets a copy, because they are a part of the hive history too.
		`INSERT INTO treatments (user_id, box_id, hive_id, family_id, added, type)
		SELECT $3::int, t.box_id, t.hive_id, t.family_id, t.added, t.type FROM treatments t
		WHERE t.hive_id=$1 AND t.user_id=$2
		  AND NOT EXISTS (SELECT 1 FROM families f WHERE f.id = t.family_id AND f.hive_id=$1 AND f.user_id=$2)`,

		`UPDATE treatments t SET user_id=$3 FROM families f
		WHERE f.id = t.family_id AND f.hive_id=$1 AND f.user_id=$2 AND t.user_id=$2`,

		`UPDATE family_moves m SET user_id=$3 FROM families f
		WHERE f.id = m.family_id AND f.hive_id=$1 AND f.user_id=$2 AND m.user_id=$2`,

		`UPDATE families SET user_id=$3 WHERE hive_id=$1 AND user_id=$2`,

		`UPDATE devices SET hive_id=NULL, box_id=NULL
		WHERE user_id=$2 AND $3::int IS NOT NULL
		  AND (hive_id=$1 OR box_id IN (SELECT id FROM boxes WHERE hive_id=$1 AND user_id=$2))`,

		`UPDATE boxes SET user_id=$3 WHERE hive_id=$1 AND user_id=$2`,
		`UPDATE inspections SET user_id=$3 WHERE hive_id=$1 AND user_id=$2`,
		`UPDATE honey_harvests SET user_id=$3 WHERE hive_id=$1 AND user_id=$2`,

		// dedupe_key is unique per user and can already be taken by the new owner
		`UPDATE hive_logs l SET user_id=$3,
			dedupe_key = CASE WHEN EXISTS (
				SELECT 1 FROM hive_logs o WHERE o.user_id=$3 AND o.dedupe_key = l.dedupe_key
			) THEN NULL ELSE l.dedupe_key END
		WHERE l.hive_id=$1 AND l.user_id=$2`,

		// The map position only makes sense in the previous apiary
		`DELETE FROM hive_placements WHERE hive_id=$1 AND user_id=$2 AND $3::int IS NOT NULL`,
	}
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement, hiveID, fromUserID, toUserID); err != nil {
			return err
		}
	}

	// The number is kept unless the new owner already uses it
	if _, err := tx.ExecContext(ctx,
		`UPDATE hives h SET user_id=$3, apiary_id=$4,
			hive_number = CASE
				WHEN h.hive_number IS NULL OR EXISTS (
					SELECT 1 FROM hives o WHERE o.user_id=$3 AND o.active AND o.hive_number = h.hive_number
				) THEN (SELECT COALESCE(MAX(o.hive_number), 0) + 1 FROM hives o WHERE o.user_id=$3 AND o.active)
				ELSE h.hive_number END
		WHERE h.id=$1 AND h.user_id=$2`, hiveID, fromUserID, toUserID, apiaryID); err != nil {
		return err
	}

	_, err := tx.ExecContext(ctx,
		`INSERT INTO hive_logs (user_id, hive_id, action, title, source, related_hives)
		VALUES ($1, $2, 'OWNERSHIP_TRANSFERRED', 'Hive received from another beekeeper', 'system', '[]')`,
		toUserID, hiveID)
	return err
}

// ListPendingMedia returns accepted transfers whose photos still belong to the previous owner.
func (r *HiveTransfer) ListPendingMedia(ctx context.Context) ([]*PendingHiveTransferMedia, error) {
	rows := []struct {
		ID      string            `db:"id"`
		Scope   HiveTransferScope `db:"scope"`
		Payload string            `db:"media_payload"`
	}{}
	// updated_at is bumped on every failure, so a broken row cannot block the others
	if err := r.Db.SelectContext(ctx, &rows,
		`SELECT id, scope, media_payload FROM hive_transfers
		WHERE status='ACCEPTED' AND media_synced_at IS NULL AND media_payload IS NOT NULL
		ORDER BY updated_at LIMIT 20`); err != nil {
		return nil, err
	}

	pending := make([]*PendingHiveTransferMedia, 0, len(rows))
	for _, row := range rows {
		item := &PendingHiveTransferMedia{TransferID: row.ID, Scope: row.Scope}
		if err := json.Unmarshal([]byte(row.Payload), &item.Media); err != nil {
			return nil, err
		}
		pending = append(pending, item)
	}
	return pending, nil
}

// SaveMediaResult records an attempt to hand over the photos.
func (r *HiveTransfer) SaveMediaResult(ctx context.Context, transferID string, synced bool) error {
	_, err := r.Db.ExecContext(ctx,
		`UPDATE hive_transfers SET updated_at=NOW(), media_synced_at = CASE WHEN $2::boolean THEN NOW() END WHERE id=$1`,
		transferID, synced)
	return err
}
