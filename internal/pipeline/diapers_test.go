package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func TestLogDiapers_WritesJournalOnly(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	at := time.Now().Add(-4 * time.Hour).Truncate(time.Minute)

	logged, err := p.LogDiapers(ctx, "kid", "mom", []pipeline.DiaperEntry{
		{Type: storage.DiaperTypeWet, ChangedAt: tp(at)},
		{Type: storage.DiaperTypeDirty, ChangedAt: tp(at.Add(time.Hour)), StoolColor: " yellow ", StoolConsistency: "soft"},
		{Type: storage.DiaperTypeMixed, ChangedAt: tp(at.Add(2 * time.Hour))},
		{Type: storage.DiaperTypeDry, ChangedAt: tp(at.Add(3 * time.Hour))},
	})
	require.NoError(t, err)
	require.Len(t, logged, 4)
	require.Equal(t, "mom", logged[0].Diaper.LoggedBy)
	require.Equal(t, "yellow", logged[1].Diaper.StoolColor)
	require.Empty(t, logged[2].Diaper.StoolColor, "colour not stated stays empty")

	timeline, err := storage.NewTimelineRepository(s).List(ctx, "kid", storage.TimelineFilter{})
	require.NoError(t, err)
	require.Empty(t, timeline, "diapers never reach timeline_events")
}

func TestLogDiapers_Rules(t *testing.T) {
	p, _ := newJournalPipeline(t)
	for name, tc := range map[string]struct {
		entry pipeline.DiaperEntry
		want  string
	}{
		"unknown type":          {pipeline.DiaperEntry{Type: "soaked"}, "type must be one of"},
		"colour on wet":         {pipeline.DiaperEntry{Type: storage.DiaperTypeWet, StoolColor: "yellow"}, "stoolColor is not allowed for type wet"},
		"consistency on dry":    {pipeline.DiaperEntry{Type: storage.DiaperTypeDry, StoolConsistency: "soft"}, "stoolConsistency is not allowed for type dry"},
		"unknown colour":        {pipeline.DiaperEntry{Type: storage.DiaperTypeDirty, StoolColor: "purple"}, "stoolColor must be one of"},
		"unknown consistency":   {pipeline.DiaperEntry{Type: storage.DiaperTypeDirty, StoolConsistency: "runny"}, "stoolConsistency must be one of"},
		"future":                {pipeline.DiaperEntry{Type: storage.DiaperTypeWet, ChangedAt: tp(time.Now().Add(3 * time.Hour))}, "changedAt is in the future"},
		"note too long":         {pipeline.DiaperEntry{Type: storage.DiaperTypeWet, Note: string(make([]rune, 501))}, "note must be at most"},
		"empty type, no colour": {pipeline.DiaperEntry{}, "type must be one of"},
	} {
		_, err := p.LogDiapers(context.Background(), "kid", "kid", []pipeline.DiaperEntry{tc.entry})
		require.ErrorIs(t, err, pipeline.ErrInvalidDiaper, name)
		require.ErrorContains(t, err, tc.want, name)
	}

	_, err := p.LogDiapers(context.Background(), "kid", "kid", nil)
	require.ErrorIs(t, err, pipeline.ErrInvalidDiaper)
	_, err = p.LogDiapers(context.Background(), "kid", "kid", make([]pipeline.DiaperEntry, 21))
	require.ErrorIs(t, err, pipeline.ErrInvalidDiaper)
}

func TestLogDiapers_OneBadEntryWritesNothing(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	past := time.Now().Add(-time.Hour)
	_, err := p.LogDiapers(ctx, "kid", "kid", []pipeline.DiaperEntry{
		{Type: storage.DiaperTypeWet, ChangedAt: &past},
		{Type: storage.DiaperTypeWet, ChangedAt: &past, StoolColor: "red"},
	})
	require.ErrorContains(t, err, "entries[1]")

	list, _, err := p.ListDiapers(ctx, "kid", past.Add(-time.Hour), time.Now(), "", 0)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestLogDiapers_RepeatedSendIsNotDuplicated(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	at := time.Now().Add(-time.Hour)
	entry := pipeline.DiaperEntry{Type: storage.DiaperTypeDirty, ChangedAt: &at, StoolColor: "yellow"}

	first, err := p.LogDiapers(ctx, "kid", "mom", []pipeline.DiaperEntry{entry})
	require.NoError(t, err)
	second, err := p.LogDiapers(ctx, "kid", "dad", []pipeline.DiaperEntry{entry})
	require.NoError(t, err)
	require.True(t, second[0].Duplicate)
	require.Equal(t, first[0].Diaper.ID, second[0].Diaper.ID)

	other := entry
	other.StoolColor = "green"
	third, err := p.LogDiapers(ctx, "kid", "dad", []pipeline.DiaperEntry{other})
	require.NoError(t, err)
	require.False(t, third[0].Duplicate, "a different colour in the same minute is a different change")
}

func TestDiapers_DeleteAndList(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	at := time.Now().Add(-5 * time.Hour).Truncate(time.Minute)
	logged, err := p.LogDiapers(ctx, "kid", "mom", []pipeline.DiaperEntry{
		{Type: storage.DiaperTypeWet, ChangedAt: tp(at)},
		{Type: storage.DiaperTypeDirty, ChangedAt: tp(at.Add(time.Hour))},
		{Type: storage.DiaperTypeWet, ChangedAt: tp(at.Add(2 * time.Hour))},
	})
	require.NoError(t, err)

	wet, truncated, err := p.ListDiapers(ctx, "kid", at.Add(-time.Hour), time.Now(), storage.DiaperTypeWet, 1)
	require.NoError(t, err)
	require.True(t, truncated)
	require.Len(t, wet, 1)
	require.Equal(t, logged[2].Diaper.ID, wet[0].ID, "newest first")

	ok, err := p.DeleteDiaper(ctx, "other", logged[0].Diaper.ID)
	require.NoError(t, err)
	require.False(t, ok, "someone else's id")
	ok, err = p.DeleteDiaper(ctx, "kid", logged[0].Diaper.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = p.DeleteDiaper(ctx, "kid", logged[0].Diaper.ID)
	require.NoError(t, err)
	require.False(t, ok, "idempotent")
}
