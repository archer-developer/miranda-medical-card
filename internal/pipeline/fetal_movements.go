package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// ErrInvalidFetalMovement wraps every validation failure of
// LogFetalMovements — the MCP layer maps it to INVALID_FETAL_MOVEMENTS
// rather than STORAGE_ERROR, so the caller knows to fix its arguments
// instead of retrying.
var ErrInvalidFetalMovement = errors.New("invalid fetal movement")

// Bounds from docs/adr/011-journals.md §4 — generous for real use, tight
// enough to catch a value in the wrong unit or a typo (a "count" of 1000,
// a "window" in seconds).
const (
	maxFetalMovementEntries       = 50
	maxFetalMovementCount         = 200
	maxFetalMovementWindowMinutes = 720
	maxFetalMovementNoteRunes     = 500
	// maxFetalMovementFutureSkew mirrors log_event's maxOccurredAtSkew: a
	// movement is something that already happened.
	maxFetalMovementFutureSkew = time.Hour
)

// FetalMovementEntry is one entry as the caller supplies it.
type FetalMovementEntry struct {
	// OccurredAt nil means now.
	OccurredAt    *time.Time
	Count         *int
	WindowMinutes *int
	Note          string
}

// LoggedFetalMovement is one entry's outcome. Duplicate is true when an
// identical entry (same minute, same count and window) already existed —
// Movement is then that existing row, and nothing new was written.
type LoggedFetalMovement struct {
	Movement  storage.FetalMovement
	Duplicate bool
}

// LogFetalMovements records entries in userID's fetal-movement journal
// (docs/adr/011-journals.md §6) on behalf of loggedBy — userID itself, or
// someone in its writable_with (checked by the caller, the MCP layer). No
// LLM call, no Timeline/FTS/Embeddings: a journal row is final as written.
//
// Every entry is validated before anything is written, so a bad entry in a
// batch never leaves the good ones before it half-recorded.
//
// Idempotent per entry: the migrated data (cmd/migrate-fetal-movements)
// had 14 rows that were the same note sent two or three times, so an
// entry identical to one already stored for the same minute is not
// written again — the existing row comes back with Duplicate set.
func (p *Pipeline) LogFetalMovements(ctx context.Context, userID, loggedBy string, entries []FetalMovementEntry) ([]LoggedFetalMovement, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("pipeline: log fetal movements: %w: entries must not be empty", ErrInvalidFetalMovement)
	}
	if len(entries) > maxFetalMovementEntries {
		return nil, fmt.Errorf("pipeline: log fetal movements: %w: at most %d entries per call, got %d", ErrInvalidFetalMovement, maxFetalMovementEntries, len(entries))
	}
	now := time.Now().UTC()
	prepared := make([]storage.FetalMovement, len(entries))
	for i, e := range entries {
		m, err := prepareFetalMovement(e, now)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log fetal movements: %w: entries[%d]: %s", ErrInvalidFetalMovement, i, err)
		}
		m.UserID, m.LoggedBy, m.LoggedAt = userID, loggedBy, now
		prepared[i] = m
	}

	result := make([]LoggedFetalMovement, len(prepared))
	for i, m := range prepared {
		existing, err := p.findSameFetalMovement(ctx, m)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			result[i] = LoggedFetalMovement{Movement: *existing, Duplicate: true}
			continue
		}
		added, err := p.fetalMovements.Add(ctx, m)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log fetal movements: %w", err)
		}
		result[i] = LoggedFetalMovement{Movement: added}
	}
	return result, nil
}

