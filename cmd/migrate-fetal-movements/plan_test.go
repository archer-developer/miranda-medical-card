package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var minsk = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Minsk")
	if err != nil {
		panic(err)
	}
	return loc
}()

func local(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", s, minsk)
	if err != nil {
		panic(err)
	}
	return t
}

func ev(id, occurred, logged, text string) sourceEvent {
	return sourceEvent{ID: id, OccurredAt: local(occurred), LoggedAt: local(logged), RawText: text}
}

func plan(t *testing.T, opts planOptions, events ...sourceEvent) migrationPlan {
	t.Helper()
	if opts.Loc == nil {
		opts.Loc = minsk
	}
	return buildPlan(events, opts)
}

func localTimes(p migrationPlan) []string {
	var out []string
	for _, m := range p.Movements {
		out = append(out, m.OccurredAt.In(minsk).Format("2006-01-02 15:04"))
	}
	return out
}

// Every text shape below is copied from the real data this migration was
// written against.

func TestParseText(t *testing.T) {
	for _, tc := range []struct {
		text  string
		times []clock
		notes []string
		ok    bool
	}{
		{"шевеления ребенка", nil, nil, true},
		{"Шевеления ребенка", nil, nil, true},
		{"шевеление ребёнка", nil, nil, true},
		{"23:00 ребёнок шевелился", []clock{{23, 0}}, nil, true},
		{"12.25 шевеления ребенка", []clock{{12, 25}}, nil, true},
		{"8.34 шевеления ребенка", []clock{{8, 34}}, nil, true},
		{"Шевеления ребенка: 06:19, 09:15, 09:50", []clock{{6, 19}, {9, 15}, {9, 50}}, nil, true},
		{"шевеления ребенка в 13:12 и 13:57", []clock{{13, 12}, {13, 57}}, nil, true},
		{"Зафиксированы шевеления ребенка в 16:45, 17:25 и 19:06.", []clock{{16, 45}, {17, 25}, {19, 6}}, nil, true},
		{"16:15, 16:57 — шевеления ребенка", []clock{{16, 15}, {16, 57}}, nil, true},
		{"22.28 - шевеления ребенка (икота)", []clock{{22, 28}}, []string{"икота"}, true},
		// Production shapes found on the first server dry run.
		{"шевеления ребенка (слабые)", nil, []string{"слабые"}, true},
		{"шевеления ребенка (после кофе с шоколадом)", nil, []string{"после кофе с шоколадом"}, true},
		{"07:12, 09:11, 10:56, 11:34 шевеления ребенка (слабые)", []clock{{7, 12}, {9, 11}, {10, 56}, {11, 34}}, []string{"слабые"}, true},
		{"шевления ребенка", nil, nil, true},
		{"17:38", []clock{{17, 38}}, nil, true},
		{"шевеления ребенка (10 раз)", nil, nil, false},
		{"шевеления ребенка (21:18, 22:20)", []clock{{21, 18}, {22, 20}}, nil, true},
		{"интенсивные шевеления ребенка", nil, []string{"интенсивные"}, true},
		{"одиночное шевеление ребенка", nil, []string{"одиночное"}, true},
		{"15.45, 16.36, 17.15", []clock{{15, 45}, {16, 36}, {17, 15}}, nil, true},
		// Anything more than "movements at T" stays a self-reported event.
		{"почти не толкается и тянет живот, шевеления ребенка", nil, nil, false},
		{"шевеления ребенка 10 раз", nil, nil, false},
		{"шевеления ребенка 27.08.2026", nil, nil, false},
		{"шевеления ребенка в 25:70", nil, nil, false},
	} {
		times, notes, ok := parseText(tc.text)
		require.Equal(t, tc.ok, ok, tc.text)
		if ok {
			require.Equal(t, tc.times, times, tc.text)
			require.Equal(t, tc.notes, notes, tc.text)
		}
	}
}

func TestBuildPlan_KeepsOccurredAtWhenItAlreadyMatchesTheText(t *testing.T) {
	p := plan(t, planOptions{}, ev("e1", "2026-09-15 21:58:00", "2026-09-15 21:55:37", "21:58 шевеления ребенка"))
	require.Equal(t, []string{"2026-09-15 21:58"}, localTimes(p))
	require.Empty(t, p.Outcomes[0].Flags)
}

// TestBuildPlan_TextTimeOverridesLoggingTime is the most common defect in
// the data: occurred_at defaulted to when the note was sent, while the
// text says when it actually happened.
func TestBuildPlan_TextTimeOverridesLoggingTime(t *testing.T) {
	p := plan(t, planOptions{}, ev("e1", "2026-09-16 13:36:06", "2026-09-16 13:36:06", "12.25 шевеления ребенка"))
	require.Equal(t, []string{"2026-09-16 12:25"}, localTimes(p))
	require.Contains(t, p.Outcomes[0].Flags, "время из текста (1)")
}

func TestBuildPlan_SplitsSeveralTimesIntoSeparateEntries(t *testing.T) {
	p := plan(t, planOptions{}, ev("e1", "2026-09-29 10:05:09", "2026-09-29 10:05:09", "Шевеления ребенка: 06:19, 09:15, 09:50"))
	require.Equal(t, []string{"2026-09-29 06:19", "2026-09-29 09:15", "2026-09-29 09:50"}, localTimes(p))
}

