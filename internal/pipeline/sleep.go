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

// ErrInvalidSleep wraps every validation failure of LogSleeps, FinishSleep
// and EditLastSleep — the MCP layer maps it to INVALID_SLEEP.
var ErrInvalidSleep = errors.New("invalid sleep")

const (
	maxSleepEntries    = 20
	maxSleepWakeups    = 20
	maxSleepTextRunes  = 500
	maxSleepFutureSkew = time.Hour
	// MaxSleepDuration is the longest single sleep the journal accepts.
	// Exported because internal/ask widens its query window by it to find
	// sleeps that began before a period but ended inside it.
	MaxSleepDuration = 16 * time.Hour
)

// SleepEntry is one sleep as the caller supplies it.
type SleepEntry struct {
	Type string
	// StartedAt nil means now.
	StartedAt *time.Time
	// EndedAt nil opens a sleep that medical.finish_sleep closes later.
	EndedAt *time.Time
	Place   string
	Wakeups *int
	Note    string
}

// LoggedSleep is one entry's outcome. Duplicate means an identical sleep
// already existed and Sleep is that row; Finished means the entry matched
// an open sleep (same start minute and type) and closed it instead of
// being stored as a second row.
type LoggedSleep struct {
	Sleep     storage.Sleep
	Duplicate bool
	Finished  bool
}

// LogSleeps records entries in userID's sleep journal
// (docs/adr/013-diaper-and-sleep-journals.md §4) on behalf of loggedBy.
// Besides the journal rules LogFeedings follows, sleeps may not overlap
// each other and there is at most one open sleep: two sleeps at the same
// time in one cot is a mis-logged time, and finding that out now beats
// finding it in a total later. All entries are checked — against each
// other and against the stored journal — before the first write.
func (p *Pipeline) LogSleeps(ctx context.Context, userID, loggedBy string, entries []SleepEntry) ([]LoggedSleep, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("pipeline: log sleeps: %w: entries must not be empty", ErrInvalidSleep)
	}
	if len(entries) > maxSleepEntries {
		return nil, fmt.Errorf("pipeline: log sleeps: %w: at most %d entries per call, got %d", ErrInvalidSleep, maxSleepEntries, len(entries))
	}
	now := time.Now().UTC()
	prepared := make([]storage.Sleep, len(entries))
	for i, e := range entries {
		s, err := prepareSleep(e, now)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log sleeps: %w: entries[%d]: %s", ErrInvalidSleep, i, err)
		}
		s.UserID, s.LoggedBy, s.LoggedAt = userID, loggedBy, now
		prepared[i] = s
	}

	journal, err := p.sleepJournalAround(ctx, userID, prepared)
	if err != nil {
		return nil, fmt.Errorf("pipeline: log sleeps: %w", err)
	}

	// First pass: plan every entry against a working copy of the journal
	// that the plan itself updates — an entry this call adds is there for
	// the entries after it, and a sleep an earlier entry closes is closed
	// for them (otherwise "спал с 14:00 до 15:20" + "уснул в 17:00" in one
	// call would trip over the 14:00 sleep still looking open).
	// origin[k] is the entry that put journal[k] there, -1 for stored rows.
	const (
		planAdd = iota
		planDuplicate
		planFinish
	)
	type plan struct {
		kind int
		row  storage.Sleep
		// of is the earlier entry of this call whose row this one
		// repeats or closes; -1 when it is a stored row.
		of int
	}
	plans := make([]plan, len(prepared))
	origin := make([]int, len(journal))
	for k := range origin {
		origin[k] = -1
	}
	for i, s := range prepared {
		same := -1
		for k := range journal {
			if journal[k].Type == s.Type && journal[k].StartedAt.Equal(s.StartedAt) {
				same = k
				break
			}
		}
		if same >= 0 {
			existing := journal[same]
			switch {
			case existing.EndedAt == nil && s.EndedAt != nil:
				// "уснул в 14:00" was logged, now "спал с 14:00 до 15:20"
				// arrives: that is the end of the same sleep, not a repeat.
				closed := finishedWith(existing, s)
				if err := checkSleepOverlap(closed, journal, same); err != nil {
					return nil, fmt.Errorf("pipeline: log sleeps: %w: entries[%d]: %s", ErrInvalidSleep, i, err)
				}
				journal[same] = closed
				if o := origin[same]; o >= 0 {
					plans[o].row = closed // still unwritten: write it closed
				}
				plans[i] = plan{kind: planFinish, row: closed, of: origin[same]}
			case sameSleep(existing, s):
				plans[i] = plan{kind: planDuplicate, row: existing, of: origin[same]}
			default:
				return nil, fmt.Errorf("pipeline: log sleeps: %w: entries[%d]: %s", ErrInvalidSleep, i, describeSleepCorrection(existing))
			}
			continue
		}
		if err := checkSleepOverlap(s, journal, -1); err != nil {
			return nil, fmt.Errorf("pipeline: log sleeps: %w: entries[%d]: %s", ErrInvalidSleep, i, err)
		}
		plans[i] = plan{kind: planAdd, row: s, of: -1}
		journal = append(journal, s)
		origin = append(origin, i)
	}

	result := make([]LoggedSleep, len(prepared))
	for i, pl := range plans {
		switch {
		case pl.of >= 0:
			// Repeats or closes an entry of this call, already written
			// above in its final form.
			result[i] = LoggedSleep{Sleep: result[pl.of].Sleep, Duplicate: pl.kind == planDuplicate, Finished: pl.kind == planFinish}
		case pl.kind == planFinish:
			done, err := p.sleeps.Update(ctx, pl.row)
			if err != nil {
				return nil, fmt.Errorf("pipeline: log sleeps: %w", err)
			}
			result[i] = LoggedSleep{Sleep: done, Finished: true}
			p.publishJournal(userID, journalbus.KindSleep, journalbus.ActionUpdated, done.ID, done.LoggedBy)
		case pl.kind == planDuplicate:
			result[i] = LoggedSleep{Sleep: pl.row, Duplicate: true}
		default:
			added, err := p.sleeps.Add(ctx, pl.row)
			if err != nil {
				return nil, fmt.Errorf("pipeline: log sleeps: %w", err)
			}
			result[i] = LoggedSleep{Sleep: added}
			p.publishJournal(userID, journalbus.KindSleep, journalbus.ActionCreated, added.ID, loggedBy)
		}
	}
	return result, nil
}

