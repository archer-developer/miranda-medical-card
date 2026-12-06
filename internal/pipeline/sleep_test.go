package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func sp(v string) *string { return &v }

// ago is a whole-minute time n hours before now.
func ago(hours float64) time.Time {
	return time.Now().Add(-time.Duration(hours * float64(time.Hour))).Truncate(time.Minute)
}

func TestLogSleeps_FinishedAndOpen(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)

	logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNight, StartedAt: tp(ago(20)), EndedAt: tp(ago(11)), Place: "crib", Wakeups: ip(2)},
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(2))},
	})
	require.NoError(t, err)
	require.Equal(t, "mom", logged[0].Sleep.LoggedBy)
	require.Equal(t, 2, *logged[0].Sleep.Wakeups)
	require.NotNil(t, logged[0].Sleep.EndedAt)
	require.Nil(t, logged[1].Sleep.EndedAt, "no endedAt opens the sleep")

	timeline, err := storage.NewTimelineRepository(s).List(ctx, "kid", storage.TimelineFilter{})
	require.NoError(t, err)
	require.Empty(t, timeline, "sleep never reaches timeline_events")
}

func TestLogSleeps_Rules(t *testing.T) {
	p, _ := newJournalPipeline(t)
	for name, tc := range map[string]struct {
		entry pipeline.SleepEntry
		want  string
	}{
		"unknown type":        {pipeline.SleepEntry{Type: "doze"}, "type must be one of"},
		"unknown place":       {pipeline.SleepEntry{Type: storage.SleepTypeNap, Place: "sofa"}, "place must be one of"},
		"wakeups on a nap":    {pipeline.SleepEntry{Type: storage.SleepTypeNap, Wakeups: ip(1)}, "wakeups is not allowed for type nap"},
		"too many wakeups":    {pipeline.SleepEntry{Type: storage.SleepTypeNight, Wakeups: ip(40)}, "wakeups must be 0..20"},
		"negative wakeups":    {pipeline.SleepEntry{Type: storage.SleepTypeNight, Wakeups: ip(-1)}, "wakeups must be 0..20"},
		"future start":        {pipeline.SleepEntry{Type: storage.SleepTypeNap, StartedAt: tp(time.Now().Add(3 * time.Hour))}, "startedAt is in the future"},
		"end equals start":    {pipeline.SleepEntry{Type: storage.SleepTypeNap, StartedAt: tp(ago(3)), EndedAt: tp(ago(3))}, "endedAt must be after startedAt"},
		"end before start":    {pipeline.SleepEntry{Type: storage.SleepTypeNap, StartedAt: tp(ago(3)), EndedAt: tp(ago(4))}, "endedAt must be after startedAt"},
		"longer than 16 h":    {pipeline.SleepEntry{Type: storage.SleepTypeNight, StartedAt: tp(ago(30)), EndedAt: tp(ago(10))}, "more than 16h0m0s after"},
		"end in the future":   {pipeline.SleepEntry{Type: storage.SleepTypeNap, StartedAt: tp(ago(1)), EndedAt: tp(time.Now().Add(3 * time.Hour))}, "endedAt is in the future"},
		"note too long":       {pipeline.SleepEntry{Type: storage.SleepTypeNap, Note: string(make([]rune, 501))}, "note must be at most"},
		"empty entry no type": {pipeline.SleepEntry{}, "type must be one of"},
	} {
		_, err := p.LogSleeps(context.Background(), "kid", "kid", []pipeline.SleepEntry{tc.entry})
		require.ErrorIs(t, err, pipeline.ErrInvalidSleep, name)
		require.ErrorContains(t, err, tc.want, name)
	}
}

