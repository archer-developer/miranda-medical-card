package ask_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/ask"
	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

type fakeVitalRepo []normalization.VitalSign

func (r fakeVitalRepo) ListByUser(_ context.Context, userID string) ([]normalization.VitalSign, error) {
	var out []normalization.VitalSign
	for _, v := range r {
		if v.UserID == userID {
			out = append(out, v)
		}
	}
	return out, nil
}

type fakeTitles map[string]string

func (f fakeTitles) Get(_ context.Context, id, _ string) (storage.MedicalDocument, error) {
	title, ok := f[id]
	if !ok {
		return storage.MedicalDocument{}, storage.ErrNotFound
	}
	return storage.MedicalDocument{ID: id, Title: title}, nil
}

// minskAt is a local Minsk time ("2006-01-02 15:04", or a bare date for
// local midnight).
func minskAt(s string) *time.Time {
	layout := "2006-01-02 15:04"
	if len(s) == len("2006-01-02") {
		layout = "2006-01-02"
	}
	t, err := time.ParseInLocation(layout, s, minsk)
	if err != nil {
		panic(err)
	}
	return &t
}

func selfWeight(id, at string, kg float64, by string) normalization.VitalSign {
	return normalization.VitalSign{ID: id, UserID: "eugene", Type: "weight", Value: kg, Unit: "kg", MeasuredAt: minskAt(at),
		SourceType: normalization.VitalSignSourceSelfReported, LoggedBy: by}
}

func collectVitals(t *testing.T, repo fakeVitalRepo, req ask.KnowledgeRequest) string {
	t.Helper()
	req.UserID = "eugene"
	p := ask.NewVitalSignProvider(repo, fakeTitles{"doc_discharge": "Выписка из роддома"}, map[string]*time.Location{"eugene": minsk})
	chunks, err := p.Collect(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	return chunks[0].Content
}

// newbornWeights is the motivating case: a discharge summary gives the
// birth weight in grams, the parents then log in kg.
func newbornWeights() fakeVitalRepo {
	return fakeVitalRepo{
		selfWeight("v3", "2026-11-17 10:30", 3.58, "archer"),
		{ID: "v1", UserID: "eugene", DocumentID: "doc_discharge", Type: "weight", Value: 3650, Unit: "г", MeasuredAt: minskAt("2026-11-13")},
		selfWeight("v2", "2026-11-15 09:00", 3.52, "anna"),
		selfWeight("v4", "2026-11-20", 3.79, "anna"),
		{ID: "h1", UserID: "eugene", DocumentID: "doc_discharge", Type: "height", Value: 52, Unit: "см", MeasuredAt: minskAt("2026-11-13")},
	}
}

func TestVitalSignProvider_WeightHistoryAcrossSourcesAndUnits(t *testing.T) {
	content := collectVitals(t, newbornWeights(), ask.KnowledgeRequest{Type: "weight"})

	require.Contains(t, content, "Вес (Europe/Minsk), 4 измерения с 2026-11-13 по 2026-11-20:")
	require.Contains(t, content, "- 2026-11-13: 3.65 кг (3650 г) — документ «Выписка из роддома»", "a document's grams are brought to kg")
	require.Contains(t, content, "- 2026-11-15 09:00: 3.52 кг (3520 г) — запись пользователя (anna)")
	require.Contains(t, content, "- 2026-11-17 10:30: 3.58 кг (3580 г) — запись пользователя (archer)")
	require.Contains(t, content, "- 2026-11-20: 3.79 кг (3790 г) — запись пользователя (anna)", "a date-only weighing shows no time")
	require.Contains(t, content, "- изменение: +0.14 кг (+140 г) за 7 дн (в среднем +20 г/сутки); минимум 3.52 кг (3520 г) (2026-11-15), максимум 3.79 кг (3790 г) (2026-11-20)")
	require.Contains(t, content, "- от минимума (3.52 кг (3520 г), 2026-11-15) до последнего: +0.27 кг (+270 г) за 4.6 дн (в среднем +58 г/сутки)", // 270 g over 4.625 days
		"a newborn's gain since the lowest point, computed rather than left to the model")
	require.NotContains(t, content, "Рост", "only the asked-for type")

	// Chronological order regardless of insertion order.
	require.Less(t, indexOf(content, "- 2026-11-13"), indexOf(content, "- 2026-11-15 09:00"))
	require.Less(t, indexOf(content, "- 2026-11-17 10:30"), indexOf(content, "- 2026-11-20:"))
}

func TestVitalSignProvider_PeriodIsLocalDays(t *testing.T) {
	content := collectVitals(t, newbornWeights(), ask.KnowledgeRequest{Type: "weight", From: dateArg("2026-11-15", false), To: dateArg("2026-11-17", true)})
	require.Contains(t, content, "2 измерения с 2026-11-15 по 2026-11-17")
	require.Contains(t, content, "- изменение: +0.06 кг (+60 г) за 2.1 дн (в среднем +29 г/сутки)", "60 g over 49.5 h (2.06 days)")
}

func TestVitalSignProvider_UnknownUnitIsShownButNotComputed(t *testing.T) {
	repo := fakeVitalRepo{
		{ID: "v1", UserID: "eugene", DocumentID: "doc_x", Type: "weight", Value: 8, Unit: "lb", MeasuredAt: minskAt("2026-11-13")},
		selfWeight("v2", "2026-11-15", 3.52, "anna"),
		selfWeight("v3", "2026-11-17", 3.60, "anna"),
	}
	content := collectVitals(t, repo, ask.KnowledgeRequest{Type: "weight"})
	require.Contains(t, content, "8 lb (единица не распознана — в расчёт динамики не входит)")
	require.Contains(t, content, "- изменение: +0.08 кг (+80 г) за 2 дн", "the change runs between the comparable measurements only")
	require.Contains(t, content, "Измерений с нераспознанной единицей: 1")
	require.NotContains(t, content, "от минимума", "the minimum is the first comparable point — nothing to add")
}

func TestVitalSignProvider_BloodPressureAndUndated(t *testing.T) {
	repo := fakeVitalRepo{
		{ID: "b1", UserID: "eugene", Type: "blood_pressure", Systolic: 140, Diastolic: 90, MeasuredAt: minskAt("2026-11-01 08:00"), SourceType: normalization.VitalSignSourceSelfReported},
		{ID: "b2", UserID: "eugene", Type: "blood_pressure", Systolic: 125, Diastolic: 80, MeasuredAt: minskAt("2026-11-03 08:00"), SourceType: normalization.VitalSignSourceSelfReported},
		{ID: "b3", UserID: "eugene", DocumentID: "doc_discharge", Type: "blood_pressure", Systolic: 130, Diastolic: 85},
	}
	content := collectVitals(t, repo, ask.KnowledgeRequest{Type: "blood_pressure"})
	require.Contains(t, content, "- 2026-11-01 08:00: 140/90 мм рт. ст. — запись пользователя")
	require.Contains(t, content, "- изменение: с 140/90 до 125/80 мм рт. ст. за 2 дн")
	require.Contains(t, content, "Ещё 1 измерение без даты в историю не включены.")
}

func TestVitalSignProvider_EmptyAndBadType(t *testing.T) {
	content := collectVitals(t, newbornWeights(), ask.KnowledgeRequest{Type: "pulse"})
	require.Contains(t, content, "Пульс (Europe/Minsk): измерений за период нет")

	p := ask.NewVitalSignProvider(newbornWeights(), nil, nil)
	_, err := p.Collect(context.Background(), ask.KnowledgeRequest{UserID: "eugene", Type: "bmi"})
	require.ErrorContains(t, err, "type must be one of")
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
