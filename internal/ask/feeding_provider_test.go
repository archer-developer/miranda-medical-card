package ask_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/ask"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// feedingAt builds a feeding at a local Minsk time ("2006-01-02 15:04").
func feedingAt(at string, f storage.Feeding) storage.Feeding {
	t, err := time.ParseInLocation("2006-01-02 15:04", at, minsk)
	if err != nil {
		panic(err)
	}
	f.UserID, f.StartedAt = "kid", t
	return f
}

func newFeedingProvider(t *testing.T, feedings ...storage.Feeding) *ask.FeedingProvider {
	t.Helper()
	repo := storage.NewFeedingRepository(newTestStore(t))
	for _, f := range feedings {
		_, err := repo.Add(context.Background(), f)
		require.NoError(t, err)
	}
	return ask.NewFeedingProvider(repo, map[string]*time.Location{"kid": minsk})
}

func collectFeedings(t *testing.T, p *ask.FeedingProvider, req ask.KnowledgeRequest) string {
	t.Helper()
	req.UserID = "kid"
	chunks, err := p.Collect(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, chunks, 1, "one chunk, so the per-call chunk cap can never cut a breakdown short")
	return chunks[0].Content
}

func day(from, to string) ask.KnowledgeRequest {
	return ask.KnowledgeRequest{From: dateArg(from, false), To: dateArg(to, true)}
}

// aDay is a representative day: breastfeeding on both sides and one side,
// bottles with and without a stated volume, water, and a first-time food.
func aDay() []storage.Feeding {
	return []storage.Feeding{
		feedingAt("2026-11-10 06:00", storage.Feeding{Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideBoth, LeftMinutes: fip(10), RightMinutes: fip(12)}),
		feedingAt("2026-11-10 08:30", storage.Feeding{Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideRight}),
		feedingAt("2026-11-10 11:00", storage.Feeding{Type: storage.FeedingTypeFormula, EatenMl: fip(90), OfferedMl: fip(120), FormulaName: "Nutrilon 1"}),
		feedingAt("2026-11-10 14:00", storage.Feeding{Type: storage.FeedingTypeFormula, FormulaName: "Nutrilon 1"}),
		feedingAt("2026-11-10 15:00", storage.Feeding{Type: storage.FeedingTypeWater, EatenMl: fip(20)}),
		feedingAt("2026-11-10 17:00", storage.Feeding{Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "кабачок", EatenG: fip(40), FirstTime: true}, {Food: "яблоко"}}}),
		feedingAt("2026-11-10 21:00", storage.Feeding{Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideLeft, LeftMinutes: fip(15)}),
	}
}

func fip(v int) *int { return &v }

func TestFeedingProvider_DaySummary(t *testing.T) {
	content := collectFeedings(t, newFeedingProvider(t, aDay()...), day("2026-11-10", "2026-11-10"))

	require.Contains(t, content, "Кормления за 2026-11-10 (Europe/Minsk)")
	require.Contains(t, content, "- кормлений: 7")
	// "both" counts on each side; the right-only feeding has no minutes.
	require.Contains(t, content, "- грудь: 3 раза; левая: 2 раза, 25 мин; правая: 2 раза, 12 мин (у 1 без длительности)")
	// The bottle without a volume is named as left out of the sum.
	require.Contains(t, content, "- смесь: 2 раза; съедено 90 мл (в 1 записи с объёмом; 1 без объёма в сумму не вошли); предложено 120 мл (в 1 записи); смеси: Nutrilon 1 ×2")
	require.Contains(t, content, "- сцеженное молоко: 0")
	require.Contains(t, content, "- вода: 1 раз; выпито 20 мл")
	require.Contains(t, content, "- прикорм: 1 раз; кабачок: 1 раз, 40 г; яблоко: 1 раз, 0 г (1 без веса); впервые введены: кабачок (17:00)")
	require.Contains(t, content, "- интервал между кормлениями: средний 2 ч 30 мин, максимальный 4 ч (17:00 → 21:00)")
	require.Contains(t, content, "- последнее кормление: 21:00")
	require.Contains(t, content, "Объём грудного молока не измеряется")
	require.NotContains(t, content, "фильтр")
}

func TestFeedingProvider_BreastSideFilter(t *testing.T) {
	req := day("2026-11-10", "2026-11-10")
	req.BreastSide = storage.BreastSideRight
	content := collectFeedings(t, newFeedingProvider(t, aDay()...), req)

	require.Contains(t, content, "фильтр: правая грудь")
	require.Contains(t, content, "- кормлений: 2", "the both-sides feeding counts as a right-side one")
	require.Contains(t, content, "- грудь: 2 раза; правая: 2 раза, 12 мин (у 1 без длительности)")
	require.NotContains(t, content, "левая:")
	require.NotContains(t, content, "смесь")
	// Intervals are about any feeding, whatever the filter.
	require.Contains(t, content, "средний 2 ч 30 мин")
	require.Contains(t, content, "без учёта фильтра")
}

func TestFeedingProvider_FoodFilterAndFirstTimeAcrossDays(t *testing.T) {
	p := newFeedingProvider(t,
		feedingAt("2026-11-10 17:00", storage.Feeding{Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "кабачок", EatenG: fip(40), FirstTime: true}, {Food: "яблоко", EatenG: fip(30)}}}),
		feedingAt("2026-11-12 17:00", storage.Feeding{Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "Кабачок", EatenG: fip(60)}}}),
		feedingAt("2026-11-12 18:00", storage.Feeding{Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "груша", EatenG: fip(50)}}}),
	)
	req := day("2026-11-10", "2026-11-12")
	req.Food = "кабачок"
	content := collectFeedings(t, p, req)

	require.Contains(t, content, "- кормлений: 2")
	require.Contains(t, content, "- прикорм: 2 раза; кабачок: 2 раза, 100 г; впервые введены: кабачок (2026-11-10)", "case-insensitive, and only the filtered food is totalled")
	require.NotContains(t, content, "груша")
}