func TestLogSleeps_OverlapsAreRefused(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(6)), EndedAt: tp(ago(5))},
	})
	require.NoError(t, err)

	for name, e := range map[string]pipeline.SleepEntry{
		"starts inside":  {Type: storage.SleepTypeNap, StartedAt: tp(ago(5.5)), EndedAt: tp(ago(4))},
		"ends inside":    {Type: storage.SleepTypeNap, StartedAt: tp(ago(7)), EndedAt: tp(ago(5.5))},
		"contains it":    {Type: storage.SleepTypeNight, StartedAt: tp(ago(7)), EndedAt: tp(ago(4))},
		"open inside":    {Type: storage.SleepTypeNap, StartedAt: tp(ago(5.5))},
		"open before it": {Type: storage.SleepTypeNap, StartedAt: tp(ago(7))},
	} {
		_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{e})
		require.ErrorIs(t, err, pipeline.ErrInvalidSleep, name)
		require.ErrorContains(t, err, "overlaps", name)
	}

	// Touching is fine: the baby woke up and fell asleep the same minute.
	_, err = p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(5)), EndedAt: tp(ago(4))},
	})
	require.NoError(t, err)
}

func TestLogSleeps_OnlyOneOpenSleep(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNap, StartedAt: tp(ago(2))}})
	require.NoError(t, err)

	_, err = p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNight, StartedAt: tp(ago(1))}})
	require.ErrorIs(t, err, pipeline.ErrInvalidSleep)
	require.ErrorContains(t, err, "still open")
	require.ErrorContains(t, err, "medical.finish_sleep")

	// A closed sleep entirely before the open one is fine.
	_, err = p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNight, StartedAt: tp(ago(14)), EndedAt: tp(ago(5))},
	})
	require.NoError(t, err)
}

func TestLogSleeps_OverlapInsideOneCallWritesNothing(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(6)), EndedAt: tp(ago(5))},
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(5.5)), EndedAt: tp(ago(4))},
	})
	require.ErrorContains(t, err, "entries[1]")

	list, _, err := p.ListSleeps(ctx, "kid", ago(10), time.Now(), "", 0)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestLogSleeps_RepeatedSendIsNotDuplicated(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := ago(3)
	nap := pipeline.SleepEntry{Type: storage.SleepTypeNap, StartedAt: &start, EndedAt: tp(start.Add(time.Hour))}

	first, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{nap})
	require.NoError(t, err)
	second, err := p.LogSleeps(ctx, "kid", "dad", []pipeline.SleepEntry{nap})
	require.NoError(t, err)
	require.True(t, second[0].Duplicate)
	require.Equal(t, first[0].Sleep.ID, second[0].Sleep.ID)
}

// "уснул в 14:00" is logged, then "спал с 14:00 до 15:20" arrives: the same
// sleep gains its end, instead of failing as an overlap or being dropped as
// a duplicate.
func TestLogSleeps_FullEntryClosesTheMatchingOpenSleep(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := ago(3)
	opened, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNap, StartedAt: &start}})
	require.NoError(t, err)

	closed, err := p.LogSleeps(ctx, "kid", "dad", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: &start, EndedAt: tp(start.Add(80 * time.Minute))},
	})
	require.NoError(t, err)
	require.True(t, closed[0].Finished)
	require.False(t, closed[0].Duplicate)
	require.Equal(t, opened[0].Sleep.ID, closed[0].Sleep.ID)
	require.True(t, closed[0].Sleep.EndedAt.Equal(start.Add(80*time.Minute)))

	list, _, err := p.ListSleeps(ctx, "kid", ago(10), time.Now(), "", 0)
	require.NoError(t, err)
	require.Len(t, list, 1, "still one sleep")
}

func TestFinishSleep(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)

	_, err := p.FinishSleep(ctx, "kid", nil, nil)
	require.ErrorIs(t, err, pipeline.ErrInvalidSleep)
	require.ErrorContains(t, err, "no open sleep")

	start := ago(9)
	_, err = p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNight, StartedAt: &start, Place: "crib"}})
	require.NoError(t, err)

	done, err := p.FinishSleep(ctx, "kid", tp(start.Add(8*time.Hour)), ip(3))
	require.NoError(t, err)
	require.True(t, done.EndedAt.Equal(start.Add(8*time.Hour)))
	require.Equal(t, 3, *done.Wakeups)
	require.Equal(t, "mom", done.LoggedBy)

	_, err = p.FinishSleep(ctx, "kid", nil, nil)
	require.ErrorContains(t, err, "no open sleep", "already finished")
}

