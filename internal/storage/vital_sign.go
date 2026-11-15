package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/archer-developer/miranda-medical-card/internal/normalization"
)

// VitalSignRepository mirrors docs/domain/09-lab-result-and-vital-sign.md §6.
// Rows come from two sources (docs/adr/012-self-reported-vital-signs.md):
// documents (DocumentID set, replaced wholesale by ReplaceForDocument) and
// users (SourceType self_reported, DocumentID empty, added one at a time by
// Add and removed by Remove). ListByUser and LatestByType return both.
type VitalSignRepository interface {
	Add(ctx context.Context, v normalization.VitalSign) error
	// Get returns one of userID's vital signs by id, or ErrNotFound.
	Get(ctx context.Context, id, userID string) (normalization.VitalSign, error)
	// Remove deletes one of userID's self-reported vital signs. A
	// document-derived row is never removed here — it belongs to its
	// document (removed or replaced with it), so Remove leaves it alone.
	Remove(ctx context.Context, id, userID string) error
	ListByUser(ctx context.Context, userID string) ([]normalization.VitalSign, error)
	ListByDocument(ctx context.Context, documentID string) ([]normalization.VitalSign, error)
	ReplaceForDocument(ctx context.Context, documentID string, signs []normalization.VitalSign) error
	// LatestByType returns, for each Type userID has at least one
	// VitalSign for, the single most recent one (by MeasuredAt) — used by
	// ProfileBuilder (see docs/domain/05-medical-profile.md §3).
	LatestByType(ctx context.Context, userID string) (map[string]normalization.VitalSign, error)
}

type sqliteVitalSignRepository struct {
	db *sql.DB
}

// NewVitalSignRepository builds a VitalSignRepository backed by s.
func NewVitalSignRepository(s *Store) VitalSignRepository {
	return &sqliteVitalSignRepository{db: s.db}
}

const vitalSignSelectColumns = `SELECT id, user_id, document_id, type, systolic, diastolic, value, unit, measured_at, source_type, logged_by, note`

const vitalSignInsert = `
	INSERT INTO vital_signs (id, user_id, document_id, type, systolic, diastolic, value, unit, measured_at, source_type, logged_by, note)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// sourceTypeOrDocument stores an unset SourceType as document — every
// row Normalize builds leaves it empty.
func sourceTypeOrDocument(v normalization.VitalSign) string {
	if v.SourceType == "" {
		return normalization.VitalSignSourceDocument
	}
	return v.SourceType
}

func (r *sqliteVitalSignRepository) Add(ctx context.Context, v normalization.VitalSign) error {
	_, err := r.db.ExecContext(ctx, vitalSignInsert,
		v.ID, v.UserID, v.DocumentID, v.Type, v.Systolic, v.Diastolic, v.Value, v.Unit, nullUnix(v.MeasuredAt),
		sourceTypeOrDocument(v), v.LoggedBy, v.Note,
	)
	if err != nil {
		return fmt.Errorf("storage: add vital sign: %w", err)
	}
	return nil
}

func (r *sqliteVitalSignRepository) Get(ctx context.Context, id, userID string) (normalization.VitalSign, error) {
	rows, err := r.db.QueryContext(ctx, vitalSignSelectColumns+` FROM vital_signs WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return normalization.VitalSign{}, fmt.Errorf("storage: get vital sign: %w", err)
	}
	defer func() { _ = rows.Close() }()
	signs, err := scanVitalSigns(rows)
	if err != nil {
		return normalization.VitalSign{}, err
	}
	if len(signs) == 0 {
		return normalization.VitalSign{}, ErrNotFound
	}
	return signs[0], nil
}

func (r *sqliteVitalSignRepository) Remove(ctx context.Context, id, userID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM vital_signs WHERE id = ? AND user_id = ? AND source_type = ?`,
		id, userID, normalization.VitalSignSourceSelfReported)
	if err != nil {
		return fmt.Errorf("storage: remove vital sign: %w", err)
	}
	return nil
}

func (r *sqliteVitalSignRepository) ListByUser(ctx context.Context, userID string) ([]normalization.VitalSign, error) {
	rows, err := r.db.QueryContext(ctx, vitalSignSelectColumns+` FROM vital_signs WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("storage: list vital signs by user: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanVitalSigns(rows)
}

// errEmptyDocumentID guards the two document-scoped methods: self-reported
// rows have an empty document_id, so an empty documentID would otherwise
// list — or, in ReplaceForDocument, delete — every user's self-reported
// measurements.
var errEmptyDocumentID = errors.New("storage: vital signs: documentID must not be empty")

func (r *sqliteVitalSignRepository) ListByDocument(ctx context.Context, documentID string) ([]normalization.VitalSign, error) {
	if documentID == "" {
		return nil, errEmptyDocumentID
	}
	rows, err := r.db.QueryContext(ctx, vitalSignSelectColumns+` FROM vital_signs WHERE document_id = ?`, documentID)
	if err != nil {
		return nil, fmt.Errorf("storage: list vital signs by document: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanVitalSigns(rows)
}

func (r *sqliteVitalSignRepository) ReplaceForDocument(ctx context.Context, documentID string, signs []normalization.VitalSign) error {
	if documentID == "" {
		return errEmptyDocumentID
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: replace vital signs: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM vital_signs WHERE document_id = ?`, documentID); err != nil {
		return fmt.Errorf("storage: replace vital signs: delete: %w", err)
	}
	for _, v := range signs {
		_, err := tx.ExecContext(ctx, vitalSignInsert,
			v.ID, v.UserID, documentID, v.Type, v.Systolic, v.Diastolic, v.Value, v.Unit, nullUnix(v.MeasuredAt),
			normalization.VitalSignSourceDocument, "", v.Note,
		)
		if err != nil {
			return fmt.Errorf("storage: replace vital signs: insert: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: replace vital signs: commit: %w", err)
	}
	return nil
}

func (r *sqliteVitalSignRepository) LatestByType(ctx context.Context, userID string) (map[string]normalization.VitalSign, error) {
	all, err := r.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]normalization.VitalSign)
	for _, v := range all {
		current, ok := latest[v.Type]
		if !ok || isAfter(v.MeasuredAt, current.MeasuredAt) {
			latest[v.Type] = v
		}
	}
	return latest, nil
}

func scanVitalSigns(rows *sql.Rows) ([]normalization.VitalSign, error) {
	var result []normalization.VitalSign
	for rows.Next() {
		var v normalization.VitalSign
		var measuredAt sql.NullInt64
		if err := rows.Scan(&v.ID, &v.UserID, &v.DocumentID, &v.Type, &v.Systolic, &v.Diastolic, &v.Value, &v.Unit, &measuredAt,
			&v.SourceType, &v.LoggedBy, &v.Note); err != nil {
			return nil, fmt.Errorf("storage: scan vital sign: %w", err)
		}
		v.MeasuredAt = timePtr(measuredAt)
		result = append(result, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate vital signs: %w", err)
	}
	return result, nil
}