// finishedWith is open closed by entry: its end, plus whatever of wakeups,
// place and note the entry states ("спал с 14:00 до 15:20 в коляске"
// shouldn't lose the stroller). Stated values win over stored ones.
func finishedWith(open, entry storage.Sleep) storage.Sleep {
	open.EndedAt = entry.EndedAt
	if entry.Wakeups != nil {
		open.Wakeups = entry.Wakeups
	}
	if entry.Place != "" {
		open.Place = entry.Place
	}
	if entry.Note != "" {
		open.Note = entry.Note
	}
	return open
}

// sameSleep reports whether entry adds nothing to existing (same type and
// start already matched): the same end — or no end, a late "уснул" for a
// sleep since closed — and no detail that differs from what is stored.
// A field the entry leaves out is not a difference.
func sameSleep(existing, entry storage.Sleep) bool {
	if entry.EndedAt != nil && (existing.EndedAt == nil || !existing.EndedAt.Equal(*entry.EndedAt)) {
		return false
	}
	if entry.Wakeups != nil && (existing.Wakeups == nil || *existing.Wakeups != *entry.Wakeups) {
		return false
	}
	return (entry.Place == "" || entry.Place == existing.Place) && (entry.Note == "" || entry.Note == existing.Note)
}

// describeSleepCorrection explains why an entry with the start of a stored
// sleep but different details is refused rather than read as a duplicate:
// returning duplicate=true would tell the caller a correction was saved.
func describeSleepCorrection(existing storage.Sleep) string {
	end := "still open"
	if existing.EndedAt != nil {
		end = "ended " + existing.EndedAt.Format("2006-01-02 15:04") + " UTC"
	}
	return fmt.Sprintf("a %s sleep starting %s UTC is already logged (%s, %s) with different details — to correct it use medical.edit_last_sleep if it is the latest sleep, otherwise delete it (medical.delete_sleep) and log it again",
		existing.Type, existing.StartedAt.Format("2006-01-02 15:04"), existing.ID, end)
}

