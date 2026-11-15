package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func TestLogFeedings_EveryTypeWritesJournalOnly(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	at := time.Now().Add(-6 * time.Hour).Truncate(time.Minute)

	logged, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeBreast, StartedAt: tp(at), BreastSide: storage.BreastSideBoth, LeftMinutes: ip(10), RightMinutes: ip(12)},
		{Type: storage.FeedingTypeBreast, StartedAt: tp(at.Add(time.Hour)), BreastSide: storage.BreastSideRight},
		{Type: storage.FeedingTypeFormula, StartedAt: tp(at.Add(2 * time.Hour)), EatenMl: ip(90), OfferedMl: ip(120), FormulaName: " Nutrilon 1 "},
		{Type: storage.FeedingTypeExpressedMilk, StartedAt: tp(at.Add(3 * time.Hour)), EatenMl: ip(60)},
		{Type: storage.FeedingTypeWater, StartedAt: tp(at.Add(4 * time.Hour)), EatenMl: ip(20)},
		{Type: storage.FeedingTypeSolids, StartedAt: tp(at.Add(5 * time.Hour)), Foods: []storage.FeedingFood{{Food: " кабачок ", EatenG: ip(40), FirstTime: true}}},
	})
	require.NoError(t, err)
	require.Len(t, logged, 6)
	require.Equal(t, "mom", logged[0].Feeding.LoggedBy)
	require.Equal(t, "Nutrilon 1", logged[2].Feeding.FormulaName)
	require.Equal(t, "кабачок", logged[5].Feeding.Foods[0].Food)

	timeline, err := storage.NewTimelineRepository(s).List(ctx, "kid", storage.TimelineFilter{})
	require.NoError(t, err)
	require.Empty(t, timeline, "feedings never reach timeline_events (docs/adr/011-journals.md §1.3)")
}

// TestLogFeedings_UnitRules is docs/adr/011-journals.md §4 rule by rule: a
// field from another type is an error, never silently dropped.
func TestLogFeedings_UnitRules(t *testing.T) {
	p, _ := newJournalPipeline(t)
	past := time.Now().Add(-time.Hour)
	for name, tc := range map[string]struct {
		entry pipeline.FeedingEntry
		want  string
	}{
		"unknown type":             {pipeline.FeedingEntry{Type: "juice"}, "type must be one of"},
		"grams on formula":         {pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, Foods: []storage.FeedingFood{{Food: "смесь", EatenG: ip(100)}}}, "foods is not allowed for type formula"},
		"ml on solids":             {pipeline.FeedingEntry{Type: storage.FeedingTypeSolids, EatenMl: ip(50), Foods: []storage.FeedingFood{{Food: "кабачок"}}}, "eatenMl is not allowed for type solids"},
		"ml on breast":             {pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, BreastSide: "left", EatenMl: ip(60)}, "eatenMl is not allowed for type breast"},
		"offered on water":         {pipeline.FeedingEntry{Type: storage.FeedingTypeWater, OfferedMl: ip(50)}, "offeredMl is not allowed for type water"},
		"formula name on milk":     {pipeline.FeedingEntry{Type: storage.FeedingTypeExpressedMilk, FormulaName: "Nan"}, "formulaName is not allowed"},
		"breast without side":      {pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, LeftMinutes: ip(10)}, "breastSide must be"},
		"left minutes, right side": {pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, BreastSide: "right", LeftMinutes: ip(10)}, "leftMinutes is set but breastSide is right"},
		"breast minutes too long":  {pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, BreastSide: "left", LeftMinutes: ip(600)}, "leftMinutes must be 1..120"},
		"offered less than eaten":  {pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, EatenMl: ip(120), OfferedMl: ip(90)}, "offeredMl (90) is less than eatenMl (120)"},
		"litres passed as ml":      {pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, EatenMl: ip(1200)}, "eatenMl must be 0..500"},
		"solids without foods":     {pipeline.FeedingEntry{Type: storage.FeedingTypeSolids}, "foods must list at least one"},
		"empty food name":          {pipeline.FeedingEntry{Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "  "}}}, "foods[0].food must be"},
		"too many grams":           {pipeline.FeedingEntry{Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "каша", EatenG: ip(2000)}}}, "foods[0].eatenG must be 0..500"},
		"future start":             {pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: tp(time.Now().Add(3 * time.Hour))}, "startedAt is in the future"},
		"end before start":         {pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: &past, EndedAt: tp(past.Add(-time.Minute * 5))}, "endedAt is before startedAt"},
		"end far after start":      {pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: tp(past.Add(-10 * time.Hour)), EndedAt: &past}, "more than 4h0m0s after"},
	} {
		_, err := p.LogFeedings(context.Background(), "kid", "kid", []pipeline.FeedingEntry{tc.entry})
		require.ErrorIs(t, err, pipeline.ErrInvalidFeeding, name)
		require.ErrorContains(t, err, tc.want, name)
	}
}

