package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/archer-developer/miranda-medical-card/internal/journalbus"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// ErrInvalidDiaper wraps every validation failure of LogDiapers — the MCP
// layer maps it to INVALID_DIAPER.
var ErrInvalidDiaper = errors.New("invalid diaper")

const (
	maxDiaperEntries    = 20
	maxDiaperTextRunes  = 500
	maxDiaperFutureSkew = time.Hour
)

// DiaperEntry is one diaper change as the caller supplies it.
type DiaperEntry struct {
	Type string
	// ChangedAt nil means now.
	ChangedAt        *time.Time
	StoolColor       string
	StoolConsistency string
	Note             string
}

// LoggedDiaper is one entry's outcome; Duplicate means an identical change
// already existed and Diaper is that row.
type LoggedDiaper struct {
	Diaper    storage.Diaper
	Duplicate bool
}

// LogDiapers records entries in userID's diaper journal
// (docs/adr/013-diaper-and-sleep-journals.md §3) on behalf of loggedBy.
// Same shape as LogFeedings: no LLM, no Timeline/FTS/Embeddings, every
// entry validated before the first write, an identical re-send (same
// minute, type, colour and consistency) returned as a Duplicate.
func (p *Pipeline) LogDiapers(ctx context.Context, userID, loggedBy string, entries []DiaperEntry) ([]LoggedDiaper, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("pipeline: log diapers: %w: entries must not be empty", ErrInvalidDiaper)
	}
	if len(entries) > maxDiaperEntries {
		return nil, fmt.Errorf("pipeline: log diapers: %w: at most %d entries per call, got %d", ErrInvalidDiaper, maxDiaperEntries, len(entries))
	}
	now := time.Now().UTC()
	prepared := make([]storage.Diaper, len(entries))
	for i, e := range entries {
		d, err := prepareDiaper(e, now)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log diapers: %w: entries[%d]: %s", ErrInvalidDiaper, i, err)
		}
		d.UserID, d.LoggedBy, d.LoggedAt = userID, loggedBy, now
		prepared[i] = d
	}

	result := make([]LoggedDiaper, len(prepared))
	for i, d := range prepared {
		end := d.ChangedAt.Add(time.Minute - time.Second)
		existing, err := p.diapers.ListByUser(ctx, userID, storage.DateRange{From: &d.ChangedAt, To: &end})
		if err != nil {
			return nil, fmt.Errorf("pipeline: log diapers: check duplicates: %w", err)
		}
		var dup *storage.Diaper
		for j := range existing {
			if sameDiaper(existing[j], d) {
				dup = &existing[j]
				break
			}
		}
		if dup != nil {
			result[i] = LoggedDiaper{Diaper: *dup, Duplicate: true}
			continue
		}
		added, err := p.diapers.Add(ctx, d)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log diapers: %w", err)
		}
		result[i] = LoggedDiaper{Diaper: added}
		p.publishJournal(userID, journalbus.KindDiaper, journalbus.ActionCreated, added.ID, loggedBy)
	}
	return result, nil
}

// prepareDiaper validates e and returns the row to store.
func prepareDiaper(e DiaperEntry, now time.Time) (storage.Diaper, error) {
	changed := now
	if e.ChangedAt != nil {
		changed = e.ChangedAt.UTC()
	}
	if changed.After(now.Add(maxDiaperFutureSkew)) {
		return storage.Diaper{}, errors.New("changedAt is in the future — it must be when the change already happened; omit it to mean now")
	}
	d := storage.Diaper{
		Type: e.Type, ChangedAt: changed.Truncate(time.Minute),
		StoolColor: strings.TrimSpace(e.StoolColor), StoolConsistency: strings.TrimSpace(e.StoolConsistency),
		Note: strings.TrimSpace(e.Note),
	}
	if !contains(storage.DiaperTypes, d.Type) {
		return storage.Diaper{}, fmt.Errorf("type must be one of %s, got %q", strings.Join(storage.DiaperTypes, ", "), d.Type)
	}
	// Stool fields on a wet/dry diaper mean the caller got the type wrong
	// ("wet" with a colour is really "mixed"), so refuse instead of
	// dropping the colour — the same rule as an amount on the wrong
	// feeding type.
	hasStool := d.Type == storage.DiaperTypeDirty || d.Type == storage.DiaperTypeMixed
	if d.StoolColor != "" {
		if !hasStool {
			return storage.Diaper{}, fmt.Errorf("stoolColor is not allowed for type %s", d.Type)
		}
		if !contains(storage.StoolColors, d.StoolColor) {
			return storage.Diaper{}, fmt.Errorf("stoolColor must be one of %s, got %q", strings.Join(storage.StoolColors, ", "), d.StoolColor)
		}
	}
	if d.StoolConsistency != "" {
		if !hasStool {
			return storage.Diaper{}, fmt.Errorf("stoolConsistency is not allowed for type %s", d.Type)
		}
		if !contains(storage.StoolConsistencies, d.StoolConsistency) {
			return storage.Diaper{}, fmt.Errorf("stoolConsistency must be one of %s, got %q", strings.Join(storage.StoolConsistencies, ", "), d.StoolConsistency)
		}
	}
	if utf8.RuneCountInString(d.Note) > maxDiaperTextRunes {
		return storage.Diaper{}, fmt.Errorf("note must be at most %d characters", maxDiaperTextRunes)
	}
	return d, nil
}

// sameDiaper compares what the user said, not bookkeeping (id, loggedBy,
// loggedAt, note) — two parents logging the same change is still one change.
func sameDiaper(a, b storage.Diaper) bool {
	return a.Type == b.Type && a.StoolColor == b.StoolColor && a.StoolConsistency == b.StoolConsistency
}

// DeleteDiaper removes one diaper change owned by userID; (false, nil) for
// a missing or someone else's id.
func (p *Pipeline) DeleteDiaper(ctx context.Context, userID, id string) (bool, error) {
	if _, err := p.diapers.Get(ctx, id, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("pipeline: delete diaper: %w", err)
	}
	if err := p.diapers.Remove(ctx, id, userID); err != nil {
		return false, fmt.Errorf("pipeline: delete diaper: %w", err)
	}
	p.publishJournal(userID, journalbus.KindDiaper, journalbus.ActionDeleted, id, "")
	return true, nil
}

// ListDiapers returns userID's changes with ChangedAt in [from, to],
// optionally of one type, newest first, at most limit; truncated reports
// whether more exist. Display only — totals are the diapers Knowledge
// Provider's job (docs/adr/011-journals.md §6.1).
func (p *Pipeline) ListDiapers(ctx context.Context, userID string, from, to time.Time, diaperType string, limit int) (entries []storage.Diaper, truncated bool, err error) {
	all, err := p.diapers.ListByUser(ctx, userID, storage.DateRange{From: &from, To: &to})
	if err != nil {
		return nil, false, fmt.Errorf("pipeline: list diapers: %w", err)
	}
	filtered := make([]storage.Diaper, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		if diaperType == "" || all[i].Type == diaperType {
			filtered = append(filtered, all[i])
		}
	}
	if limit > 0 && len(filtered) > limit {
		return filtered[:limit], true, nil
	}
	return filtered, false, nil
}
