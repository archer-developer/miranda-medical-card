package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// newJournalPipeline uses a bare FakeProvider with nothing scripted: any
// LLM call from a journal method fails the test, which is the point — a
// journal row is written with no Structured Extraction at all.
func newJournalPipeline(t *testing.T) (*pipeline.Pipeline, *storage.Store) {
	t.Helper()
	s, fs := newTestBackend(t)
	provider := llmtest.New("fake")
	return pipeline.New(provider, nil, provider, nil, llmtest.NewFakeEmbedder([]float32{0.1, 0.2}), "fake", "fake-model", fs, s, nil, nil), s
}

func ip(v int) *int { return &v }

func tp(t time.Time) *time.Time { return &t }

func TestLogFetalMovements_WritesJournalOnlyNotTimeline(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	at := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)

	logged, err := p.LogFetalMovements(ctx, "anna", "archer", []pipeline.FetalMovementEntry{
		{OccurredAt: tp(at.Add(30 * time.Second))},
		{OccurredAt: tp(at.Add(time.Hour)), Count: ip(10), WindowMinutes: ip(95), Note: "  интенсивные "},
	})
	require.NoError(t, err)
	require.Len(t, logged, 2)
	require.True(t, logged[0].Movement.OccurredAt.Equal(at), "occurredAt is truncated to the minute")
	require.Equal(t, "archer", logged[1].Movement.LoggedBy)
	require.Equal(t, "интенсивные", logged[1].Movement.Note)

	timeline, err := storage.NewTimelineRepository(s).List(ctx, "anna", storage.TimelineFilter{})
	require.NoError(t, err)
	require.Empty(t, timeline, "a journal entry must never reach timeline_events (docs/adr/011-journals.md §1.2)")
}

func TestLogFetalMovements_DefaultsToNow(t *testing.T) {
	p, _ := newJournalPipeline(t)
	before := time.Now().Truncate(time.Minute)
	logged, err := p.LogFetalMovements(context.Background(), "anna", "anna", []pipeline.FetalMovementEntry{{}})
	require.NoError(t, err)
	require.False(t, logged[0].Movement.OccurredAt.Before(before))
}

func TestLogFetalMovements_RepeatedSendIsNotDuplicated(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	at := time.Now().Add(-time.Hour)

	first, err := p.LogFetalMovements(ctx, "anna", "anna", []pipeline.FetalMovementEntry{{OccurredAt: tp(at)}})
	require.NoError(t, err)
	again, err := p.LogFetalMovements(ctx, "anna", "anna", []pipeline.FetalMovementEntry{{OccurredAt: tp(at)}})
	require.NoError(t, err)
	require.True(t, again[0].Duplicate)
	require.Equal(t, first[0].Movement.ID, again[0].Movement.ID)

	// Same minute but a different stated count is a different fact.
	counted, err := p.LogFetalMovements(ctx, "anna", "anna", []pipeline.FetalMovementEntry{{OccurredAt: tp(at), Count: ip(10), WindowMinutes: ip(120)}})
	require.NoError(t, err)
	require.False(t, counted[0].Duplicate)

	list, truncated, err := p.ListFetalMovements(ctx, "anna", at.Add(-time.Hour), at.Add(time.Hour), 0)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, list, 2)
}

func TestLogFetalMovements_Validation(t *testing.T) {
	p, _ := newJournalPipeline(t)
	past := time.Now().Add(-time.Hour)
	for name, tc := range map[string]struct {
		entries []pipeline.FetalMovementEntry
		want    string
	}{
		"empty batch":          {nil, "must not be empty"},
		"future":               {[]pipeline.FetalMovementEntry{{OccurredAt: tp(time.Now().Add(3 * time.Hour))}}, "in the future"},
		"zero count, instant":  {[]pipeline.FetalMovementEntry{{OccurredAt: &past, Count: ip(0)}}, "count must be 1..200"},
		"count too large":      {[]pipeline.FetalMovementEntry{{OccurredAt: &past, Count: ip(1000)}}, "count must be"},
		"window zero":          {[]pipeline.FetalMovementEntry{{OccurredAt: &past, WindowMinutes: ip(0)}}, "windowMinutes must be 1..720"},
		"window in seconds":    {[]pipeline.FetalMovementEntry{{OccurredAt: &past, WindowMinutes: ip(7200)}}, "windowMinutes must be"},
		"note too long":        {[]pipeline.FetalMovementEntry{{OccurredAt: &past, Note: string(make([]rune, 501))}}, "note must be at most 500"},
		"one bad entry of two": {[]pipeline.FetalMovementEntry{{OccurredAt: &past}, {OccurredAt: &past, Count: ip(-1)}}, "entries[1]"},
	} {
		_, err := p.LogFetalMovements(context.Background(), "anna", "anna", tc.entries)
		require.ErrorIs(t, err, pipeline.ErrInvalidFetalMovement, name)
		require.ErrorContains(t, err, tc.want, name)
	}

	list, _, err := p.ListFetalMovements(context.Background(), "anna", past.Add(-time.Hour), time.Now().Add(time.Hour), 0)
	require.NoError(t, err)
	require.Empty(t, list, "a batch with one invalid entry must write nothing at all")
}

// TestLogFetalMovements_ZeroCountAllowedOverAWindow: "за 2 часа ни одного"
// is the one zero worth recording.
func TestLogFetalMovements_ZeroCountAllowedOverAWindow(t *testing.T) {
	p, _ := newJournalPipeline(t)
	past := time.Now().Add(-time.Hour)
	logged, err := p.LogFetalMovements(context.Background(), "anna", "anna", []pipeline.FetalMovementEntry{{OccurredAt: &past, Count: ip(0), WindowMinutes: ip(120)}})
	require.NoError(t, err)
	require.Equal(t, 0, *logged[0].Movement.Count)
}

func TestListFetalMovements_NewestFirstWithTruncation(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	base := time.Now().Add(-5 * time.Hour).Truncate(time.Minute)
	var entries []pipeline.FetalMovementEntry
	for i := 0; i < 3; i++ {
		entries = append(entries, pipeline.FetalMovementEntry{OccurredAt: tp(base.Add(time.Duration(i) * time.Hour))})
	}
	_, err := p.LogFetalMovements(ctx, "anna", "anna", entries)
	require.NoError(t, err)

	list, truncated, err := p.ListFetalMovements(ctx, "anna", base, base.Add(3*time.Hour), 2)
	require.NoError(t, err)
	require.True(t, truncated)
	require.Len(t, list, 2)
	require.True(t, list[0].OccurredAt.Equal(base.Add(2*time.Hour)), "newest first — the limit keeps the most recent rows")
}

func TestDeleteFetalMovement_ScopedToOwnerAndIdempotent(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	logged, err := p.LogFetalMovements(ctx, "anna", "anna", []pipeline.FetalMovementEntry{{}})
	require.NoError(t, err)
	id := logged[0].Movement.ID

	deleted, err := p.DeleteFetalMovement(ctx, "archer", id)
	require.NoError(t, err)
	require.False(t, deleted, "someone else's id is indistinguishable from a missing one")

	deleted, err = p.DeleteFetalMovement(ctx, "anna", id)
	require.NoError(t, err)
	require.True(t, deleted)

	deleted, err = p.DeleteFetalMovement(ctx, "anna", id)
	require.NoError(t, err)
	require.False(t, deleted)
}
