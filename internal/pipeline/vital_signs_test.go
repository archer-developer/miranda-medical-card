package pipeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/profile"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func fp(v float64) *float64 { return &v }

// TestLogVitalSigns_WeightUnitsConvergeOnKg is the reason weight has two
// fields (docs/adr/012-self-reported-vital-signs.md §4): a baby is weighed
// in grams, an adult in kg, and the caller passes whichever the user said.
func TestLogVitalSigns_WeightUnitsConvergeOnKg(t *testing.T) {
	p, _ := newJournalPipeline(t)
	day := time.Now().Add(-48 * time.Hour)
	logged, err := p.LogVitalSigns(context.Background(), "eugene", "anna", []pipeline.VitalSignEntry{
		{Type: "weight", MeasuredAt: tp(day), WeightG: ip(3650)},
		{Type: "weight", MeasuredAt: tp(day.Add(24 * time.Hour)), WeightKg: fp(3.7204)},
	})
	require.NoError(t, err)
	require.Equal(t, 3.65, logged[0].VitalSign.Value)
	require.Equal(t, "kg", logged[0].VitalSign.Unit)
	require.Equal(t, 3.72, logged[1].VitalSign.Value, "kg is kept to the gram")
	require.True(t, logged[0].VitalSign.IsSelfReported())
	require.Equal(t, "anna", logged[0].VitalSign.LoggedBy)
	require.Empty(t, logged[0].VitalSign.DocumentID)
}

func TestLogVitalSigns_Validation(t *testing.T) {
	p, _ := newJournalPipeline(t)
	for name, tc := range map[string]struct {
		entry pipeline.VitalSignEntry
		want  string
	}{
		"unknown type":        {pipeline.VitalSignEntry{Type: "bmi"}, "type must be one of"},
		"both weight fields":  {pipeline.VitalSignEntry{Type: "weight", WeightG: ip(3650), WeightKg: fp(3.65)}, "exactly one of weightG or weightKg"},
		"no weight":           {pipeline.VitalSignEntry{Type: "weight"}, "weight needs weightG or weightKg"},
		"grams passed as kg":  {pipeline.VitalSignEntry{Type: "weight", WeightKg: fp(3650)}, "weight must be 0.3..300 kg"},
		"kg passed as grams":  {pipeline.VitalSignEntry{Type: "weight", WeightG: ip(4)}, "weight must be 0.3..300 kg"},
		"field of other type": {pipeline.VitalSignEntry{Type: "weight", WeightG: ip(3650), HeightCm: fp(52)}, "heightCm is not allowed for type weight"},
		"height in metres":    {pipeline.VitalSignEntry{Type: "height", HeightCm: fp(1.8)}, "heightCm must be 20..250"},
		"fever in fahrenheit": {pipeline.VitalSignEntry{Type: "temperature", TemperatureC: fp(101.3)}, "temperatureC must be 30..45"},
		"pulse missing":       {pipeline.VitalSignEntry{Type: "pulse"}, "pulse needs pulseBpm"},
		"bp half":             {pipeline.VitalSignEntry{Type: "blood_pressure", Systolic: ip(120)}, "needs both systolic and diastolic"},
		"bp reversed":         {pipeline.VitalSignEntry{Type: "blood_pressure", Systolic: ip(80), Diastolic: ip(120)}, "systolic (80) must be greater"},
		"future":              {pipeline.VitalSignEntry{Type: "pulse", PulseBpm: ip(70), MeasuredAt: tp(time.Now().Add(3 * time.Hour))}, "measuredAt is in the future"},
	} {
		_, err := p.LogVitalSigns(context.Background(), "eugene", "anna", []pipeline.VitalSignEntry{tc.entry})
		require.ErrorIs(t, err, pipeline.ErrInvalidVitalSign, name)
		require.ErrorContains(t, err, tc.want, name)
	}
}

func TestLogVitalSigns_TimelineProfileAndDuplicates(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	at := time.Now().Add(-3 * time.Hour)
	entry := pipeline.VitalSignEntry{Type: "weight", MeasuredAt: &at, WeightG: ip(3520), Note: "после кормления"}

	first, err := p.LogVitalSigns(ctx, "eugene", "anna", []pipeline.VitalSignEntry{entry})
	require.NoError(t, err)
	again, err := p.LogVitalSigns(ctx, "eugene", "archer", []pipeline.VitalSignEntry{entry})
	require.NoError(t, err)
	require.True(t, again[0].Duplicate, "the same weighing sent twice is one measurement")
	require.Equal(t, first[0].VitalSign.ID, again[0].VitalSign.ID)

	events, err := storage.NewTimelineRepository(s).List(ctx, "eugene", storage.TimelineFilter{})
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, "vital_sign", events[0].Type)
	require.Equal(t, "Вес: 3.52 kg", events[0].Summary)

	built, ok, err := profile.NewStore(storage.NewProfileRepository(s)).Get(ctx, "eugene")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, built.LatestVitalSigns, 1)
	require.True(t, built.LatestVitalSigns[0].SelfReported)
	require.Equal(t, "anna", built.LatestVitalSigns[0].LoggedBy)
}

