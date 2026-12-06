package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Diaper types (docs/adr/013-diaper-and-sleep-journals.md §3). Stool fields
// are allowed only on dirty and mixed — enforced in internal/pipeline.
const (
	DiaperTypeWet   = "wet"
	DiaperTypeDirty = "dirty"
	DiaperTypeMixed = "mixed"
	// DiaperTypeDry is "checked, nothing in it" — a change that did
	// happen, which is why it is a type rather than the absence of an entry.
	DiaperTypeDry = "dry"
)

// DiaperTypes lists every type in display order.
var DiaperTypes = []string{DiaperTypeWet, DiaperTypeDirty, DiaperTypeMixed, DiaperTypeDry}

// StoolColors lists every stool colour in display order. red, white and black are the ones a
// parent should mention to a paediatrician (see ask.DiaperProvider).
var StoolColors = []string{"yellow", "green", "brown", "black", "red", "white"}

// StoolConsistencies lists every consistency in display order.
var StoolConsistencies = []string{"liquid", "soft", "formed", "hard"}

// Diaper mirrors docs/adr/013-diaper-and-sleep-journals.md §3 — one diaper
// change in a baby's diaper journal (journal_diaper).
type Diaper struct {
	ID       string
	UserID   string
	LoggedBy string
	Type     string
	// ChangedAt is truncated to the minute by the Pipeline.
	ChangedAt time.Time
	// StoolColor/StoolConsistency: dirty and mixed only; empty = not stated.
	StoolColor       string
	StoolConsistency string
	Note             string
	LoggedAt         time.Time
}

// DiaperRepository is journal_diaper's repository. Like FeedingRepository
// it has no aggregate query: totals are computed in Go by
// internal/ask.DiaperProvider over a ListByUser range.
type DiaperRepository interface {
	Add(ctx context.Context, d Diaper) (Diaper, error)
	Get(ctx context.Context, id, userID string) (Diaper, error)
	Remove(ctx context.Context, id, userID string) error
	// ListByUser returns userID's changes with ChangedAt inside filter,
	// oldest first.
	ListByUser(ctx context.Context, userID string, filter DateRange) ([]Diaper, error)
}

type sqliteDiaperRepository struct {
	db *sql.DB
}

// NewDiaperRepository builds a DiaperRepository backed by s.
func NewDiaperRepository(s *Store) DiaperRepository {
	return &sqliteDiaperRepository{db: s.db}
}

const diaperSelectColumns = `SELECT id, user_id, logged_by, type, changed_at, stool_color, stool_consistency, note, logged_at`

func (r *sqliteDiaperRepository) Add(ctx context.Context, d Diaper) (Diaper, error) {
	if d.ID == "" {
		d.ID = "diap_" + uuid.New().String()
	}
	if d.LoggedAt.IsZero() {
		d.LoggedAt = time.Now().UTC()
	}
	if d.ChangedAt.IsZero() {
		d.ChangedAt = d.LoggedAt
	}
	if d.LoggedBy == "" {
		d.LoggedBy = d.UserID
	}
	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO journal_diaper (id, user_id, logged_by, type, changed_at, stool_color, stool_consistency, note, logged_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.UserID, d.LoggedBy, d.Type, d.ChangedAt.Unix(), d.StoolColor, d.StoolConsistency, d.Note, d.LoggedAt.Unix(),
	); err != nil {
		return Diaper{}, fmt.Errorf("storage: add diaper: %w", err)
	}
	return d, nil
}

func (r *sqliteDiaperRepository) Get(ctx context.Context, id, userID string) (Diaper, error) {
	d, err := scanDiaper(r.db.QueryRowContext(ctx, diaperSelectColumns+` FROM journal_diaper WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Diaper{}, ErrNotFound
	}
	if err != nil {
		return Diaper{}, fmt.Errorf("storage: get diaper: %w", err)
	}
	return d, nil
}

func (r *sqliteDiaperRepository) Remove(ctx context.Context, id, userID string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM journal_diaper WHERE id = ? AND user_id = ?`, id, userID); err != nil {
		return fmt.Errorf("storage: remove diaper: %w", err)
	}
	return nil
}

func (r *sqliteDiaperRepository) ListByUser(ctx context.Context, userID string, filter DateRange) ([]Diaper, error) {
	query := diaperSelectColumns + ` FROM journal_diaper WHERE user_id = ?`
	args := []any{userID}
	if filter.From != nil {
		query += ` AND changed_at >= ?`
		args = append(args, filter.From.Unix())
	}
	if filter.To != nil {
		query += ` AND changed_at <= ?`
		args = append(args, filter.To.Unix())
	}
	query += ` ORDER BY changed_at ASC, id ASC`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list diapers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []Diaper
	for rows.Next() {
		d, err := scanDiaper(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan diaper: %w", err)
		}
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate diapers: %w", err)
	}
	return result, nil
}

func scanDiaper(s rowScanner) (Diaper, error) {
	var d Diaper
	var changedAt, loggedAt int64
	if err := s.Scan(&d.ID, &d.UserID, &d.LoggedBy, &d.Type, &changedAt, &d.StoolColor, &d.StoolConsistency, &d.Note, &loggedAt); err != nil {
		return Diaper{}, err
	}
	d.ChangedAt = time.Unix(changedAt, 0).UTC()
	d.LoggedAt = time.Unix(loggedAt, 0).UTC()
	return d, nil
}
