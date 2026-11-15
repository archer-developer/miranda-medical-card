package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// FetalMovement mirrors docs/adr/011-journals.md §6 — one entry in the
// fetal-movement journal: either a single noticed episode ("шевеления
// ребенка", Count nil) or a counted window ("10 за 2 часа", Count 10,
// WindowMinutes 120). Lives in journal_fetal_movements, never in
// timeline_events — see that ADR's §1.2 for why.
type FetalMovement struct {
	ID     string
	UserID string
	// LoggedBy is the userId of whoever made the entry — the owner
	// herself, or someone in her writable_with (docs/adr/011-journals.md §3).
	LoggedBy   string
	OccurredAt time.Time
	// Count/WindowMinutes are nil when the user didn't state them — never
	// estimated by the caller (docs/adr/011-journals.md §4).
	Count         *int
	WindowMinutes *int
	Note          string
	LoggedAt      time.Time
}

// FetalMovementRepository is journal_fetal_movements' repository. There is
// deliberately no aggregate query here: household-scale volumes (tens of
// rows a day) make loading a date range and summing in Go
// (internal/ask.FetalMovementProvider) both cheap and far easier to test
// than SQL that has to bucket by a user's local day.
type FetalMovementRepository interface {
	Add(ctx context.Context, m FetalMovement) (FetalMovement, error)
	Get(ctx context.Context, id, userID string) (FetalMovement, error)
	Remove(ctx context.Context, id, userID string) error
	// ListByUser returns userID's entries with OccurredAt inside filter,
	// oldest first.
	ListByUser(ctx context.Context, userID string, filter DateRange) ([]FetalMovement, error)
}

type sqliteFetalMovementRepository struct {
	db *sql.DB
}

// NewFetalMovementRepository builds a FetalMovementRepository backed by s.
func NewFetalMovementRepository(s *Store) FetalMovementRepository {
	return &sqliteFetalMovementRepository{db: s.db}
}

const fetalMovementSelectColumns = `SELECT id, user_id, logged_by, occurred_at, count, window_minutes, note, logged_at`

func (r *sqliteFetalMovementRepository) Add(ctx context.Context, m FetalMovement) (FetalMovement, error) {
	if m.ID == "" {
		m.ID = "fmov_" + uuid.New().String()
	}
	if m.LoggedAt.IsZero() {
		m.LoggedAt = time.Now().UTC()
	}
	if m.OccurredAt.IsZero() {
		m.OccurredAt = m.LoggedAt
	}
	if m.LoggedBy == "" {
		m.LoggedBy = m.UserID
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO journal_fetal_movements (id, user_id, logged_by, occurred_at, count, window_minutes, note, logged_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.UserID, m.LoggedBy, m.OccurredAt.Unix(), nullInt(m.Count), nullInt(m.WindowMinutes), m.Note, m.LoggedAt.Unix(),
	)
	if err != nil {
		return FetalMovement{}, fmt.Errorf("storage: add fetal movement: %w", err)
	}
	return m, nil
}

func (r *sqliteFetalMovementRepository) Get(ctx context.Context, id, userID string) (FetalMovement, error) {
	row := r.db.QueryRowContext(ctx, fetalMovementSelectColumns+` FROM journal_fetal_movements WHERE id = ? AND user_id = ?`, id, userID)
	m, err := scanFetalMovement(row)
	if errors.Is(err, sql.ErrNoRows) {
		return FetalMovement{}, ErrNotFound
	}
	if err != nil {
		return FetalMovement{}, fmt.Errorf("storage: get fetal movement: %w", err)
	}
	return m, nil
}

func (r *sqliteFetalMovementRepository) Remove(ctx context.Context, id, userID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM journal_fetal_movements WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return fmt.Errorf("storage: remove fetal movement: %w", err)
	}
	return nil
}

func (r *sqliteFetalMovementRepository) ListByUser(ctx context.Context, userID string, filter DateRange) ([]FetalMovement, error) {
	query := fetalMovementSelectColumns + ` FROM journal_fetal_movements WHERE user_id = ?`
	args := []any{userID}
	if filter.From != nil {
		query += ` AND occurred_at >= ?`
		args = append(args, filter.From.Unix())
	}
	if filter.To != nil {
		query += ` AND occurred_at <= ?`
		args = append(args, filter.To.Unix())
	}
	query += ` ORDER BY occurred_at ASC, id ASC`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list fetal movements: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var result []FetalMovement
	for rows.Next() {
		m, err := scanFetalMovement(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan fetal movement: %w", err)
		}
		result = append(result, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate fetal movements: %w", err)
	}
	return result, nil
}

func scanFetalMovement(s rowScanner) (FetalMovement, error) {
	var m FetalMovement
	var occurredAt, loggedAt int64
	var count, window sql.NullInt64
	if err := s.Scan(&m.ID, &m.UserID, &m.LoggedBy, &occurredAt, &count, &window, &m.Note, &loggedAt); err != nil {
		return FetalMovement{}, err
	}
	m.OccurredAt = time.Unix(occurredAt, 0).UTC()
	m.LoggedAt = time.Unix(loggedAt, 0).UTC()
	m.Count = intPtr(count)
	m.WindowMinutes = intPtr(window)
	return m, nil
}

// nullInt/intPtr are nullUnix/timePtr's (sqltime.go) counterparts for a
// nullable INTEGER that isn't a timestamp.
func nullInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

func intPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}
