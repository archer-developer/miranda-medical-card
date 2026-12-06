package ask_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/ask"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func diaperAt(at string, d storage.Diaper) storage.Diaper {
	t, err := time.ParseInLocation("2006-01-02 15:04", at, minsk)
	if err != nil {
		panic(err)
	}
	d.UserID, d.ChangedAt = "kid", t
	return d
}

func newDiaperProvider(t *testing.T, diapers ...storage.Diaper) *ask.DiaperProvider {
	t.Helper()
	repo := storage.NewDiaperRepository(newTestStore(t))
	for _, d := range diapers {
		_, err := repo.Add(context.Background(), d)
		require.NoError(t, err)
	}
	return ask.NewDiaperProvider(repo, map[string]*time.Location{"kid": minsk})
}

func collectDiapers(t *testing.T, p *ask.DiaperProvider, req ask.KnowledgeRequest) string {
	t.Helper()
	req.UserID = "kid"
	chunks, err := p.Collect(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	return chunks[0].Content
}

// twoDays: every type, colours with and without a stated consistency, and
// a red stool on the second day.
func twoDays() []storage.Diaper {
	return []storage.Diaper{
		diaperAt("2026-11-10 07:00", storage.Diaper{Type: storage.DiaperTypeWet}),
		diaperAt("2026-11-10 09:30", storage.Diaper{Type: storage.DiaperTypeDirty, StoolColor: "yellow", StoolConsistency: "soft"}),
		diaperAt("2026-11-10 13:00", storage.Diaper{Type: storage.DiaperTypeMixed, StoolColor: "green"}),
		diaperAt("2026-11-10 16:00", storage.Diaper{Type: storage.DiaperTypeDry}),
		diaperAt("2026-11-11 06:00", storage.Diaper{Type: storage.DiaperTypeDirty, StoolColor: "red", StoolConsistency: "liquid"}),
		diaperAt("2026-11-11 08:00", storage.Diaper{Type: storage.DiaperTypeWet}),
	}
}

func TestDiaperProvider_Summary(t *testing.T) {
	content := collectDiapers(t, newDiaperProvider(t, twoDays()...), day("2026-11-10", "2026-11-11"))

	require.Contains(t, content, "Подгузники за 2026-11-10 — 2026-11-11 (Europe/Minsk)")
	require.Contains(t, content, "- смен: 6")
	require.Contains(t, content, "- по типам: только моча 2, только стул 2, моча и стул 1, сухой 1")
	// "mixed" counts for both: urine = wet + mixed, stool = dirty + mixed.
	require.Contains(t, content, "всего с мочой (только моча + моча и стул): 3; всего со стулом (только стул + моча и стул): 3")
	require.Contains(t, content, "- стул: всего 3 раза; цвет: жёлтый ×1, зелёный ×1, красный ×1; консистенция: жидкий ×1, мягкий ×1 (у 1 не указана)")
	require.Contains(t, content, "последняя смена: 2026-11-11 08:00; последний стул: 2026-11-11 06:00")
	// Stools 09:30, 13:00, 06:00 next day: gaps 3 h 30 and 17 h.
	require.Contains(t, content, "интервал между стулами: средний 10 ч 15 мин, максимальный 17 ч (2026-11-10 13:00 → 2026-11-11 06:00)")
	require.Contains(t, content, "ВНИМАНИЕ")
	require.Contains(t, content, "красный ×1 (2026-11-11 06:00)")
}

func TestDiaperProvider_NoColourIsNotAssumed(t *testing.T) {
	content := collectDiapers(t, newDiaperProvider(t,
		diaperAt("2026-11-10 09:30", storage.Diaper{Type: storage.DiaperTypeDirty}),
		diaperAt("2026-11-10 12:30", storage.Diaper{Type: storage.DiaperTypeDirty}),
	), day("2026-11-10", "2026-11-10"))

	require.Contains(t, content, "цвет не указан ни у одного")
	require.NotContains(t, content, "ВНИМАНИЕ")
}

func TestDiaperProvider_ColourFilterKeepsWarningAndIntervalsUnfiltered(t *testing.T) {
	req := day("2026-11-10", "2026-11-11")
	req.StoolColor = "green"
	content := collectDiapers(t, newDiaperProvider(t, twoDays()...), req)

	require.Contains(t, content, "фильтр: цвет стула «зелёный»")
	require.Contains(t, content, "- смен: 1")
	require.Contains(t, content, "по всем стулам периода, без учёта фильтра")
	require.Contains(t, content, "красный ×1", "a red stool is flagged even when the question asked about green")
}

func TestDiaperProvider_GroupByDayListsEmptyDays(t *testing.T) {
	req := day("2026-11-10", "2026-11-12")
	req.GroupBy = "day"
	content := collectDiapers(t, newDiaperProvider(t, twoDays()...), req)

	require.Contains(t, content, "2026-11-10: смен 4 (только моча 1, только стул 1, моча и стул 1, сухой 1); с мочой 2, со стулом 2")
	require.Contains(t, content, "2026-11-11: смен 2 (только моча 1, только стул 1); с мочой 1, со стулом 1")
	require.Contains(t, content, "2026-11-12: смен нет")
}

func TestDiaperProvider_LocalDayBoundary(t *testing.T) {
	// 01:30 Minsk on the 11th is 22:30 UTC on the 10th — still the 11th.
	content := collectDiapers(t, newDiaperProvider(t,
		diaperAt("2026-11-11 01:30", storage.Diaper{Type: storage.DiaperTypeWet}),
	), day("2026-11-11", "2026-11-11"))
	require.Contains(t, content, "- смен: 1")
}

func TestDiaperProvider_Errors(t *testing.T) {
	p := newDiaperProvider(t)
	for name, mutate := range map[string]func(*ask.KnowledgeRequest){
		"no from":         func(r *ask.KnowledgeRequest) { r.From = nil },
		"unknown type":    func(r *ask.KnowledgeRequest) { r.Type = "soaked" },
		"unknown colour":  func(r *ask.KnowledgeRequest) { r.StoolColor = "purple" },
		"colour on wet":   func(r *ask.KnowledgeRequest) { r.Type, r.StoolColor = "wet", "green" },
		"unknown groupBy": func(r *ask.KnowledgeRequest) { r.GroupBy = "hour" },
		"to before from": func(r *ask.KnowledgeRequest) {
			r.From, r.To = dateArg("2026-11-12", false), dateArg("2026-11-10", true)
		},
		"too many days daily": func(r *ask.KnowledgeRequest) { r.From, r.GroupBy = dateArg("2026-01-01", false), "day" },
	} {
		req := day("2026-11-10", "2026-11-11")
		req.UserID = "kid"
		mutate(&req)
		_, err := p.Collect(context.Background(), req)
		require.Error(t, err, name)
	}
}

// A filter that matches nothing must not swallow the warning: the summary
// used to stop at "смен: 0".
func TestDiaperProvider_EmptyFilterStillWarns(t *testing.T) {
	req := day("2026-11-10", "2026-11-11")
	req.StoolColor = "brown"
	content := collectDiapers(t, newDiaperProvider(t, twoDays()...), req)

	require.Contains(t, content, "- смен: 0")
	require.Contains(t, content, "интервал между стулами")
	require.Contains(t, content, "ВНИМАНИЕ")
	require.Contains(t, content, "красный ×1 (2026-11-11 06:00)")
	require.NotContains(t, content, "последняя смена")
}
