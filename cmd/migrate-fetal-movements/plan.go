package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// sourceEvent is the slice of a self_reported_events row this migration
// reads.
type sourceEvent struct {
	ID                 string
	OccurredAt         time.Time
	LoggedAt           time.Time
	RawText            string
	MedicationIntakeID string
	HasPlannedAction   bool
}

// newMovement is one journal_fetal_movements row to create.
type newMovement struct {
	OccurredAt time.Time
	LoggedAt   time.Time
	Note       string
	// SourceIDs lists every event this row came from — more than one when
	// duplicates collapsed into it.
	SourceIDs []string
}

// eventOutcome records what happened to one source event, for the report.
type eventOutcome struct {
	Event sourceEvent
	// Migrated is false for an event left in self_reported_events (see
	// SkipReason).
	Migrated   bool
	SkipReason string
	// Times are the local occurrence times this event resolved to (one per
	// time stated in the text, or the event's own occurred_at).
	Times []time.Time
	Flags []string
}

type migrationPlan struct {
	Outcomes  []eventOutcome
	Movements []newMovement
	// Duplicates is how many resolved occurrences were dropped because an
	// earlier one (or an existing journal row) already had the same minute.
	Duplicates int
}

// planOptions are the judgment calls the operator makes on the command
// line rather than ones hardcoded here.
type planOptions struct {
	Loc *time.Location
	// NotBefore, if non-zero, is the earliest date a movement can
	// plausibly have been felt; an occurred_at before it is treated as a
	// wrong date (see resolveBase).
	NotBefore time.Time
	// IncludeIDs force-includes events whose text has no "шевел" at all
	// but which the operator reviewed and knows to be movements (e.g. a
	// bare "15.45, 16.36, 17.15").
	IncludeIDs map[string]bool
	// ExistingMinutes are occurrence minutes already present in
	// journal_fetal_movements, so a re-run (or rows logged by a future
	// medical.log_fetal_movements) never gets a duplicate.
	ExistingMinutes map[int64]bool
}

// movementWord is the candidate filter: every movement note found in the
// data so far contains a form of "шевел-" (шевеления, шевеление,
// шевелился, шевелениях...) — or the one typo seen in production,
// "шевления".
var movementWord = regexp.MustCompile(`(?i)шевел|шевлен`)

// allowedWords is every word a migrated text may consist of, besides
// times and punctuation. Anything else means the note says something more
// than "movements happened at T" — a symptom, a feeling, a context — and
// the event stays in self_reported_events untouched (docs/adr/011-journals.md
// §8: a note mixing movements with a symptom is a symptom).
var allowedWords = map[string]bool{
	"шевеления": true, "шевеление": true, "шевелений": true, "шевелениях": true,
	"шевелился": true, "шевелилась": true, "шевелится": true,
	"шевления": true, // a production typo, see movementWord
	"ребенка":  true, "ребенок": true, "малыша": true, "малыш": true,
	"в": true, "и": true, "зафиксированы": true,
	"интенсивные": true, "интенсивное": true, "икота": true,
	"одиночное": true,
}

// noteWords are allowed words worth keeping as the new row's note.
var noteWords = map[string]string{
	"интенсивные": "интенсивные", "интенсивное": "интенсивные", "икота": "икота",
	"одиночное": "одиночное",
}

var (
	// parenPattern matches a parenthesised remark — "(слабые)", "(после
	// кофе с шоколадом)" in the production data. Its text becomes the
	// note verbatim rather than having to pass allowedWords: a remark in
	// parentheses qualifies the movements, it doesn't report something
	// else (a symptom is written as its own sentence, not as an aside).
	// One containing digits is not a remark: it is left in the text for
	// the ordinary parse below, so "(21:18, 22:20)" still yields two times
	// and "(10 раз)" is still refused on its word.
	parenPattern = regexp.MustCompile(`\(([^()]*)\)`)
	wordPattern  = regexp.MustCompile(`\p{L}+`)
	clockPattern = regexp.MustCompile(`\d{1,2}[:.]\d{2}`)
)

