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

// ErrInvalidFeeding wraps every validation failure of LogFeedings — the
// MCP layer maps it to INVALID_FEEDING.
var ErrInvalidFeeding = errors.New("invalid feeding")

// Bounds from docs/adr/011-journals.md §4: wide enough for any real
// feeding, tight enough to catch a value in the wrong unit (litres passed
// as ml, a duration in seconds).
const (
	maxFeedingEntries       = 20
	maxFeedingMl            = 500
	maxFeedingGrams         = 500
	maxFeedingBreastMinutes = 120
	maxFeedingDuration      = 4 * time.Hour
	maxFeedingFoods         = 10
	maxFeedingFoodRunes     = 100
	maxFeedingTextRunes     = 500
	maxFeedingFutureSkew    = time.Hour
)

// FeedingEntry is one feeding as the caller supplies it. Which amount
// fields may be set depends on Type — see validateFeedingAmounts.
type FeedingEntry struct {
	Type string
	// StartedAt nil means now.
	StartedAt    *time.Time
	EndedAt      *time.Time
	BreastSide   string
	LeftMinutes  *int
	RightMinutes *int
	EatenMl      *int
	OfferedMl    *int
	FormulaName  string
	Foods        []storage.FeedingFood
	Note         string
}

// LoggedFeeding is one entry's outcome; Duplicate means an identical
// feeding already existed and Feeding is that row.
type LoggedFeeding struct {
	Feeding   storage.Feeding
	Duplicate bool
}

// LogFeedings records entries in userID's feeding journal
// (docs/adr/011-journals.md §5) on behalf of loggedBy. Same shape as
// LogFetalMovements: no LLM, no Timeline/FTS/Embeddings, every entry
// validated before the first write, and an identical re-send (same
// minute, same type, same amounts and foods) returned as a Duplicate
// rather than stored twice.
func (p *Pipeline) LogFeedings(ctx context.Context, userID, loggedBy string, entries []FeedingEntry) ([]LoggedFeeding, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("pipeline: log feedings: %w: entries must not be empty", ErrInvalidFeeding)
	}
	if len(entries) > maxFeedingEntries {
		return nil, fmt.Errorf("pipeline: log feedings: %w: at most %d entries per call, got %d", ErrInvalidFeeding, maxFeedingEntries, len(entries))
	}
	now := time.Now().UTC()
	prepared := make([]storage.Feeding, len(entries))
	for i, e := range entries {
		f, err := prepareFeeding(e, now)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log feedings: %w: entries[%d]: %s", ErrInvalidFeeding, i, err)
		}
		f.UserID, f.LoggedBy, f.LoggedAt = userID, loggedBy, now
		prepared[i] = f
	}

	result := make([]LoggedFeeding, len(prepared))
	for i, f := range prepared {
		existing, err := p.findSameFeeding(ctx, f)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			result[i] = LoggedFeeding{Feeding: *existing, Duplicate: true}
			continue
		}
		added, err := p.feedings.Add(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log feedings: %w", err)
		}
		result[i] = LoggedFeeding{Feeding: added}
	}
	return result, nil
}

// prepareFeeding validates e and returns the row to store. Error text is
// shown to the caller verbatim, so it names the field and the rule.
func prepareFeeding(e FeedingEntry, now time.Time) (storage.Feeding, error) {
	started := now
	if e.StartedAt != nil {
		started = e.StartedAt.UTC()
	}
	if started.After(now.Add(maxFeedingFutureSkew)) {
		return storage.Feeding{}, errors.New("startedAt is in the future — it must be when the feeding already happened; omit it to mean now")
	}
	started = started.Truncate(time.Minute)
	var ended *time.Time
	if e.EndedAt != nil {
		t := e.EndedAt.UTC().Truncate(time.Minute)
		if t.Before(started) {
			return storage.Feeding{}, errors.New("endedAt is before startedAt")
		}
		if t.Sub(started) > maxFeedingDuration {
			return storage.Feeding{}, fmt.Errorf("endedAt is more than %s after startedAt", maxFeedingDuration)
		}
		if t.After(now.Add(maxFeedingFutureSkew)) {
			return storage.Feeding{}, errors.New("endedAt is in the future")
		}
		ended = &t
	}

	f := storage.Feeding{
		Type: e.Type, StartedAt: started, EndedAt: ended,
		BreastSide: strings.TrimSpace(e.BreastSide), LeftMinutes: e.LeftMinutes, RightMinutes: e.RightMinutes,
		EatenMl: e.EatenMl, OfferedMl: e.OfferedMl, FormulaName: strings.TrimSpace(e.FormulaName),
		Note: strings.TrimSpace(e.Note),
	}
	for _, food := range e.Foods {
		food.Food = strings.TrimSpace(food.Food)
		f.Foods = append(f.Foods, food)
	}
	if err := validateFeedingAmounts(f); err != nil {
		return storage.Feeding{}, err
	}
	if utf8.RuneCountInString(f.Note) > maxFeedingTextRunes || utf8.RuneCountInString(f.FormulaName) > maxFeedingTextRunes {
		return storage.Feeding{}, fmt.Errorf("note and formulaName must be at most %d characters", maxFeedingTextRunes)
	}
	return f, nil
}