func TestLogFeedings_RefusedBottleIsZeroNotMissing(t *testing.T) {
	p, _ := newJournalPipeline(t)
	logged, err := p.LogFeedings(context.Background(), "kid", "kid", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeFormula, EatenMl: ip(0), OfferedMl: ip(120)},
	})
	require.NoError(t, err)
	require.Equal(t, 0, *logged[0].Feeding.EatenMl)
}

func TestLogFeedings_OneBadEntryWritesNothing(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	past := time.Now().Add(-time.Hour)
	_, err := p.LogFeedings(ctx, "kid", "kid", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeWater, StartedAt: &past, EatenMl: ip(20)},
		{Type: storage.FeedingTypeFormula, StartedAt: &past, EatenMl: ip(9000)},
	})
	require.ErrorContains(t, err, "entries[1]")

	list, _, err := p.ListFeedings(ctx, "kid", past.Add(-time.Hour), time.Now(), "", 0)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestLogFeedings_RepeatedSendIsNotDuplicated(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	at := time.Now().Add(-time.Hour)
	bottle := pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: &at, EatenMl: ip(120)}

	first, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{bottle})
	require.NoError(t, err)
	again, err := p.LogFeedings(ctx, "kid", "dad", []pipeline.FeedingEntry{bottle})
	require.NoError(t, err)
	require.True(t, again[0].Duplicate, "the same bottle logged by both parents is still one bottle")
	require.Equal(t, first[0].Feeding.ID, again[0].Feeding.ID)

	// Same minute, different type: breastfeeding then a top-up bottle is
	// two feedings.
	topUp, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{{Type: storage.FeedingTypeBreast, StartedAt: &at, BreastSide: "left"}})
	require.NoError(t, err)
	require.False(t, topUp[0].Duplicate)
}

func TestListFeedings_TypeFilterNewestFirstTruncated(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	base := time.Now().Add(-5 * time.Hour).Truncate(time.Minute)
	_, err := p.LogFeedings(ctx, "kid", "kid", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeFormula, StartedAt: tp(base), EatenMl: ip(90)},
		{Type: storage.FeedingTypeBreast, StartedAt: tp(base.Add(time.Hour)), BreastSide: "left"},
		{Type: storage.FeedingTypeFormula, StartedAt: tp(base.Add(2 * time.Hour)), EatenMl: ip(100)},
	})
	require.NoError(t, err)

	formula, truncated, err := p.ListFeedings(ctx, "kid", base, base.Add(3*time.Hour), storage.FeedingTypeFormula, 1)
	require.NoError(t, err)
	require.True(t, truncated)
	require.Len(t, formula, 1)
	require.Equal(t, 100, *formula[0].EatenMl, "newest formula feeding first")
}

func TestDeleteFeeding_OwnerScopedIdempotent(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	logged, err := p.LogFeedings(ctx, "kid", "kid", []pipeline.FeedingEntry{{Type: storage.FeedingTypeWater, EatenMl: ip(20)}})
	require.NoError(t, err)
	id := logged[0].Feeding.ID

	deleted, err := p.DeleteFeeding(ctx, "someone_else", id)
	require.NoError(t, err)
	require.False(t, deleted)
	deleted, err = p.DeleteFeeding(ctx, "kid", id)
	require.NoError(t, err)
	require.True(t, deleted)
	deleted, err = p.DeleteFeeding(ctx, "kid", id)
	require.NoError(t, err)
	require.False(t, deleted)
}
