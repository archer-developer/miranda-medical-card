package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Feeding types (docs/adr/011-journals.md §4). Each type allows only its
// own amount fields — enforced in internal/pipeline, not here.
const (
	FeedingTypeBreast        = "breast"
	FeedingTypeExpressedMilk = "expressed_milk"
	FeedingTypeFormula       = "formula"
	FeedingTypeWater         = "water"
	FeedingTypeSolids        = "solids"
)

// FeedingTypes lists every type in display order.
var FeedingTypes = []string{FeedingTypeBreast, FeedingTypeExpressedMilk, FeedingTypeFormula, FeedingTypeWater, FeedingTypeSolids}

// Breast sides.
const (
	BreastSideLeft  = "left"
	BreastSideRight = "right"
	BreastSideBoth  = "both"
)

// Feeding mirrors docs/adr/011-journals.md §5 — one feeding session in a
// baby's feeding journal (journal_feeding). Amount pointers are nil when
// not stated, which is not the same as 0 ("предложили 120, не стал пить"
// is EatenMl 0).
type Feeding struct {
	ID       string
	UserID   string
	LoggedBy string
	Type     string
	// StartedAt is truncated to the minute by the Pipeline.
	StartedAt time.Time
	EndedAt   *time.Time
	// BreastSide/LeftMinutes/RightMinutes: breast only.
	BreastSide   string
	LeftMinutes  *int
	RightMinutes *int
	// EatenMl: expressed_milk, formula, water; OfferedMl: expressed_milk,
	// formula. Ready-to-drink volume, never formula powder.
	EatenMl   *int
	OfferedMl *int
	// FormulaName: formula only.
	FormulaName string
	// Foods: solids only, at least one.
	Foods    []FeedingFood
	Note     string
	LoggedAt time.Time
}

// FeedingFood is one food in a solids feeding.
type FeedingFood struct {
	Food   string
	EatenG *int
	// FirstTime marks the first time this food was ever given — what lets
	// medical.ask connect "new food → rash the next day".
	FirstTime bool
}

// FeedingPatch is what Finish writes onto an open feeding: its end and
// the amount fields after medical.finish_feeding's merge. Every field is
// written exactly as given — nil stores NULL, "" stores "" — because the
// caller (internal/pipeline.FinishFeeding) has already merged the request
// over the stored row and validated the result as a whole.
type FeedingPatch struct {
	EndedAt      time.Time
	BreastSide   string
	LeftMinutes  *int
	RightMinutes *int
	EatenMl      *int
	OfferedMl    *int
	FormulaName  string
	Note         string
}

// FeedingRepository is journal_feeding's repository. Like
// FetalMovementRepository it has no aggregate query: totals are computed
// in Go by internal/ask.FeedingProvider over a ListByUser range.
type FeedingRepository interface {
	// Add stores f and its Foods in one transaction.
	Add(ctx context.Context, f Feeding) (Feeding, error)
	Get(ctx context.Context, id, userID string) (Feeding, error)
	// Finish closes the open feeding id (one with no EndedAt) with patch
	// and returns the stored row. ErrNotFound if id isn't userID's or is
	// already finished: the UPDATE matches only ended_at IS NULL, so of two
	// concurrent finishes exactly one writes. Type, StartedAt, LoggedBy and
	// Foods never change.
	Finish(ctx context.Context, id, userID string, patch FeedingPatch) (Feeding, error)
	// Remove deletes the feeding; its foods go with it (ON DELETE CASCADE).
	Remove(ctx context.Context, id, userID string) error
	// ListByUser returns userID's feedings with StartedAt inside filter,
	// oldest first, Foods filled in.
	ListByUser(ctx context.Context, userID string, filter DateRange) ([]Feeding, error)
}

type sqliteFeedingRepository struct {
	db *sql.DB
}

// NewFeedingRepository builds a FeedingRepository backed by s.
func NewFeedingRepository(s *Store) FeedingRepository {
	return &sqliteFeedingRepository{db: s.db}
}

const feedingSelectColumns = `SELECT id, user_id, logged_by, type, started_at, ended_at, breast_side, left_minutes, right_minutes, eaten_ml, offered_ml, formula_name, note, logged_at`