// clock is a time of day stated in the text.
type clock struct{ hour, minute int }

// parseText splits raw into the times it states and the note words it
// carries, or returns ok=false if it contains anything beyond those (a
// word outside allowedWords, or an impossible time like "25:70").
func parseText(raw string) (times []clock, notes []string, ok bool) {
	seenNote := map[string]bool{}
	raw = parenPattern.ReplaceAllStringFunc(raw, func(m string) string {
		remark := strings.TrimSpace(m[1 : len(m)-1])
		if strings.ContainsAny(remark, "0123456789") {
			return " " + remark + " "
		}
		if remark != "" && !seenNote[strings.ToLower(remark)] {
			seenNote[strings.ToLower(remark)] = true
			notes = append(notes, remark)
		}
		return " "
	})
	normalized := strings.ReplaceAll(strings.ToLower(raw), "ё", "е")
	for _, w := range wordPattern.FindAllString(normalized, -1) {
		if !allowedWords[w] {
			return nil, nil, false
		}
		if n, isNote := noteWords[w]; isNote && !seenNote[n] {
			seenNote[n] = true
			notes = append(notes, n)
		}
	}
	for _, loc := range clockPattern.FindAllStringIndex(normalized, -1) {
		// Manual digit boundaries (Go's regexp has no lookaround): "123.45"
		// or "12.345" is not a time.
		if (loc[0] > 0 && isDigit(normalized[loc[0]-1])) || (loc[1] < len(normalized) && isDigit(normalized[loc[1]])) {
			return nil, nil, false
		}
		hh, mm, _ := strings.Cut(strings.ReplaceAll(normalized[loc[0]:loc[1]], ".", ":"), ":")
		h, _ := strconv.Atoi(hh)
		m, _ := strconv.Atoi(mm)
		if h > 23 || m > 59 {
			return nil, nil, false
		}
		times = append(times, clock{h, m})
	}
	// Any digits left outside a recognized time (a stray "10", a date
	// "27.08.2026") mean the text says something this parser doesn't
	// understand — leave it for a human.
	if strings.ContainsAny(clockPattern.ReplaceAllString(normalized, ""), "0123456789") {
		return nil, nil, false
	}
	return times, notes, true
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// buildPlan decides, for every event, whether it migrates and to which
// occurrence times, then collapses duplicates. Pure — no I/O — so every
// rule below is covered by plan_test.go against the real shapes found in
// the data.
func buildPlan(events []sourceEvent, opts planOptions) migrationPlan {
	sorted := append([]sourceEvent(nil), events...)
	// Oldest logged first, so when duplicates collapse the surviving row
	// keeps the earliest logged_at — the moment the user first reported it.
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].LoggedAt.Equal(sorted[j].LoggedAt) {
			return sorted[i].LoggedAt.Before(sorted[j].LoggedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})

	var plan migrationPlan
	byMinute := map[int64]int{} // occurrence minute → index in plan.Movements
	for _, e := range sorted {
		if !movementWord.MatchString(e.RawText) && !opts.IncludeIDs[e.ID] {
			continue // not a candidate at all — not even reported
		}
		out := eventOutcome{Event: e}
		times, notes, ok := parseText(e.RawText)
		switch {
		case !ok:
			out.SkipReason = "текст содержит что-то кроме шевелений и времени — оставлено как есть"
		case e.MedicationIntakeID != "" || e.HasPlannedAction:
			out.SkipReason = "у события есть приём лекарства или запланированное действие — оставлено как есть"
		}
		if out.SkipReason != "" {
			plan.Outcomes = append(plan.Outcomes, out)
			continue
		}

		base, baseFlag := resolveBase(e, opts)
		if baseFlag != "" {
			out.Flags = append(out.Flags, baseFlag)
		}
		out.Times = resolveTimes(e, base, times, opts.Loc)
		if len(times) > 0 && !(len(out.Times) == 1 && out.Times[0].Equal(e.OccurredAt)) {
			out.Flags = append(out.Flags, fmt.Sprintf("время из текста (%d)", len(times)))
		}

		// The note carries only what the user said ("интенсивные", "икота").
		// A date fix is migration bookkeeping, not a fact about the
		// movement: kept out of the note so FetalMovementProvider's
		// "пометки" line never shows it to the model — the original date
		// lives in the --report file and the pre-apply backup instead.
		note := strings.Join(notes, ", ")
		out.Migrated = true
		for _, t := range out.Times {
			minute := t.Truncate(time.Minute).Unix()
			if opts.ExistingMinutes[minute] {
				plan.Duplicates++
				continue
			}
			if i, dup := byMinute[minute]; dup {
				plan.Duplicates++
				m := &plan.Movements[i]
				m.SourceIDs = appendUnique(m.SourceIDs, e.ID)
				m.Note = mergeNotes(m.Note, note)
				continue
			}
			byMinute[minute] = len(plan.Movements)
			plan.Movements = append(plan.Movements, newMovement{
				OccurredAt: t.Truncate(time.Minute), LoggedAt: e.LoggedAt, Note: note, SourceIDs: []string{e.ID},
			})
		}
		plan.Outcomes = append(plan.Outcomes, out)
	}
	sort.SliceStable(plan.Movements, func(i, j int) bool { return plan.Movements[i].OccurredAt.Before(plan.Movements[j].OccurredAt) })
	return plan
}

