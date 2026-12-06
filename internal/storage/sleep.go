package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Sleep types (docs/adr/013-diaper-and-sleep-journals.md §4). The caller
// names the type — it is never inferred from the clock, since a night
// sleep that began at 19:00 and a nap that ran until 19:00 are both real.
const (
	SleepTypeNap   = "nap"
	SleepTypeNight = "night"
)

// SleepTypes lists every type in display order.
var SleepTypes = []string{SleepTypeNap, SleepTypeNight}

// SleepTypeAuto is an input-only type: the MCP layer replaces it with nap or
// night from the local start time before anything reaches the Pipeline, so
// it is never stored and is not in SleepTypes.
const SleepTypeAuto = "auto"

// NightStartHour and NightEndHour bound the local-time window that "auto"
// treats as night: [23:00, 07:00).
const (
	NightStartHour = 23
	NightEndHour   = 7
)

// AutoSleepType returns night if started, in loc, falls in [23:00, 07:00),
// nap otherwise.
func AutoSleepType(started time.Time, loc *time.Location) string {
	if h := started.In(loc).Hour(); h >= NightStartHour || h < NightEndHour {
		return SleepTypeNight
	}
	return SleepTypeNap
}

// SleepPlaces lists every allowed place; the field itself is optional.
var SleepPlaces = []string{"crib", "arms", "stroller", "parents_bed", "other"}

// Sleep mirrors docs/adr/013-diaper-and-sleep-journals.md §4 — one sleep in
// a baby's sleep journal (journal_sleep).
type Sleep struct {
	ID       string
	UserID   string
	LoggedBy string
	Type     string
	// StartedAt is truncated to the minute by the Pipeline.
	StartedAt time.Time
	// EndedAt nil is an open sleep — still going as far as the journal
	// knows. At most one per user (enforced in internal/pipeline).
	EndedAt *time.Time
	// Place is empty when not stated.
	Place string
	// Wakeups is the number of night wakings, night sleeps only; nil is
	// not stated, which is not the same as 0.
	Wakeups  *int
	Note     string
	LoggedAt time.Time
}

// SleepRepository is journal_sleep's repository. Totals are computed in Go
// by internal/ask.SleepProvider, as for the other journals.
type SleepRepository interface {
	Add(ctx context.Context, s Sleep) (Sleep, error)
	Get(ctx context.Context, id, userID string) (Sleep, error)
	Remove(ctx context.Context, id, userID string) error
	// ListByUser returns userID's sleeps with StartedAt inside filter,
	// oldest first, open ones included. A sleep that began before
	// filter.From but ended inside the range is not returned — callers who
	// need overlap widen From by the longest possible sleep.
	ListByUser(ctx context.Context, userID string, filter DateRange) ([]Sleep, error)
	// GetOpen returns userID's open sleep, or ErrNotFound.
	GetOpen(ctx context.Context, userID string) (Sleep, error)
	// GetLatest returns userID's sleep with the latest StartedAt, or
	// ErrNotFound.
	GetLatest(ctx context.Context, userID string) (Sleep, error)
	// Update overwrites every editable field of s (matched by ID and
	// UserID); ID, UserID, LoggedBy and LoggedAt stay. ErrNotFound if no
	// such row. Validation is the Pipeline's job.
	Update(ctx context.Context, s Sleep) (Sleep, error)
	// Finish closes the open sleep id: sets EndedAt and, if wakeups is
	// non-nil, Wakeups. ErrNotFound if id isn't userID's open sleep.
	Finish(ctx context.Context, id, userID string, endedAt time.Time, wakeups *int) (Sleep, error)
}

type sqliteSleepRepository struct {
	db *sql.DB
}

// NewSleepRepository builds a SleepRepository backed by s.
func NewSleepRepository(s *Store) SleepRepository {
	return &sqliteSleepRepository{db: s.db}
}

const sleepSelectColumns = `SELECT id, user_id, logged_by, type, started_at, ended_at, place, wakeups, note, logged_at`

func (r *sqliteSleepRepository) Add(ctx context.Context, s Sleep) (Sleep, error) {
	if s.ID == "" {
		s.ID = "slp_" + uuid.New().String()
	}
	if s.LoggedAt.IsZero() {
		s.LoggedAt = time.Now().UTC()
	}
	if s.StartedAt.IsZero() {
		s.StartedAt = s.LoggedAt
	}
	if s.LoggedBy == "" {
		s.LoggedBy = s.UserID
	}
	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO journal_sleep (id, user_id, logged_by, type, started_at, ended_at, place, wakeups, note, logged_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.LoggedBy, s.Type, s.StartedAt.Unix(), nullUnix(s.EndedAt), s.Place, nullInt(s.Wakeups), s.Note, s.LoggedAt.Unix(),
	); err != nil {
		return Sleep{}, fmt.Errorf("storage: add sleep: %w", err)
	}
	return s, nil
}

