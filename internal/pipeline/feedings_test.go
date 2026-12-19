package pipeline_test

import (
	"context"
	"strings"
	"sync"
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

// A breast feeding logged with minutes but no endedAt is closed at
// startedAt + left + right; an explicit endedAt wins; no minutes stays open.
func TestLogFeedings_BreastEndDerivedFromMinutes(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	at := time.Now().Add(-6 * time.Hour).Truncate(time.Minute)

	logged, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeBreast, StartedAt: tp(at), BreastSide: storage.BreastSideRight, RightMinutes: ip(6)},
		{Type: storage.FeedingTypeBreast, StartedAt: tp(at.Add(time.Hour)), BreastSide: storage.BreastSideBoth, LeftMinutes: ip(10), RightMinutes: ip(12)},
		{Type: storage.FeedingTypeBreast, StartedAt: tp(at.Add(2 * time.Hour)), BreastSide: storage.BreastSideLeft, LeftMinutes: ip(10), EndedAt: tp(at.Add(2*time.Hour + 15*time.Minute))},
		{Type: storage.FeedingTypeBreast, StartedAt: tp(at.Add(3 * time.Hour)), BreastSide: storage.BreastSideLeft},
	})
	require.NoError(t, err)
	require.True(t, logged[0].Feeding.EndedAt.Equal(at.Add(6*time.Minute)))
	require.True(t, logged[1].Feeding.EndedAt.Equal(at.Add(time.Hour+22*time.Minute)))
	require.True(t, logged[2].Feeding.EndedAt.Equal(at.Add(2*time.Hour+15*time.Minute)), "explicit endedAt wins")
	require.Nil(t, logged[3].Feeding.EndedAt, "no minutes: stays open")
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

// startFeeding logs one open feeding (no endedAt) for "kid", as both the
// baby terminal and Miranda do on "начала кормить".
func startFeeding(t *testing.T, p *pipeline.Pipeline, e pipeline.FeedingEntry) storage.Feeding {
	t.Helper()
	logged, err := p.LogFeedings(context.Background(), "kid", "mom", []pipeline.FeedingEntry{e})
	require.NoError(t, err)
	require.Nil(t, logged[0].Feeding.EndedAt)
	return logged[0].Feeding
}

func TestFinishFeeding_BreastOneSideDefaultsMinutesToElapsed(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)
	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideLeft})

	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EndedAt: tp(start.Add(25 * time.Minute))})
	require.NoError(t, err)
	require.True(t, done.EndedAt.Equal(start.Add(25*time.Minute)))
	require.Equal(t, 25, *done.LeftMinutes, "one side, no minutes given: that side gets the elapsed time")
	require.Nil(t, done.RightMinutes)
	require.Equal(t, "mom", done.LoggedBy, "loggedBy stays whoever noted the start")
}

func TestFinishFeeding_ElapsedMinutesAreClamped(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)
	long := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideRight})
	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: long.ID, EndedAt: tp(start.Add(150 * time.Minute))})
	require.NoError(t, err)
	require.Equal(t, 120, *done.RightMinutes, "elapsed 150 min is clamped to the 120 a stated value may have")

	start2 := start.Add(2 * time.Hour)
	short := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start2, BreastSide: storage.BreastSideLeft})
	done, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: short.ID, EndedAt: &start2})
	require.NoError(t, err)
	require.Equal(t, 1, *done.LeftMinutes, "finished within its first minute: clamped up to 1")
}

func TestFinishFeeding_BothSidesNeedBothMinutes(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideLeft})

	_, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, BreastSide: storage.BreastSideBoth, LeftMinutes: ip(10)})
	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
	require.ErrorContains(t, err, "breastSide both needs leftMinutes and rightMinutes")

	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, BreastSide: storage.BreastSideBoth, LeftMinutes: ip(10), RightMinutes: ip(12)})
	require.NoError(t, err, "the refused finish left the feeding open")
	require.Equal(t, storage.BreastSideBoth, done.BreastSide, "the side given at finish overrides the started one")
	require.Equal(t, 10, *done.LeftMinutes)
	require.Equal(t, 12, *done.RightMinutes)
}