func TestBuildPlan_TimeLaterThanLoggingMeansPreviousDay(t *testing.T) {
	p := plan(t, planOptions{}, ev("e1", "2026-09-25 00:10:00", "2026-09-25 00:10:00", "23.50 шевеления ребенка"))
	require.Equal(t, []string{"2026-09-24 23:50"}, localTimes(p))
}

func TestBuildPlan_CollapsesDuplicatesKeepingEarliestLogged(t *testing.T) {
	p := plan(t, planOptions{},
		ev("b", "2026-09-15 21:58:00", "2026-09-15 21:55:37", "21:58 шевеления ребенка"),
		ev("a", "2026-09-15 21:58:00", "2026-09-15 21:55:03", "шевеления ребенка"),
		ev("c", "2026-09-15 21:58:00", "2026-09-15 21:57:55", "шевеления ребенка в 21:58"),
	)
	require.Len(t, p.Movements, 1)
	require.Equal(t, 2, p.Duplicates)
	require.Equal(t, []string{"a", "b", "c"}, p.Movements[0].SourceIDs)
	require.True(t, p.Movements[0].LoggedAt.Equal(local("2026-09-15 21:55:03")))
	for _, o := range p.Outcomes {
		require.True(t, o.Migrated, "a collapsed duplicate is still migrated (and its event deleted) — it's the same fact")
	}
}

// TestBuildPlan_DuplicatesAfterTimeCorrection catches a pair only visible
// once text times are applied: two sends of the same "17.33" note, 18
// seconds apart, with different occurred_at.
func TestBuildPlan_DuplicatesAfterTimeCorrection(t *testing.T) {
	p := plan(t, planOptions{},
		ev("a", "2026-09-23 17:33:17", "2026-09-23 17:33:17", "17.33 шевеления ребенка"),
		ev("b", "2026-09-23 17:33:35", "2026-09-23 17:33:35", "17.33 шевеления ребенка"),
	)
	require.Equal(t, []string{"2026-09-23 17:33"}, localTimes(p))
	require.Equal(t, 1, p.Duplicates)
}

func TestBuildPlan_SkipsExistingJournalMinutes(t *testing.T) {
	existing := local("2026-09-16 12:25:00").Unix()
	p := plan(t, planOptions{ExistingMinutes: map[int64]bool{existing: true}},
		ev("e1", "2026-09-16 13:36:06", "2026-09-16 13:36:06", "12.25 шевеления ребенка"))
	require.Empty(t, p.Movements)
	require.Equal(t, 1, p.Duplicates)
}

func TestBuildPlan_FutureDateFallsBackToLoggedAt(t *testing.T) {
	p := plan(t, planOptions{}, ev("e1", "2026-12-11 00:00:00", "2026-10-01 11:19:17", "шевеления ребенка"))
	require.Equal(t, []string{"2026-10-01 11:19"}, localTimes(p))
	require.Contains(t, p.Outcomes[0].Flags, "дата в будущем относительно записи → logged_at")
	require.Empty(t, p.Movements[0].Note, "a date fix is migration bookkeeping — it must not reach the provider's notes line")
}

func TestBuildPlan_NotBeforeFallsBackToLoggedAt(t *testing.T) {
	opts := planOptions{NotBefore: local("2026-06-01 00:00:00")}
	p := plan(t, opts,
		ev("early", "2026-03-22 00:00:00", "2026-09-27 23:19:16", "шевеления ребенка"),
		ev("plausible", "2026-07-14 12:00:00", "2026-09-29 14:08:05", "шевеления ребенка"),
	)
	require.Equal(t, []string{"2026-07-14 12:00", "2026-09-27 23:19"}, localTimes(p))
}

func TestBuildPlan_NonMovementAndMixedTextsAreLeftAlone(t *testing.T) {
	p := plan(t, planOptions{},
		ev("lunch", "2026-08-26 13:35:02", "2026-08-26 13:35:02", "Обед: щи из свежей капусты 400гр"),
		ev("mixed", "2026-10-01 10:00:00", "2026-10-01 10:00:00", "почти не толкается и тянет живот, шевеления ребенка"),
	)
	require.Empty(t, p.Movements)
	require.Len(t, p.Outcomes, 1, "a text with no movement word isn't a candidate at all")
	require.False(t, p.Outcomes[0].Migrated)
	require.NotEmpty(t, p.Outcomes[0].SkipReason)
}

func TestBuildPlan_IncludeIDsForceIncludeTimesOnlyText(t *testing.T) {
	e := ev("times", "2026-10-04 17:17:54", "2026-10-04 17:17:54", "15.45, 16.36, 17.15")
	require.Empty(t, plan(t, planOptions{}, e).Outcomes)

	p := plan(t, planOptions{IncludeIDs: map[string]bool{"times": true}}, e)
	require.Equal(t, []string{"2026-10-04 15:45", "2026-10-04 16:36", "2026-10-04 17:15"}, localTimes(p))
}

func TestBuildPlan_EventWithMedicationIntakeIsLeftAlone(t *testing.T) {
	e := ev("e1", "2026-09-16 13:36:06", "2026-09-16 13:36:06", "шевеления ребенка")
	e.MedicationIntakeID = "intake_1"
	p := plan(t, planOptions{}, e)
	require.Empty(t, p.Movements)
	require.False(t, p.Outcomes[0].Migrated)
}