func TestFeedingProvider_DayBoundariesAreLocal(t *testing.T) {
	p := newFeedingProvider(t,
		feedingAt("2026-11-09 23:50", storage.Feeding{Type: storage.FeedingTypeWater, EatenMl: fip(10)}),
		feedingAt("2026-11-10 01:30", storage.Feeding{Type: storage.FeedingTypeWater, EatenMl: fip(20)}),
		feedingAt("2026-11-11 00:30", storage.Feeding{Type: storage.FeedingTypeWater, EatenMl: fip(40)}),
	)
	content := collectFeedings(t, p, day("2026-11-10", "2026-11-10"))
	require.Contains(t, content, "- кормлений: 1")
	require.Contains(t, content, "выпито 20 мл")
}

func TestFeedingProvider_GroupByDayAndWeek(t *testing.T) {
	p := newFeedingProvider(t,
		feedingAt("2026-11-08 10:00", storage.Feeding{Type: storage.FeedingTypeFormula, EatenMl: fip(100)}), // Sunday
		feedingAt("2026-11-09 10:00", storage.Feeding{Type: storage.FeedingTypeFormula, EatenMl: fip(120)}), // Monday
		feedingAt("2026-11-09 13:00", storage.Feeding{Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideLeft, LeftMinutes: fip(10)}),
		feedingAt("2026-11-11 10:00", storage.Feeding{Type: storage.FeedingTypeFormula}),
	)

	req := day("2026-11-08", "2026-11-11")
	req.GroupBy = "day"
	content := collectFeedings(t, p, req)
	require.Contains(t, content, "2026-11-08: кормлений 1, смесь 1 — 100 мл")
	require.Contains(t, content, "2026-11-09: кормлений 2, грудь 1 (левая 1 раз, 10 мин; правая 0 раз), смесь 1 — 120 мл")
	require.Contains(t, content, "2026-11-10: кормлений нет")
	require.Contains(t, content, "2026-11-11: кормлений 1, смесь 1 — 0 мл (1 без объёма)")

	req.GroupBy = "week"
	content = collectFeedings(t, p, req)
	require.Contains(t, content, "По неделям (пн–вс):")
	require.Contains(t, content, "2026-11-08 — 2026-11-08: кормлений 1", "the range starts on a Sunday: its week is clipped to the range")
	require.Contains(t, content, "2026-11-09 — 2026-11-11: кормлений 3")
}

func TestFeedingProvider_EmptyPeriodAndNoBreastNote(t *testing.T) {
	content := collectFeedings(t, newFeedingProvider(t), day("2026-11-10", "2026-11-10"))
	require.Contains(t, content, "- кормлений: 0")
	require.NotContains(t, content, "грудного молока", "the breast-volume note only appears when breast feedings are in the answer")
}

func TestFeedingProvider_RejectsBadRequests(t *testing.T) {
	p := newFeedingProvider(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		req  ask.KnowledgeRequest
		want string
	}{
		"missing to":             {ask.KnowledgeRequest{From: dateArg("2026-11-10", false)}, "both from and to are required"},
		"unknown type":           {ask.KnowledgeRequest{From: dateArg("2026-11-10", false), To: dateArg("2026-11-10", true), FeedingType: "juice"}, "unknown type"},
		"side both":              {ask.KnowledgeRequest{From: dateArg("2026-11-10", false), To: dateArg("2026-11-10", true), BreastSide: "both"}, "breastSide must be left or right"},
		"side with formula type": {ask.KnowledgeRequest{From: dateArg("2026-11-10", false), To: dateArg("2026-11-10", true), BreastSide: "left", FeedingType: "formula"}, "only applies to type breast"},
		"food with water type":   {ask.KnowledgeRequest{From: dateArg("2026-11-10", false), To: dateArg("2026-11-10", true), Food: "кабачок", FeedingType: "water"}, "only applies to type solids"},
		"bad groupBy":            {ask.KnowledgeRequest{From: dateArg("2026-11-10", false), To: dateArg("2026-11-10", true), GroupBy: "month"}, "unknown groupBy"},
		"day range too long":     {ask.KnowledgeRequest{From: dateArg("2026-01-01", false), To: dateArg("2026-12-31", true), GroupBy: "day"}, "at most 93 days"},
		"to before from":         {ask.KnowledgeRequest{From: dateArg("2026-11-11", false), To: dateArg("2026-11-10", true)}, "is before from"},
	} {
		tc.req.UserID = "kid"
		_, err := p.Collect(ctx, tc.req)
		require.ErrorContains(t, err, tc.want, name)
	}
}

func TestFeedingProvider_RussianPlurals(t *testing.T) {
	var feedings []storage.Feeding
	for i := 0; i < 5; i++ {
		feedings = append(feedings, feedingAt(fmt.Sprintf("2026-11-10 %02d:00", 6+i), storage.Feeding{Type: storage.FeedingTypeWater, EatenMl: fip(10)}))
	}
	content := collectFeedings(t, newFeedingProvider(t, feedings...), day("2026-11-10", "2026-11-10"))
	require.Contains(t, content, "- вода: 5 раз; выпито 50 мл")
}