func TestFinishFeeding_BottleMergesOverStartedFields(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: &start, OfferedMl: ip(120), FormulaName: "Nutrilon 1", Note: "старт"})

	_, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(150)})
	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
	require.ErrorContains(t, err, "offeredMl (120) is less than eatenMl (150)", "the stored offeredMl takes part in the merged check")

	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(90), Note: " срыгнул "})
	require.NoError(t, err)
	require.Equal(t, 90, *done.EatenMl)
	require.Equal(t, 120, *done.OfferedMl, "a field not given keeps the started value")
	require.Equal(t, "Nutrilon 1", done.FormulaName)
	require.Equal(t, "срыгнул", done.Note, "a field given overrides the stored one")
}

// TestFinishFeeding_ValidatesTheMergedRow is S-17: the merged row passes
// log_feeding's rules, and water and solids have no duration to finish.
func TestFinishFeeding_ValidatesTheMergedRow(t *testing.T) {
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-90 * time.Minute).Truncate(time.Minute)
	breast := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideLeft})
	bottle := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeExpressedMilk, StartedAt: tp(start.Add(time.Minute))})
	water := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: tp(start.Add(2 * time.Minute)), EatenMl: ip(20)})
	solids := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeSolids, StartedAt: tp(start.Add(3 * time.Minute)), Foods: []storage.FeedingFood{{Food: "кабачок"}}})
	forgotten := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: tp(start.Add(-6 * time.Hour)), BreastSide: storage.BreastSideRight})

	for name, tc := range map[string]struct {
		fin  pipeline.FeedingFinish
		want string
	}{
		"water has no duration":       {pipeline.FeedingFinish{FeedingID: water.ID}, "water and solids"},
		"solids have no duration":     {pipeline.FeedingFinish{FeedingID: solids.ID}, "water and solids"},
		"end before start":            {pipeline.FeedingFinish{FeedingID: breast.ID, EndedAt: tp(start.Add(-time.Minute))}, "endedAt is before the feeding's start"},
		"now is over 4h after start":  {pipeline.FeedingFinish{FeedingID: forgotten.ID}, "more than 4h0m0s after the feeding's start"},
		"end in the future":           {pipeline.FeedingFinish{FeedingID: breast.ID, EndedAt: tp(time.Now().Add(3 * time.Hour))}, "endedAt is in the future"},
		"minutes out of range":        {pipeline.FeedingFinish{FeedingID: breast.ID, LeftMinutes: ip(600)}, "leftMinutes must be 1..120"},
		"minutes contradict the side": {pipeline.FeedingFinish{FeedingID: breast.ID, RightMinutes: ip(10)}, "rightMinutes is set but breastSide is left"},
		"unknown side":                {pipeline.FeedingFinish{FeedingID: breast.ID, BreastSide: "middle"}, "breastSide must be left, right or both"},
		"ml on breast":                {pipeline.FeedingFinish{FeedingID: breast.ID, EatenMl: ip(60)}, "eatenMl is not allowed for type breast"},
		"minutes on a bottle":         {pipeline.FeedingFinish{FeedingID: bottle.ID, LeftMinutes: ip(10)}, "leftMinutes is not allowed for type expressed_milk"},
		"formula name on breast milk": {pipeline.FeedingFinish{FeedingID: bottle.ID, FormulaName: "Nan"}, "formulaName is not allowed for type expressed_milk"},
		"litres passed as ml":         {pipeline.FeedingFinish{FeedingID: bottle.ID, EatenMl: ip(1200)}, "eatenMl must be 0..500"},
		"note too long":               {pipeline.FeedingFinish{FeedingID: bottle.ID, Note: string(make([]rune, 501))}, "at most 500 characters"},
		"unknown feedingId":           {pipeline.FeedingFinish{FeedingID: "feed_missing"}, "no open feeding with feedingId"},
	} {
		_, err := p.FinishFeeding(context.Background(), "kid", tc.fin)
		require.ErrorIs(t, err, pipeline.ErrInvalidFeeding, name)
		require.ErrorContains(t, err, tc.want, name)
	}

	got, _, err := p.ListFeedings(context.Background(), "kid", start.Add(-time.Hour), time.Now(), storage.FeedingTypeBreast, 0)
	require.NoError(t, err)
	require.Nil(t, got[0].EndedAt, "every refused finish left the feeding open")
}