// validateFeedingAmounts enforces docs/adr/011-journals.md §4's table: the
// unit is fixed by the field, and each type may only carry its own fields.
// A field from another type is an error, never silently dropped — eatenG
// on a formula feeding means the caller confused the shape, and finding
// that out now beats finding it in a total later.
func validateFeedingAmounts(f storage.Feeding) error {
	allowed := map[string]bool{}
	switch f.Type {
	case storage.FeedingTypeBreast:
		allowed = map[string]bool{"breastSide": true, "leftMinutes": true, "rightMinutes": true}
	case storage.FeedingTypeExpressedMilk:
		allowed = map[string]bool{"eatenMl": true, "offeredMl": true}
	case storage.FeedingTypeFormula:
		allowed = map[string]bool{"eatenMl": true, "offeredMl": true, "formulaName": true}
	case storage.FeedingTypeWater:
		allowed = map[string]bool{"eatenMl": true}
	case storage.FeedingTypeSolids:
		allowed = map[string]bool{"foods": true}
	default:
		return fmt.Errorf("type must be one of %s, got %q", strings.Join(storage.FeedingTypes, ", "), f.Type)
	}
	present := map[string]bool{
		"breastSide": f.BreastSide != "", "leftMinutes": f.LeftMinutes != nil, "rightMinutes": f.RightMinutes != nil,
		"eatenMl": f.EatenMl != nil, "offeredMl": f.OfferedMl != nil, "formulaName": f.FormulaName != "", "foods": len(f.Foods) > 0,
	}
	for _, field := range []string{"breastSide", "leftMinutes", "rightMinutes", "eatenMl", "offeredMl", "formulaName", "foods"} {
		if present[field] && !allowed[field] {
			return fmt.Errorf("%s is not allowed for type %s", field, f.Type)
		}
	}

	switch f.Type {
	case storage.FeedingTypeBreast:
		// The side is required even without minutes: "покормила из правой"
		// is still a right-side feeding and must count in "сколько раз из
		// правой".
		switch f.BreastSide {
		case storage.BreastSideLeft, storage.BreastSideRight, storage.BreastSideBoth:
		default:
			return fmt.Errorf("breastSide must be left, right or both for type breast, got %q", f.BreastSide)
		}
		if f.LeftMinutes != nil && f.BreastSide == storage.BreastSideRight {
			return errors.New("leftMinutes is set but breastSide is right")
		}
		if f.RightMinutes != nil && f.BreastSide == storage.BreastSideLeft {
			return errors.New("rightMinutes is set but breastSide is left")
		}
		for name, v := range map[string]*int{"leftMinutes": f.LeftMinutes, "rightMinutes": f.RightMinutes} {
			if v != nil && (*v < 1 || *v > maxFeedingBreastMinutes) {
				return fmt.Errorf("%s must be 1..%d, got %d", name, maxFeedingBreastMinutes, *v)
			}
		}
	case storage.FeedingTypeExpressedMilk, storage.FeedingTypeFormula, storage.FeedingTypeWater:
		for name, v := range map[string]*int{"eatenMl": f.EatenMl, "offeredMl": f.OfferedMl} {
			if v != nil && (*v < 0 || *v > maxFeedingMl) {
				return fmt.Errorf("%s must be 0..%d ml, got %d", name, maxFeedingMl, *v)
			}
		}
		if f.EatenMl != nil && f.OfferedMl != nil && *f.OfferedMl < *f.EatenMl {
			return fmt.Errorf("offeredMl (%d) is less than eatenMl (%d)", *f.OfferedMl, *f.EatenMl)
		}
	case storage.FeedingTypeSolids:
		if len(f.Foods) == 0 {
			return errors.New("foods must list at least one food for type solids")
		}
		if len(f.Foods) > maxFeedingFoods {
			return fmt.Errorf("at most %d foods per feeding", maxFeedingFoods)
		}
		for i, food := range f.Foods {
			if food.Food == "" || utf8.RuneCountInString(food.Food) > maxFeedingFoodRunes {
				return fmt.Errorf("foods[%d].food must be 1..%d characters", i, maxFeedingFoodRunes)
			}
			if food.EatenG != nil && (*food.EatenG < 0 || *food.EatenG > maxFeedingGrams) {
				return fmt.Errorf("foods[%d].eatenG must be 0..%d g, got %d", i, maxFeedingGrams, *food.EatenG)
			}
		}
	}
	return nil
}