// checkSleepOverlap returns an error naming the first sleep in journal
// (other than journal[skip]) that s overlaps.
func checkSleepOverlap(s storage.Sleep, journal []storage.Sleep, skip int) error {
	for k, other := range journal {
		if k != skip && (s.ID == "" || other.ID != s.ID) && sleepsOverlap(s, other) {
			return errors.New(describeSleepConflict(other))
		}
	}
	return nil
}

// sleepJournalAround reads, in one query plus the open-sleep lookup, every
// stored sleep that could overlap or duplicate any of sleeps: everything
// that started within MaxSleepDuration before the earliest start up to the
// latest end (no upper bound if any of sleeps is open), plus the open
// sleep, which may have started any time ago.
func (p *Pipeline) sleepJournalAround(ctx context.Context, userID string, sleeps []storage.Sleep) ([]storage.Sleep, error) {
	from := sleeps[0].StartedAt
	var to *time.Time
	unbounded := false
	for _, s := range sleeps {
		if s.StartedAt.Before(from) {
			from = s.StartedAt
		}
		switch {
		case s.EndedAt == nil:
			unbounded = true
		case to == nil || s.EndedAt.After(*to):
			end := *s.EndedAt
			to = &end
		}
	}
	if unbounded {
		to = nil
	}
	from = from.Add(-MaxSleepDuration)
	stored, err := p.sleeps.ListByUser(ctx, userID, storage.DateRange{From: &from, To: to})
	if err != nil {
		return nil, fmt.Errorf("check overlaps: %w", err)
	}
	open, err := p.sleeps.GetOpen(ctx, userID)
	switch {
	case errors.Is(err, storage.ErrNotFound):
	case err != nil:
		return nil, fmt.Errorf("check overlaps: %w", err)
	default:
		found := false
		for _, x := range stored {
			found = found || x.ID == open.ID
		}
		if !found {
			stored = append(stored, open)
		}
	}
	return stored, nil
}

// sleepsOverlap reports whether a and b share any time; an open sleep
// extends indefinitely, and sleeps that merely touch (one ends the minute
// the next starts) do not overlap.
func sleepsOverlap(a, b storage.Sleep) bool {
	aEndsAfterBStarts := a.EndedAt == nil || a.EndedAt.After(b.StartedAt)
	bEndsAfterAStarts := b.EndedAt == nil || b.EndedAt.After(a.StartedAt)
	return aEndsAfterBStarts && bEndsAfterAStarts
}

func describeSleepConflict(other storage.Sleep) string {
	if other.EndedAt == nil {
		return fmt.Sprintf("sleep %s (started %s UTC) is still open — close it with medical.finish_sleep, or delete it, before logging a sleep that overlaps it", other.ID, other.StartedAt.Format("2006-01-02 15:04"))
	}
	return fmt.Sprintf("overlaps an existing sleep %s (%s — %s UTC); sleeps cannot overlap — delete the wrong one first", other.ID, other.StartedAt.Format("2006-01-02 15:04"), other.EndedAt.Format("2006-01-02 15:04"))
}

// prepareSleep validates e and returns the row to store.
func prepareSleep(e SleepEntry, now time.Time) (storage.Sleep, error) {
	started := now
	if e.StartedAt != nil {
		started = e.StartedAt.UTC()
	}
	if started.After(now.Add(maxSleepFutureSkew)) {
		return storage.Sleep{}, errors.New("startedAt is in the future — it must be when the baby already fell asleep; omit it to mean now")
	}
	started = started.Truncate(time.Minute)
	var ended *time.Time
	if e.EndedAt != nil {
		t := e.EndedAt.UTC().Truncate(time.Minute)
		if !t.After(started) {
			return storage.Sleep{}, errors.New("endedAt must be after startedAt")
		}
		if t.Sub(started) > MaxSleepDuration {
			return storage.Sleep{}, fmt.Errorf("endedAt is more than %s after startedAt", MaxSleepDuration)
		}
		if t.After(now.Add(maxSleepFutureSkew)) {
			return storage.Sleep{}, errors.New("endedAt is in the future")
		}
		ended = &t
	}
	s := storage.Sleep{
		Type: e.Type, StartedAt: started, EndedAt: ended,
		Place: strings.TrimSpace(e.Place), Wakeups: e.Wakeups, Note: strings.TrimSpace(e.Note),
	}
	if !contains(storage.SleepTypes, s.Type) {
		return storage.Sleep{}, fmt.Errorf("type must be one of %s, got %q", strings.Join(storage.SleepTypes, ", "), s.Type)
	}
	if s.Place != "" && !contains(storage.SleepPlaces, s.Place) {
		return storage.Sleep{}, fmt.Errorf("place must be one of %s, got %q", strings.Join(storage.SleepPlaces, ", "), s.Place)
	}
	if err := validateWakeups(s.Type, s.Wakeups); err != nil {
		return storage.Sleep{}, err
	}
	if utf8.RuneCountInString(s.Note) > maxSleepTextRunes {
		return storage.Sleep{}, fmt.Errorf("note must be at most %d characters", maxSleepTextRunes)
	}
	return s, nil
}