// TestLogVitalSigns_KeepsNutritionGuidance: a vital sign can't change
// Nutrition Guidance, so the stored one is carried over — regenerating it
// would be an LLM call with an identical input
// (docs/adr/012-self-reported-vital-signs.md §7).
func TestLogVitalSigns_KeepsNutritionGuidance(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	store := profile.NewStore(storage.NewProfileRepository(s))
	guidance := profile.NutritionGuidance{Recommendations: []profile.NutritionNote{{Text: "грудное вскармливание", Reason: "возраст"}}}
	require.NoError(t, store.Replace(ctx, profile.Profile{UserID: "eugene", NutritionGuidance: guidance, RebuiltAt: time.Now()}))

	_, err := p.LogVitalSigns(ctx, "eugene", "anna", []pipeline.VitalSignEntry{{Type: "weight", WeightG: ip(3600)}})
	require.NoError(t, err)

	built, _, err := store.Get(ctx, "eugene")
	require.NoError(t, err)
	require.Equal(t, guidance, built.NutritionGuidance)
	require.Len(t, built.LatestVitalSigns, 1)
}

func TestDeleteVitalSign_OnlySelfReported(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	repo := storage.NewVitalSignRepository(s)
	require.NoError(t, repo.ReplaceForDocument(ctx, "doc1", []normalization.VitalSign{{ID: "vital_doc", UserID: "eugene", Type: "height", Value: 52, Unit: "cm"}}))

	_, err := p.DeleteVitalSign(ctx, "eugene", "vital_doc")
	require.ErrorIs(t, err, pipeline.ErrDocumentVitalSign)

	logged, err := p.LogVitalSigns(ctx, "eugene", "anna", []pipeline.VitalSignEntry{{Type: "weight", WeightG: ip(3600)}})
	require.NoError(t, err)
	id := logged[0].VitalSign.ID

	deleted, err := p.DeleteVitalSign(ctx, "someone_else", id)
	require.NoError(t, err)
	require.False(t, deleted)
	deleted, err = p.DeleteVitalSign(ctx, "eugene", id)
	require.NoError(t, err)
	require.True(t, deleted)
	deleted, err = p.DeleteVitalSign(ctx, "eugene", id)
	require.NoError(t, err)
	require.False(t, deleted)

	events, err := storage.NewTimelineRepository(s).List(ctx, "eugene", storage.TimelineFilter{})
	require.NoError(t, err)
	require.Empty(t, events, "its timeline event goes with it")
}

func TestListVitalSigns_HistoryNewestFirstAcrossSources(t *testing.T) {
	ctx := context.Background()
	p, s := newJournalPipeline(t)
	base := time.Now().Add(-10 * 24 * time.Hour).Truncate(time.Minute)
	require.NoError(t, storage.NewVitalSignRepository(s).ReplaceForDocument(ctx, "doc_discharge", []normalization.VitalSign{
		{ID: "vital_doc_0", UserID: "eugene", Type: "weight", Value: 3650, Unit: "г", MeasuredAt: tp(base)},
		{ID: "vital_doc_1", UserID: "eugene", Type: "height", Value: 52, Unit: "cm", MeasuredAt: tp(base)},
	}))
	_, err := p.LogVitalSigns(ctx, "eugene", "anna", []pipeline.VitalSignEntry{
		{Type: "weight", MeasuredAt: tp(base.Add(48 * time.Hour)), WeightG: ip(3520)},
		{Type: "weight", MeasuredAt: tp(base.Add(96 * time.Hour)), WeightG: ip(3580)},
	})
	require.NoError(t, err)

	weights, truncated, err := p.ListVitalSigns(ctx, "eugene", "weight", nil, nil, 0)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, weights, 3, "the whole history, both sources")
	require.Equal(t, 3.58, weights[0].Value, "newest first")
	require.Equal(t, "vital_doc_0", weights[2].ID)

	from := base.Add(24 * time.Hour)
	recent, _, err := p.ListVitalSigns(ctx, "eugene", "weight", &from, nil, 1)
	require.NoError(t, err)
	require.Len(t, recent, 1)
}
