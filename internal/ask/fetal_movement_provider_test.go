package ask_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/ask"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// minsk is the fixture timezone — UTC+3 with no DST, so every expected
// local time below is simply UTC+3.
var minsk = mustLoadLocation("Europe/Minsk")

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// dateArg is what decodeKnowledgeRequest produces for a model-supplied
// date: From is UTC midnight, To is UTC end-of-day of the same date.
func dateArg(s string, endOfDay bool) *time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	if endOfDay {
		t = t.Add(24*time.Hour - time.Nanosecond)
	}
	return &t
}

type fetalFixture struct {
	at     string // local Minsk time, "2006-01-02 15:04"
	count  *int
	window *int
	note   string
}

func intp(v int) *int { return &v }

func newFetalMovementProvider(t *testing.T, entries ...fetalFixture) *ask.FetalMovementProvider {
	t.Helper()
	repo := storage.NewFetalMovementRepository(newTestStore(t))
	for _, e := range entries {
		at, err := time.ParseInLocation("2006-01-02 15:04", e.at, minsk)
		require.NoError(t, err)
		_, err = repo.Add(context.Background(), storage.FetalMovement{
			UserID: "anna", OccurredAt: at, Count: e.count, WindowMinutes: e.window, Note: e.note,
		})
		require.NoError(t, err)
	}
	return ask.NewFetalMovementProvider(repo, map[string]*time.Location{"anna": minsk})
}

func collectFetal(t *testing.T, p *ask.FetalMovementProvider, from, to, groupBy string) string {
	t.Helper()
	chunks, err := p.Collect(context.Background(), ask.KnowledgeRequest{
		UserID: "anna", From: dateArg(from, false), To: dateArg(to, true), GroupBy: groupBy,
	})
	require.NoError(t, err)
	require.Len(t, chunks, 1, "the whole summary is one chunk, so the per-call chunk cap can never cut a breakdown short")
	return chunks[0].Content
}

// TestFetalMovementProvider_DayBoundariesAreLocal is the reason this
// provider re-anchors dates instead of using decodeKnowledgeRequest's UTC
// range directly: 01:30 Minsk on the 25th is 22:30 UTC on the 24th, and
// 00:30 Minsk on the 26th is 21:30 UTC on the 25th — a UTC day would get
// both wrong.
func TestFetalMovementProvider_DayBoundariesAreLocal(t *testing.T) {
	p := newFetalMovementProvider(t,
		fetalFixture{at: "2026-09-24 23:50"},
		fetalFixture{at: "2026-09-25 01:30"},
		fetalFixture{at: "2026-09-25 23:59"},
		fetalFixture{at: "2026-09-26 00:30"},
	)
	content := collectFetal(t, p, "2026-09-25", "2026-09-25", "")
	require.Contains(t, content, "записей (эпизодов замеченных шевелений): 2")
	require.Contains(t, content, "первая запись: 01:30; последняя запись: 23:59")
	require.Contains(t, content, "Europe/Minsk")
}

func TestFetalMovementProvider_StatedCountsSumOnlyEntriesThatHaveThem(t *testing.T) {
	p := newFetalMovementProvider(t,
		fetalFixture{at: "2026-09-25 09:00", count: intp(10), window: intp(95)},
		fetalFixture{at: "2026-09-25 12:00"},
		fetalFixture{at: "2026-09-25 15:00", count: intp(3)},
		fetalFixture{at: "2026-09-25 18:00", window: intp(20), note: "интенсивные"},
	)
	content := collectFetal(t, p, "2026-09-25", "2026-09-25", "total")
	require.Contains(t, content, "записей (эпизодов замеченных шевелений): 4")
	require.Contains(t, content, "названо шевелений: 13 (в 2 записях из 4; записи без числа в эту сумму не входят)")
	require.Contains(t, content, "окна подсчёта: 10 за 95 мин в 09:00; активность 20 мин в 18:00")
	require.Contains(t, content, "пометки: интенсивные ×1")
}

// TestFetalMovementProvider_NoStatedCountsOmitsTheLine guards against
// "названо шевелений: 0" — which reads as "zero movements", not "nobody
// counted" — when every entry is a bare noticed episode.
func TestFetalMovementProvider_NoStatedCountsOmitsTheLine(t *testing.T) {
	p := newFetalMovementProvider(t,
		fetalFixture{at: "2026-09-25 09:00"},
		fetalFixture{at: "2026-09-25 10:00"},
	)
	content := collectFetal(t, p, "2026-09-25", "2026-09-25", "")
	require.NotContains(t, content, "названо шевелений")
	require.NotContains(t, content, "окна подсчёта")
}