// prepareFetalMovement validates e (docs/adr/011-journals.md §4) and
// returns the row to store, with OccurredAt truncated to the minute — the
// resolution people state times in, and what makes the duplicate check
// meaningful. The returned error text is shown to the caller verbatim.
func prepareFetalMovement(e FetalMovementEntry, now time.Time) (storage.FetalMovement, error) {
	occurred := now
	if e.OccurredAt != nil {
		occurred = e.OccurredAt.UTC()
	}
	if occurred.After(now.Add(maxFetalMovementFutureSkew)) {
		return storage.FetalMovement{}, errors.New("occurredAt is in the future — it must be when the movements already happened; omit it to mean now")
	}
	if e.WindowMinutes != nil && (*e.WindowMinutes < 1 || *e.WindowMinutes > maxFetalMovementWindowMinutes) {
		return storage.FetalMovement{}, fmt.Errorf("windowMinutes must be 1..%d, got %d", maxFetalMovementWindowMinutes, *e.WindowMinutes)
	}
	if e.Count != nil {
		// 0 is meaningful only over a stated window ("за 2 часа ни одного"
		// — exactly the entry a doctor would want to see); a bare "0
		// movements" at an instant says nothing.
		minCount := 1
		if e.WindowMinutes != nil {
			minCount = 0
		}
		if *e.Count < minCount || *e.Count > maxFetalMovementCount {
			return storage.FetalMovement{}, fmt.Errorf("count must be %d..%d (0 only together with windowMinutes), got %d", minCount, maxFetalMovementCount, *e.Count)
		}
	}
	note := strings.TrimSpace(e.Note)
	if utf8.RuneCountInString(note) > maxFetalMovementNoteRunes {
		return storage.FetalMovement{}, fmt.Errorf("note must be at most %d characters", maxFetalMovementNoteRunes)
	}
	return storage.FetalMovement{
		OccurredAt: occurred.Truncate(time.Minute), Count: e.Count, WindowMinutes: e.WindowMinutes, Note: note,
	}, nil
}

// findSameFetalMovement returns an already-stored row identical to m (same
// minute, same count and window), or nil.
func (p *Pipeline) findSameFetalMovement(ctx context.Context, m storage.FetalMovement) (*storage.FetalMovement, error) {
	end := m.OccurredAt.Add(time.Minute - time.Second)
	existing, err := p.fetalMovements.ListByUser(ctx, m.UserID, storage.DateRange{From: &m.OccurredAt, To: &end})
	if err != nil {
		return nil, fmt.Errorf("pipeline: log fetal movements: check duplicates: %w", err)
	}
	for i := range existing {
		if equalIntPtr(existing[i].Count, m.Count) && equalIntPtr(existing[i].WindowMinutes, m.WindowMinutes) {
			return &existing[i], nil
		}
	}
	return nil, nil
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// DeleteFetalMovement removes one journal row owned by userID. Like
// DeleteEvent, a missing (or someone else's) id is (false, nil), never an
// error — the caller can't tell the two apart.
func (p *Pipeline) DeleteFetalMovement(ctx context.Context, userID, id string) (bool, error) {
	if _, err := p.fetalMovements.Get(ctx, id, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("pipeline: delete fetal movement: %w", err)
	}
	if err := p.fetalMovements.Remove(ctx, id, userID); err != nil {
		return false, fmt.Errorf("pipeline: delete fetal movement: %w", err)
	}
	return true, nil
}

// ListFetalMovements returns userID's journal rows with OccurredAt in
// [from, to], newest first, at most limit of them; truncated reports
// whether more rows exist in the range. Display only — totals are the
// fetal_movements Knowledge Provider's job (docs/adr/011-journals.md §6.1).
func (p *Pipeline) ListFetalMovements(ctx context.Context, userID string, from, to time.Time, limit int) (entries []storage.FetalMovement, truncated bool, err error) {
	all, err := p.fetalMovements.ListByUser(ctx, userID, storage.DateRange{From: &from, To: &to})
	if err != nil {
		return nil, false, fmt.Errorf("pipeline: list fetal movements: %w", err)
	}
	// ListByUser is oldest first; a display list is newest first, so the
	// limit keeps the most recent rows — what "покажи за сегодня" wants to
	// see first.
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if limit > 0 && len(all) > limit {
		return all[:limit], true, nil
	}
	return all, false, nil
}