func TestFinishSleep_DefaultsToNow(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNap, StartedAt: tp(ago(1))}})
	require.NoError(t, err)

	done, err := p.FinishSleep(ctx, "kid", nil, nil)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), *done.EndedAt, 2*time.Minute)
}

func TestFinishSleep_Rules(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		sleepType string
		started   time.Time
		endedAt   *time.Time
		wakeups   *int
		want      string
	}{
		"before the start":     {storage.SleepTypeNap, ago(2), tp(ago(3)), nil, "must be after the open sleep's start"},
		"at the start":         {storage.SleepTypeNap, ago(2), tp(ago(2)), nil, "must be after the open sleep's start"},
		"future":               {storage.SleepTypeNap, ago(2), tp(time.Now().Add(3 * time.Hour)), nil, "endedAt is in the future"},
		"stale open sleep":     {storage.SleepTypeNight, ago(30), nil, nil, "more than 16h0m0s"},
		"wakeups on a nap":     {storage.SleepTypeNap, ago(2), nil, ip(1), "wakeups is not allowed for type nap"},
		"too many wakeups":     {storage.SleepTypeNight, ago(9), nil, ip(99), "wakeups must be 0..20"},
		"explicit end too far": {storage.SleepTypeNight, ago(20), tp(ago(1)), nil, "more than 16h0m0s"},
	} {
		p, _ := newJournalPipeline(t)
		started := tc.started
		_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: tc.sleepType, StartedAt: &started}})
		require.NoError(t, err, name)

		_, err = p.FinishSleep(ctx, "kid", tc.endedAt, tc.wakeups)
		require.ErrorIs(t, err, pipeline.ErrInvalidSleep, name)
		require.ErrorContains(t, err, tc.want, name)

		// A refused finish leaves the sleep open.
		list, _, err := p.ListSleeps(ctx, "kid", started.Add(-time.Hour), time.Now(), "", 0)
		require.NoError(t, err, name)
		require.Nil(t, list[0].EndedAt, name)
	}
}

func TestSleeps_DeleteAndList(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(10)), EndedAt: tp(ago(9))},
		{Type: storage.SleepTypeNight, StartedAt: tp(ago(8)), EndedAt: tp(ago(3))},
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(2)), EndedAt: tp(ago(1))},
	})
	require.NoError(t, err)

	naps, truncated, err := p.ListSleeps(ctx, "kid", ago(12), time.Now(), storage.SleepTypeNap, 1)
	require.NoError(t, err)
	require.True(t, truncated)
	require.Equal(t, logged[2].Sleep.ID, naps[0].ID, "newest first")

	ok, err := p.DeleteSleep(ctx, "other", logged[0].Sleep.ID)
	require.NoError(t, err)
	require.False(t, ok, "someone else's id")
	ok, err = p.DeleteSleep(ctx, "kid", logged[0].Sleep.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = p.DeleteSleep(ctx, "kid", logged[0].Sleep.ID)
	require.NoError(t, err)
	require.False(t, ok, "idempotent")
}

// A correction must not come back as duplicate=true with the old values.
func TestLogSleeps_DifferentDetailsAreRefusedNotDuplicated(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := ago(5)
	_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(time.Hour)), Place: "crib"}})
	require.NoError(t, err)

	for name, entry := range map[string]pipeline.SleepEntry{
		"other end":   {Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(80 * time.Minute))},
		"other place": {Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(time.Hour)), Place: "arms"},
	} {
		_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{entry})
		require.ErrorIs(t, err, pipeline.ErrInvalidSleep, name)
		require.ErrorContains(t, err, "medical.edit_last_sleep", name)
	}

	// Leaving a stored detail out, or a late "уснул", is still a duplicate.
	for name, entry := range map[string]pipeline.SleepEntry{
		"place left out": {Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(time.Hour))},
		"late start":     {Type: storage.SleepTypeNap, StartedAt: tp(start)},
	} {
		logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{entry})
		require.NoError(t, err, name)
		require.True(t, logged[0].Duplicate, name)
	}
}