func TestFetalMovementProvider_LongestGap(t *testing.T) {
	p := newFetalMovementProvider(t,
		fetalFixture{at: "2026-09-25 08:00"},
		fetalFixture{at: "2026-09-25 09:15"},
		fetalFixture{at: "2026-09-25 15:55"},
		fetalFixture{at: "2026-09-25 16:00"},
	)
	content := collectFetal(t, p, "2026-09-25", "2026-09-25", "")
	require.Contains(t, content, "самый долгий перерыв между записями: 6 ч 40 мин (09:15 → 15:55)")
	require.Contains(t, content, "отсутствие записи не означает, что шевелений не было")
}

func TestFetalMovementProvider_MultiDayStampsCarryDates(t *testing.T) {
	p := newFetalMovementProvider(t,
		fetalFixture{at: "2026-09-25 22:00"},
		fetalFixture{at: "2026-09-26 07:00"},
	)
	content := collectFetal(t, p, "2026-09-25", "2026-09-26", "")
	require.Contains(t, content, "за 2026-09-25 — 2026-09-26")
	require.Contains(t, content, "самый долгий перерыв между записями: 9 ч (2026-09-25 22:00 → 2026-09-26 07:00)")
}

func TestFetalMovementProvider_GroupByDayListsEmptyDaysToo(t *testing.T) {
	p := newFetalMovementProvider(t,
		fetalFixture{at: "2026-09-25 09:00"},
		fetalFixture{at: "2026-09-25 11:30", count: intp(10)},
		fetalFixture{at: "2026-09-27 12:00"},
	)
	content := collectFetal(t, p, "2026-09-25", "2026-09-27", "day")
	require.Contains(t, content, "записей (эпизодов замеченных шевелений): 3")
	require.Contains(t, content, "2026-09-25: записей 2, названо шевелений 10 (в 1 записях), макс. перерыв 2 ч 30 мин (09:00 → 11:30), первая 09:00, последняя 11:30")
	require.Contains(t, content, "2026-09-26: записей нет")
	require.Contains(t, content, "2026-09-27: записей 1, первая 12:00, последняя 12:00")
}

func TestFetalMovementProvider_EmptyPeriod(t *testing.T) {
	p := newFetalMovementProvider(t)
	content := collectFetal(t, p, "2026-09-25", "2026-09-25", "")
	require.Contains(t, content, "записей нет")
}

func TestFetalMovementProvider_RejectsBadRequests(t *testing.T) {
	p := newFetalMovementProvider(t)
	ctx := context.Background()

	_, err := p.Collect(ctx, ask.KnowledgeRequest{UserID: "anna", From: dateArg("2026-09-25", false)})
	require.ErrorContains(t, err, "both from and to are required")

	_, err = p.Collect(ctx, ask.KnowledgeRequest{UserID: "anna", From: dateArg("2026-09-26", false), To: dateArg("2026-09-25", true)})
	require.ErrorContains(t, err, "is before from")

	_, err = p.Collect(ctx, ask.KnowledgeRequest{UserID: "anna", From: dateArg("2026-09-25", false), To: dateArg("2026-09-25", true), GroupBy: "week"})
	require.ErrorContains(t, err, "unknown groupBy")

	_, err = p.Collect(ctx, ask.KnowledgeRequest{UserID: "anna", From: dateArg("2026-01-01", false), To: dateArg("2026-12-31", true), GroupBy: "day"})
	require.ErrorContains(t, err, "at most 93 days")
}

func TestFetalMovementProvider_OtherUsersEntriesAreInvisible(t *testing.T) {
	repo := storage.NewFetalMovementRepository(newTestStore(t))
	at := time.Date(2026, 9, 25, 9, 0, 0, 0, minsk)
	_, err := repo.Add(context.Background(), storage.FetalMovement{UserID: "someone_else", OccurredAt: at})
	require.NoError(t, err)
	p := ask.NewFetalMovementProvider(repo, map[string]*time.Location{"anna": minsk})

	content := collectFetal(t, p, "2026-09-25", "2026-09-25", "")
	require.Contains(t, content, "записей нет")
}