// resolveBase returns the event's trustworthy occurrence instant, or its
// logged_at when occurred_at is provably wrong: in the future relative to
// the moment it was logged (an event can't be reported before it
// happens — the same rule 9fa33c9 now enforces in log_event itself), or
// before opts.NotBefore (earlier than movements can be felt). Such texts
// carry no date of their own, so logged_at — when the user reported it —
// is the best evidence left. flag is non-empty when a fix was applied.
func resolveBase(e sourceEvent, opts planOptions) (time.Time, string) {
	if e.OccurredAt.After(e.LoggedAt.Add(time.Hour)) {
		return e.LoggedAt, "дата в будущем относительно записи → logged_at"
	}
	if !opts.NotBefore.IsZero() && e.OccurredAt.Before(opts.NotBefore) {
		return e.LoggedAt, "дата раньше --not-before → logged_at"
	}
	return e.OccurredAt, ""
}

// resolveTimes turns the times stated in the text into instants. The
// event's own occurred_at is kept when it already matches the single
// stated time (the caller computed it correctly). Otherwise — the common
// case: occurred_at defaulted to the moment of logging while the text says
// when it actually happened — each stated time is placed on base's local
// date, moved back a day if that would put it more than an hour after the
// moment it was logged ("23:50" logged at 00:10 means yesterday).
func resolveTimes(e sourceEvent, base time.Time, times []clock, loc *time.Location) []time.Time {
	if len(times) == 0 {
		return []time.Time{base}
	}
	if len(times) == 1 {
		local := e.OccurredAt.In(loc)
		if local.Hour() == times[0].hour && local.Minute() == times[0].minute && base.Equal(e.OccurredAt) {
			return []time.Time{e.OccurredAt}
		}
	}
	day := base.In(loc)
	result := make([]time.Time, 0, len(times))
	for _, c := range times {
		t := time.Date(day.Year(), day.Month(), day.Day(), c.hour, c.minute, 0, 0, loc)
		if t.After(e.LoggedAt.Add(time.Hour)) {
			t = t.AddDate(0, 0, -1)
		}
		result = append(result, t)
	}
	return result
}

func appendUnique(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

func mergeNotes(a, b string) string {
	switch {
	case b == "" || a == b:
		return a
	case a == "":
		return b
	default:
		return a + "; " + b
	}
}