func validateWakeups(sleepType string, wakeups *int) error {
	if wakeups == nil {
		return nil
	}
	if sleepType != storage.SleepTypeNight {
		return fmt.Errorf("wakeups is not allowed for type %s", sleepType)
	}
	if *wakeups < 0 || *wakeups > maxSleepWakeups {
		return fmt.Errorf("wakeups must be 0..%d, got %d", maxSleepWakeups, *wakeups)
	}
	return nil
}

// FinishSleep closes userID's open sleep (docs/adr/013-diaper-and-sleep-journals.md
// §4.2): endedAt nil means now, wakeups (night sleeps only) is stored if
// given. The only edit the journals allow, because "уснул" and "проснулся"
// arrive as two separate messages hours apart. The entry keeps its
// loggedBy — whoever noted the start; the other parent noticing the
// waking up doesn't make it a different sleep.
func (p *Pipeline) FinishSleep(ctx context.Context, userID string, endedAt *time.Time, wakeups *int) (storage.Sleep, error) {
	open, err := p.sleeps.GetOpen(ctx, userID)
	if errors.Is(err, storage.ErrNotFound) {
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w: there is no open sleep — log one with medical.log_sleep (with endedAt if it is already over)", ErrInvalidSleep)
	}
	if err != nil {
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w", err)
	}
	now := time.Now().UTC()
	end := now
	if endedAt != nil {
		end = endedAt.UTC()
	}
	end = end.Truncate(time.Minute)
	switch {
	case end.After(now.Add(maxSleepFutureSkew)):
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w: endedAt is in the future", ErrInvalidSleep)
	case !end.After(open.StartedAt):
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w: endedAt must be after the open sleep's start (%s UTC)", ErrInvalidSleep, open.StartedAt.Format("2006-01-02 15:04"))
	case end.Sub(open.StartedAt) > MaxSleepDuration:
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w: the open sleep %s started %s UTC, more than %s before endedAt — pass the real endedAt, or delete it (medical.delete_sleep) and log the real sleep", ErrInvalidSleep, open.ID, open.StartedAt.Format("2006-01-02 15:04"), MaxSleepDuration)
	}
	if err := validateWakeups(open.Type, wakeups); err != nil {
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w: %s", ErrInvalidSleep, err)
	}
	done, err := p.sleeps.Finish(ctx, open.ID, userID, end, wakeups)
	if err != nil {
		return storage.Sleep{}, fmt.Errorf("pipeline: finish sleep: %w", err)
	}
	p.publishJournal(userID, journalbus.KindSleep, journalbus.ActionUpdated, done.ID, done.LoggedBy)
	return done, nil
}

// SleepEdit is the change medical.edit_last_sleep asks for; a nil field
// stays as stored. Clearing a field (an end, a place) is not supported:
// "it's still going" after a logged end is a delete and a new open sleep.
type SleepEdit struct {
	// Type is nap, night or storage.SleepTypeAuto; auto is resolved from
	// the resulting start time in Location.
	Type      *string
	Location  *time.Location
	StartedAt *time.Time
	EndedAt   *time.Time
	Place     *string
	Wakeups   *int
	Note      *string
}