func TestFinishFeeding_AlreadyFinished(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: &start})
	_, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(90)})
	require.NoError(t, err)

	_, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(10)})
	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
	require.ErrorContains(t, err, "already finished")

	logged, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{{Type: storage.FeedingTypeFormula, StartedAt: tp(start.Add(time.Minute)), EndedAt: tp(start.Add(20 * time.Minute)), EatenMl: ip(60)}})
	require.NoError(t, err)
	_, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: logged[0].Feeding.ID})
	require.ErrorContains(t, err, "already finished", "a feeding logged with its end is finished from the start")
}

// TestFinishFeeding_ConcurrentFinishesOneWins is S-15's race: two devices
// finishing the same feeding at once — exactly one succeeds, the other
// gets INVALID_FEEDING "already finished" whichever way they interleave.
func TestFinishFeeding_ConcurrentFinishesOneWins(t *testing.T) {
	p, _ := newJournalPipeline(t)
	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeExpressedMilk, StartedAt: &start})

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = p.FinishFeeding(context.Background(), "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(10 * (i + 1))})
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
		require.ErrorContains(t, err, "already finished")
	}
	require.Equal(t, 1, ok, "exactly one concurrent finish wins")
}

// TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding is S-16: without
// feedingId the target is the most recent open breast/bottle feeding
// started within 4 h — an instant water/solids entry or a bottle already
// logged with its amount is never "open", however recent.
func TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	now := time.Now().Truncate(time.Minute)
	stale := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: tp(now.Add(-5 * time.Hour)), BreastSide: storage.BreastSideLeft})
	older := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: tp(now.Add(-3 * time.Hour)), BreastSide: storage.BreastSideRight})
	latest := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: tp(now.Add(-40 * time.Minute)), OfferedMl: ip(120)})
	startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: tp(now.Add(-20 * time.Minute)), EatenMl: ip(60)})
	startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: tp(now.Add(-10 * time.Minute)), EatenMl: ip(20)})

	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{EatenMl: ip(100)})
	require.NoError(t, err)
	require.Equal(t, latest.ID, done.ID, "skips the water and the bottle that already has its amount")

	done, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{EndedAt: tp(now.Add(-150 * time.Minute))})
	require.NoError(t, err)
	require.Equal(t, older.ID, done.ID, "then the next open one")
	require.Equal(t, 30, *done.RightMinutes)

	_, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{})
	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
	require.ErrorContains(t, err, "no open feeding", "a feeding started over 4 h ago is never the default target")

	done, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: stale.ID, EndedAt: tp(now.Add(-4 * time.Hour))})
	require.NoError(t, err, "with its feedingId and a real endedAt the stale one can still be finished")
	require.Equal(t, 60, *done.LeftMinutes)
}

// TestFinishFeeding_OtherUsersFeedingLooksMissing is the pipeline half of
// S-18: a feeding of another card is "no open feeding", word for word the
// same as an id that does not exist.
func TestFinishFeeding_OtherUsersFeedingLooksMissing(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideLeft})

	_, errOther := p.FinishFeeding(ctx, "other_kid", pipeline.FeedingFinish{FeedingID: open.ID})
	_, errMissing := p.FinishFeeding(ctx, "other_kid", pipeline.FeedingFinish{FeedingID: "feed_missing"})
	require.ErrorIs(t, errOther, pipeline.ErrInvalidFeeding)
	require.Equal(t, strings.Replace(errMissing.Error(), "feed_missing", open.ID, 1), errOther.Error())

	list, _, err := p.ListFeedings(ctx, "kid", time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "", 0)
	require.NoError(t, err)
	require.Nil(t, list[0].EndedAt, "the other card's finish must not touch it")
}