func (r *sqliteSleepRepository) Get(ctx context.Context, id, userID string) (Sleep, error) {
	s, err := scanSleep(r.db.QueryRowContext(ctx, sleepSelectColumns+` FROM journal_sleep WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Sleep{}, ErrNotFound
	}
	if err != nil {
		return Sleep{}, fmt.Errorf("storage: get sleep: %w", err)
	}
	return s, nil
}

func (r *sqliteSleepRepository) GetOpen(ctx context.Context, userID string) (Sleep, error) {
	s, err := scanSleep(r.db.QueryRowContext(ctx, sleepSelectColumns+` FROM journal_sleep WHERE user_id = ? AND ended_at IS NULL ORDER BY started_at DESC LIMIT 1`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Sleep{}, ErrNotFound
	}
	if err != nil {
		return Sleep{}, fmt.Errorf("storage: get open sleep: %w", err)
	}
	return s, nil
}

func (r *sqliteSleepRepository) GetLatest(ctx context.Context, userID string) (Sleep, error) {
	s, err := scanSleep(r.db.QueryRowContext(ctx, sleepSelectColumns+` FROM journal_sleep WHERE user_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Sleep{}, ErrNotFound
	}
	if err != nil {
		return Sleep{}, fmt.Errorf("storage: get latest sleep: %w", err)
	}
	return s, nil
}

func (r *sqliteSleepRepository) Update(ctx context.Context, s Sleep) (Sleep, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE journal_sleep SET type = ?, started_at = ?, ended_at = ?, place = ?, wakeups = ?, note = ?
		WHERE id = ? AND user_id = ?`,
		s.Type, s.StartedAt.Unix(), nullUnix(s.EndedAt), s.Place, nullInt(s.Wakeups), s.Note, s.ID, s.UserID)
	if err != nil {
		return Sleep{}, fmt.Errorf("storage: update sleep: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Sleep{}, ErrNotFound
	}
	return r.Get(ctx, s.ID, s.UserID)
}

func (r *sqliteSleepRepository) Finish(ctx context.Context, id, userID string, endedAt time.Time, wakeups *int) (Sleep, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE journal_sleep SET ended_at = ?, wakeups = COALESCE(?, wakeups)
		WHERE id = ? AND user_id = ? AND ended_at IS NULL`,
		endedAt.Unix(), nullInt(wakeups), id, userID)
	if err != nil {
		return Sleep{}, fmt.Errorf("storage: finish sleep: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Sleep{}, ErrNotFound
	}
	return r.Get(ctx, id, userID)
}

func (r *sqliteSleepRepository) Remove(ctx context.Context, id, userID string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM journal_sleep WHERE id = ? AND user_id = ?`, id, userID); err != nil {
		return fmt.Errorf("storage: remove sleep: %w", err)
	}
	return nil
}

func (r *sqliteSleepRepository) ListByUser(ctx context.Context, userID string, filter DateRange) ([]Sleep, error) {
	query := sleepSelectColumns + ` FROM journal_sleep WHERE user_id = ?`
	args := []any{userID}
	if filter.From != nil {
		query += ` AND started_at >= ?`
		args = append(args, filter.From.Unix())
	}
	if filter.To != nil {
		query += ` AND started_at <= ?`
		args = append(args, filter.To.Unix())
	}
	query += ` ORDER BY started_at ASC, id ASC`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list sleeps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var result []Sleep
	for rows.Next() {
		s, err := scanSleep(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan sleep: %w", err)
		}
		result = append(result, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate sleeps: %w", err)
	}
	return result, nil
}

func scanSleep(s rowScanner) (Sleep, error) {
	var sl Sleep
	var startedAt, loggedAt int64
	var endedAt, wakeups sql.NullInt64
	if err := s.Scan(&sl.ID, &sl.UserID, &sl.LoggedBy, &sl.Type, &startedAt, &endedAt, &sl.Place, &wakeups, &sl.Note, &loggedAt); err != nil {
		return Sleep{}, err
	}
	sl.StartedAt = time.Unix(startedAt, 0).UTC()
	sl.LoggedAt = time.Unix(loggedAt, 0).UTC()
	sl.EndedAt = timePtr(endedAt)
	sl.Wakeups = intPtr(wakeups)
	return sl, nil
}