// findSameFeeding returns an already-stored feeding identical to f, or nil.
func (p *Pipeline) findSameFeeding(ctx context.Context, f storage.Feeding) (*storage.Feeding, error) {
	end := f.StartedAt.Add(time.Minute - time.Second)
	existing, err := p.feedings.ListByUser(ctx, f.UserID, storage.DateRange{From: &f.StartedAt, To: &end})
	if err != nil {
		return nil, fmt.Errorf("pipeline: log feedings: check duplicates: %w", err)
	}
	for i := range existing {
		if sameFeeding(existing[i], f) {
			return &existing[i], nil
		}
	}
	return nil, nil
}

// sameFeeding compares what the user said, not bookkeeping (id, loggedBy,
// loggedAt, note) — two parents logging the same bottle at the same minute
// is still one bottle.
func sameFeeding(a, b storage.Feeding) bool {
	if a.Type != b.Type || a.BreastSide != b.BreastSide || a.FormulaName != b.FormulaName ||
		!equalIntPtr(a.LeftMinutes, b.LeftMinutes) || !equalIntPtr(a.RightMinutes, b.RightMinutes) ||
		!equalIntPtr(a.EatenMl, b.EatenMl) || !equalIntPtr(a.OfferedMl, b.OfferedMl) || len(a.Foods) != len(b.Foods) {
		return false
	}
	for i := range a.Foods {
		if a.Foods[i].Food != b.Foods[i].Food || !equalIntPtr(a.Foods[i].EatenG, b.Foods[i].EatenG) {
			return false
		}
	}
	return true
}

// DeleteFeeding removes one feeding owned by userID; (false, nil) for a
// missing or someone else's id.
func (p *Pipeline) DeleteFeeding(ctx context.Context, userID, id string) (bool, error) {
	if _, err := p.feedings.Get(ctx, id, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("pipeline: delete feeding: %w", err)
	}
	if err := p.feedings.Remove(ctx, id, userID); err != nil {
		return false, fmt.Errorf("pipeline: delete feeding: %w", err)
	}
	return true, nil
}

// ListFeedings returns userID's feedings with StartedAt in [from, to],
// optionally of one type, newest first, at most limit; truncated reports
// whether more exist. Display only — totals are the feedings Knowledge
// Provider's job (docs/adr/011-journals.md §6.1).
func (p *Pipeline) ListFeedings(ctx context.Context, userID string, from, to time.Time, feedingType string, limit int) (entries []storage.Feeding, truncated bool, err error) {
	all, err := p.feedings.ListByUser(ctx, userID, storage.DateRange{From: &from, To: &to})
	if err != nil {
		return nil, false, fmt.Errorf("pipeline: list feedings: %w", err)
	}
	filtered := make([]storage.Feeding, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		if feedingType == "" || all[i].Type == feedingType {
			filtered = append(filtered, all[i])
		}
	}
	if limit > 0 && len(filtered) > limit {
		return filtered[:limit], true, nil
	}
	return filtered, false, nil
}