// EditLastSleep changes userID's latest sleep (by start) — the second
// exception to the journals' no-editing rule
// (docs/adr/013-diaper-and-sleep-journals.md §4.4). Limited to the latest
// one because that is what a parent corrects in practice ("нет, проснулся
// в 15:20"), and it needs no id the model would have to find first. The
// result passes every check a newly logged sleep does, overlap included.
// Changing the type to nap drops stored wakeups, since a nap has none.
// Returns the sleep before and after the edit.
func (p *Pipeline) EditLastSleep(ctx context.Context, userID string, edit SleepEdit) (before, after storage.Sleep, err error) {
	if edit.Type == nil && edit.StartedAt == nil && edit.EndedAt == nil && edit.Place == nil && edit.Wakeups == nil && edit.Note == nil {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w: nothing to change — give at least one field", ErrInvalidSleep)
	}
	last, err := p.sleeps.GetLatest(ctx, userID)
	if errors.Is(err, storage.ErrNotFound) {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w: the sleep journal is empty — log the sleep with medical.log_sleep", ErrInvalidSleep)
	}
	if err != nil {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w", err)
	}

	entry := SleepEntry{Type: last.Type, StartedAt: &last.StartedAt, EndedAt: last.EndedAt, Place: last.Place, Wakeups: last.Wakeups, Note: last.Note}
	if edit.StartedAt != nil {
		entry.StartedAt = edit.StartedAt
	}
	if edit.EndedAt != nil {
		entry.EndedAt = edit.EndedAt
	}
	if edit.Place != nil {
		entry.Place = *edit.Place
	}
	if edit.Note != nil {
		entry.Note = *edit.Note
	}
	if edit.Type != nil {
		entry.Type = strings.TrimSpace(*edit.Type)
		if entry.Type == storage.SleepTypeAuto {
			loc := edit.Location
			if loc == nil {
				loc = time.UTC
			}
			entry.Type = storage.AutoSleepType(*entry.StartedAt, loc)
		}
		if entry.Type == storage.SleepTypeNap && edit.Wakeups == nil {
			entry.Wakeups = nil
		}
	}
	if edit.Wakeups != nil {
		entry.Wakeups = edit.Wakeups
	}

	edited, err := prepareSleep(entry, time.Now().UTC())
	if err != nil {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w: %s", ErrInvalidSleep, err)
	}
	edited.ID, edited.UserID = last.ID, userID
	journal, err := p.sleepJournalAround(ctx, userID, []storage.Sleep{edited})
	if err != nil {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w", err)
	}
	if err := checkSleepOverlap(edited, journal, -1); err != nil {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w: %s", ErrInvalidSleep, err)
	}
	updated, err := p.sleeps.Update(ctx, edited)
	if err != nil {
		return storage.Sleep{}, storage.Sleep{}, fmt.Errorf("pipeline: edit last sleep: %w", err)
	}
	p.publishJournal(userID, journalbus.KindSleep, journalbus.ActionUpdated, updated.ID, updated.LoggedBy)
	return last, updated, nil
}

// DeleteSleep removes one sleep owned by userID; (false, nil) for a
// missing or someone else's id.
func (p *Pipeline) DeleteSleep(ctx context.Context, userID, id string) (bool, error) {
	if _, err := p.sleeps.Get(ctx, id, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("pipeline: delete sleep: %w", err)
	}
	if err := p.sleeps.Remove(ctx, id, userID); err != nil {
		return false, fmt.Errorf("pipeline: delete sleep: %w", err)
	}
	p.publishJournal(userID, journalbus.KindSleep, journalbus.ActionDeleted, id, "")
	return true, nil
}

// ListSleeps returns userID's sleeps with StartedAt in [from, to],
// optionally of one type, newest first, at most limit; truncated reports
// whether more exist. Display only (docs/adr/011-journals.md §6.1).
func (p *Pipeline) ListSleeps(ctx context.Context, userID string, from, to time.Time, sleepType string, limit int) (entries []storage.Sleep, truncated bool, err error) {
	all, err := p.sleeps.ListByUser(ctx, userID, storage.DateRange{From: &from, To: &to})
	if err != nil {
		return nil, false, fmt.Errorf("pipeline: list sleeps: %w", err)
	}
	filtered := make([]storage.Sleep, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		if sleepType == "" || all[i].Type == sleepType {
			filtered = append(filtered, all[i])
		}
	}
	if limit > 0 && len(filtered) > limit {
		return filtered[:limit], true, nil
	}
	return filtered, false, nil
}