func (r *sqliteFeedingRepository) Add(ctx context.Context, f Feeding) (Feeding, error) {
	if f.ID == "" {
		f.ID = "feed_" + uuid.New().String()
	}
	if f.LoggedAt.IsZero() {
		f.LoggedAt = time.Now().UTC()
	}
	if f.StartedAt.IsZero() {
		f.StartedAt = f.LoggedAt
	}
	if f.LoggedBy == "" {
		f.LoggedBy = f.UserID
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Feeding{}, fmt.Errorf("storage: add feeding: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO journal_feeding (id, user_id, logged_by, type, started_at, ended_at, breast_side, left_minutes, right_minutes, eaten_ml, offered_ml, formula_name, note, logged_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.UserID, f.LoggedBy, f.Type, f.StartedAt.Unix(), nullUnix(f.EndedAt), f.BreastSide,
		nullInt(f.LeftMinutes), nullInt(f.RightMinutes), nullInt(f.EatenMl), nullInt(f.OfferedMl),
		f.FormulaName, f.Note, f.LoggedAt.Unix(),
	); err != nil {
		return Feeding{}, fmt.Errorf("storage: add feeding: %w", err)
	}
	for i, food := range f.Foods {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO journal_feeding_foods (feeding_id, position, food, eaten_g, first_time) VALUES (?, ?, ?, ?, ?)`,
			f.ID, i, food.Food, nullInt(food.EatenG), food.FirstTime,
		); err != nil {
			return Feeding{}, fmt.Errorf("storage: add feeding food: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Feeding{}, fmt.Errorf("storage: add feeding: commit: %w", err)
	}
	return f, nil
}

func (r *sqliteFeedingRepository) Get(ctx context.Context, id, userID string) (Feeding, error) {
	row := r.db.QueryRowContext(ctx, feedingSelectColumns+` FROM journal_feeding WHERE id = ? AND user_id = ?`, id, userID)
	f, err := scanFeeding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Feeding{}, ErrNotFound
	}
	if err != nil {
		return Feeding{}, fmt.Errorf("storage: get feeding: %w", err)
	}
	feedings := []Feeding{f}
	if err := r.loadFoods(ctx, feedings); err != nil {
		return Feeding{}, err
	}
	return feedings[0], nil
}

func (r *sqliteFeedingRepository) Finish(ctx context.Context, id, userID string, patch FeedingPatch) (Feeding, error) {
	res, err := r.db.ExecContext(ctx, `
		UPDATE journal_feeding SET ended_at = ?, breast_side = ?, left_minutes = ?, right_minutes = ?, eaten_ml = ?, offered_ml = ?, formula_name = ?, note = ?
		WHERE id = ? AND user_id = ? AND ended_at IS NULL`,
		patch.EndedAt.Unix(), patch.BreastSide, nullInt(patch.LeftMinutes), nullInt(patch.RightMinutes),
		nullInt(patch.EatenMl), nullInt(patch.OfferedMl), patch.FormulaName, patch.Note, id, userID)
	if err != nil {
		return Feeding{}, fmt.Errorf("storage: finish feeding: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Feeding{}, ErrNotFound
	}
	return r.Get(ctx, id, userID)
}

func (r *sqliteFeedingRepository) Remove(ctx context.Context, id, userID string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM journal_feeding WHERE id = ? AND user_id = ?`, id, userID); err != nil {
		return fmt.Errorf("storage: remove feeding: %w", err)
	}
	return nil
}

func (r *sqliteFeedingRepository) ListByUser(ctx context.Context, userID string, filter DateRange) ([]Feeding, error) {
	query := feedingSelectColumns + ` FROM journal_feeding WHERE user_id = ?`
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
		return nil, fmt.Errorf("storage: list feedings: %w", err)
	}
	var result []Feeding
	for rows.Next() {
		f, err := scanFeeding(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("storage: scan feeding: %w", err)
		}
		result = append(result, f)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("storage: iterate feedings: %w", err)
	}
	// Closed before loadFoods runs its own query: the pool is capped at
	// one connection (see Open), so a still-open rows would deadlock it.
	_ = rows.Close()
	if err := r.loadFoods(ctx, result); err != nil {
		return nil, err
	}
	return result, nil
}

// loadFoods fills Foods for every solids feeding in feedings with one
// query.
func (r *sqliteFeedingRepository) loadFoods(ctx context.Context, feedings []Feeding) error {
	index := map[string]int{}
	var ids []any
	for i, f := range feedings {
		if f.Type == FeedingTypeSolids {
			index[f.ID] = i
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT feeding_id, food, eaten_g, first_time FROM journal_feeding_foods WHERE feeding_id IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY feeding_id, position`, ids...)
	if err != nil {
		return fmt.Errorf("storage: list feeding foods: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var feedingID string
		var food FeedingFood
		var eatenG sql.NullInt64
		if err := rows.Scan(&feedingID, &food.Food, &eatenG, &food.FirstTime); err != nil {
			return fmt.Errorf("storage: scan feeding food: %w", err)
		}
		food.EatenG = intPtr(eatenG)
		i := index[feedingID]
		feedings[i].Foods = append(feedings[i].Foods, food)
	}
	return rows.Err()
}

func scanFeeding(s rowScanner) (Feeding, error) {
	var f Feeding
	var startedAt, loggedAt int64
	var endedAt, left, right, eaten, offered sql.NullInt64
	if err := s.Scan(&f.ID, &f.UserID, &f.LoggedBy, &f.Type, &startedAt, &endedAt, &f.BreastSide,
		&left, &right, &eaten, &offered, &f.FormulaName, &f.Note, &loggedAt); err != nil {
		return Feeding{}, err
	}
	f.StartedAt = time.Unix(startedAt, 0).UTC()
	f.LoggedAt = time.Unix(loggedAt, 0).UTC()
	f.EndedAt = timePtr(endedAt)
	f.LeftMinutes, f.RightMinutes = intPtr(left), intPtr(right)
	f.EatenMl, f.OfferedMl = intPtr(eaten), intPtr(offered)
	return f, nil
}