// One call that closes the open sleep and opens the next one: the second
// entry must see the first one's close.
func TestLogSleeps_FinishThenOpenInOneCall(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := ago(5)
	_, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNap, StartedAt: tp(start)}})
	require.NoError(t, err)

	logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(80 * time.Minute)), Place: "stroller", Note: "на прогулке"},
		{Type: storage.SleepTypeNap, StartedAt: tp(ago(1))},
	})
	require.NoError(t, err)
	require.True(t, logged[0].Finished)
	require.Equal(t, "stroller", logged[0].Sleep.Place, "place stated when closing is kept")
	require.Equal(t, "на прогулке", logged[0].Sleep.Note)
	require.Nil(t, logged[1].Sleep.EndedAt)
}

// Opening and closing the same sleep within one call writes one closed row.
func TestLogSleeps_OpenThenCloseInOneCall(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := ago(5)
	logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(start)},
		{Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(time.Hour))},
	})
	require.NoError(t, err)
	require.Equal(t, logged[0].Sleep.ID, logged[1].Sleep.ID)
	require.True(t, logged[1].Finished)
	list, _, err := p.ListSleeps(ctx, "kid", ago(24), time.Now(), "", 0)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NotNil(t, list[0].EndedAt)
}

func TestEditLastSleep(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)

	_, _, err := p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{Note: sp("x")})
	require.ErrorContains(t, err, "journal is empty")

	first := ago(10)
	last := ago(4)
	_, err = p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(first), EndedAt: tp(first.Add(time.Hour))},
		{Type: storage.SleepTypeNight, StartedAt: tp(last), EndedAt: tp(last.Add(time.Hour)), Wakeups: ip(1)},
	})
	require.NoError(t, err)

	_, _, err = p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{})
	require.ErrorContains(t, err, "nothing to change")

	before, after, err := p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{EndedAt: tp(last.Add(80 * time.Minute)), Place: sp("arms")})
	require.NoError(t, err)
	require.True(t, before.EndedAt.Equal(last.Add(time.Hour)))
	require.True(t, after.EndedAt.Equal(last.Add(80*time.Minute)))
	require.Equal(t, "arms", after.Place)
	require.Equal(t, 1, *after.Wakeups, "untouched fields stay")
	require.Equal(t, "mom", after.LoggedBy)

	_, after, err = p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{Type: sp(storage.SleepTypeNap)})
	require.NoError(t, err)
	require.Nil(t, after.Wakeups, "a nap has no wakeups: switching to nap drops them")

	_, _, err = p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{StartedAt: tp(first.Add(30 * time.Minute))})
	require.ErrorIs(t, err, pipeline.ErrInvalidSleep)
	require.ErrorContains(t, err, "overlaps an existing sleep", "the edited sleep must not overlap the earlier one")

	_, _, err = p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{EndedAt: tp(last.Add(-time.Minute))})
	require.ErrorContains(t, err, "endedAt must be after startedAt")
}

func TestEditLastSleep_AutoTypeUsesTheEditedStart(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	minsk, err := time.LoadLocation("Europe/Minsk")
	require.NoError(t, err)
	// Yesterday 23:30 Minsk — night by the auto rule.
	y := time.Now().In(minsk).AddDate(0, 0, -1)
	night := time.Date(y.Year(), y.Month(), y.Day(), 23, 30, 0, 0, minsk)
	day := time.Date(y.Year(), y.Month(), y.Day(), 13, 0, 0, 0, minsk)
	_, err = p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{{Type: storage.SleepTypeNap, StartedAt: tp(day), EndedAt: tp(day.Add(time.Hour))}})
	require.NoError(t, err)

	_, after, err := p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{
		Type: sp(storage.SleepTypeAuto), Location: minsk, StartedAt: tp(night), EndedAt: tp(night.Add(time.Hour)),
	})
	require.NoError(t, err)
	require.Equal(t, storage.SleepTypeNight, after.Type)
}
