package ask_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/ask"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func minskTime(at string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", at, minsk)
	if err != nil {
		panic(err)
	}
	return t
}

// sleepFrom builds a sleep from local Minsk times; end "" leaves it open.
func sleepFrom(sleepType, start, end string) storage.Sleep {
	s := storage.Sleep{UserID: "kid", Type: sleepType, StartedAt: minskTime(start)}
	if end != "" {
		e := minskTime(end)
		s.EndedAt = &e
	}
	return s
}

// newSleepProvider's clock is 2026-11-11 11:15 Minsk.
func newSleepProvider(t *testing.T, sleeps ...storage.Sleep) *ask.SleepProvider {
	t.Helper()
	repo := storage.NewSleepRepository(newTestStore(t))
	for _, s := range sleeps {
		_, err := repo.Add(context.Background(), s)
		require.NoError(t, err)
	}
	return ask.NewSleepProvider(repo, map[string]*time.Location{"kid": minsk}).
		WithClock(func() time.Time { return minskTime("2026-11-11 11:15") })
}

func collectSleep(t *testing.T, p *ask.SleepProvider, req ask.KnowledgeRequest) string {
	t.Helper()
	req.UserID = "kid"
	chunks, err := p.Collect(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	return chunks[0].Content
}

// twoNights: a night sleep that began the evening before the period (so it
// crosses into it), two naps, a second night across midnight, and a nap
// that was never closed.
func twoNights() []storage.Sleep {
	night1 := sleepFrom("night", "2026-11-09 21:00", "2026-11-10 06:30")
	two := 2
	night1.Wakeups, night1.Place = &two, "crib"
	nap1 := sleepFrom("nap", "2026-11-10 09:00", "2026-11-10 10:00")
	nap1.Place = "stroller"
	return []storage.Sleep{
		night1, nap1,
		sleepFrom("nap", "2026-11-10 13:00", "2026-11-10 14:30"),
		sleepFrom("night", "2026-11-10 20:30", "2026-11-11 06:00"),
		sleepFrom("nap", "2026-11-11 10:00", ""),
	}
}

func TestSleepProvider_SummarySplitsAtMidnightAndLeavesOpenOut(t *testing.T) {
	content := collectSleep(t, newSleepProvider(t, twoNights()...), day("2026-11-10", "2026-11-11"))

	require.Contains(t, content, "Сон за 2026-11-10 — 2026-11-11 (Europe/Minsk)")
	require.Contains(t, content, "- снов с известным временем пробуждения: 3; всего сна: 18 ч 30 мин")
	require.Contains(t, content, "- дневной сон: 2 раза; всего 2 ч 30 мин; средний 1 ч 15 мин; самый длинный 1 ч 30 мин (2026-11-10 13:00)")
	// The 21:00 night began before the period: only its 6 h 30 min inside
	// count, and it is not one of the period's sleeps. 6:30 + 9:30 = 16 h.
	require.Contains(t, content, "- ночной сон: 1 раз; всего 16 ч; средний 9 ч 30 мин; самый длинный 9 ч 30 мин (2026-11-10 20:30); в том числе 6 ч 30 мин — окончание сна, начавшегося до периода (в число снов не входит); число пробуждений не указано")
	// Awake windows 06:30→09:00, 10:00→13:00, 14:30→20:30 = 2.5 + 3 + 6 h.
	require.Contains(t, content, "окна бодрствования (от пробуждения до следующего засыпания): 4, среднее 3 ч 53 мин, максимальное 6 ч (2026-11-10 14:30 → 2026-11-10 20:30)",
		"the window before the open 10:00 sleep is known (06:00 → 10:00) and counts")
	require.Contains(t, content, "последнее пробуждение: 2026-11-11 06:00; после него снова уснул 2026-11-11 10:00 (время пробуждения не записано)")
	require.Contains(t, content, "где спал: коляска ×1 (у 2 не указано)")
	require.Contains(t, content, "уснул 2026-11-11 10:00 — возможно, спит сейчас (идёт уже 1 ч 15 мин); в суммы не вошёл")
}

func TestSleepProvider_GroupByDayMinutesAddUpToTheTotal(t *testing.T) {
	req := day("2026-11-10", "2026-11-11")
	req.GroupBy = "day"
	content := collectSleep(t, newSleepProvider(t, twoNights()...), req)

	// 12 h 30 + 6 h = the 18 h 30 total; the night is counted once, on the
	// day it began.
	require.Contains(t, content, "2026-11-10: всего 12 ч 30 мин: дневной сон 2, 2 ч 30 мин; ночной сон 1, 10 ч (в том числе 6 ч 30 мин — окончание сна, начавшегося накануне)")
	require.Contains(t, content, "2026-11-11: всего 6 ч: ночной сон 0 снов, 6 ч (окончание сна, начавшегося накануне); без времени пробуждения 1 (в суммы не вошли)")
}

func TestSleepProvider_TypeFilterKeepsWindowsUnfiltered(t *testing.T) {
	req := day("2026-11-10", "2026-11-11")
	req.Type = "night"
	content := collectSleep(t, newSleepProvider(t, twoNights()...), req)

	require.Contains(t, content, "фильтр: ночной сон")
	require.Contains(t, content, "- снов с известным временем пробуждения: 1")
	require.NotContains(t, content, "дневной сон:")
	require.Contains(t, content, "по всем снам периода, без учёта фильтра")
}

func TestSleepProvider_WakeupsSummedWithMissingNamed(t *testing.T) {
	one, three := 1, 3
	a := sleepFrom("night", "2026-11-10 21:00", "2026-11-11 05:00")
	a.Wakeups = &one
	b := sleepFrom("night", "2026-11-11 21:00", "2026-11-12 05:00")
	b.Wakeups = &three
	c := sleepFrom("night", "2026-11-12 21:00", "2026-11-13 05:00")
	content := collectSleep(t, newSleepProvider(t, a, b, c), day("2026-11-10", "2026-11-12"))

	require.Contains(t, content, "ночных пробуждений: 4 (в 2 записях с указанием; 1 без указания в сумму не вошли)")
	// 0 stated wakeups is a real answer, unlike an empty field.
}

func TestSleepProvider_StaleOpenSleepHasNoGuessedDuration(t *testing.T) {
	content := collectSleep(t, newSleepProvider(t, sleepFrom("nap", "2026-11-10 09:00", "")), day("2026-11-10", "2026-11-11"))

	require.Contains(t, content, "время пробуждения не записано; в суммы не вошёл")
	require.NotContains(t, content, "спит сейчас")
}

func TestSleepProvider_NoSleepsInPeriod(t *testing.T) {
	content := collectSleep(t, newSleepProvider(t), day("2026-11-10", "2026-11-10"))
	require.Contains(t, content, "- снов с известным временем пробуждения: 0")
}

func TestSleepProvider_Errors(t *testing.T) {
	p := newSleepProvider(t)
	for name, mutate := range map[string]func(*ask.KnowledgeRequest){
		"no to":           func(r *ask.KnowledgeRequest) { r.To = nil },
		"unknown type":    func(r *ask.KnowledgeRequest) { r.Type = "doze" },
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

// A sleep that runs past the period's end: the total counts only the
// minutes inside, but the average and the longest are both whole-sleep, so
// the average can't come out smaller than the only sleep's length — and
// waking up after the period isn't its last wake-up.
func TestSleepProvider_SleepPastPeriodEndAverageIsWhole(t *testing.T) {
	content := collectSleep(t, newSleepProvider(t,
		sleepFrom("nap", "2026-11-10 13:00", "2026-11-10 14:00"),
		sleepFrom("night", "2026-11-10 21:00", "2026-11-11 06:00"),
	), day("2026-11-10", "2026-11-10"))

	require.Contains(t, content, "- ночной сон: 1 раз; всего 3 ч; средний 9 ч; самый длинный 9 ч (21:00)")
	require.Contains(t, content, "последнее пробуждение: 14:00")
	require.NotContains(t, content, "06:00")
}

// "он ещё спит?" at 00:40 is about a sleep from last evening.
func TestSleepProvider_OpenSleepFromBeforeThePeriodIsShown(t *testing.T) {
	p := newSleepProvider(t, sleepFrom("night", "2026-11-10 21:30", "")).
		WithClock(func() time.Time { return minskTime("2026-11-11 00:40") })
	content := collectSleep(t, p, day("2026-11-11", "2026-11-11"))

	require.Contains(t, content, "сон без времени пробуждения, начавшийся до периода: ночной сон, уснул 2026-11-10 21:30 — возможно, спит сейчас (идёт уже 3 ч 10 мин); в суммы не вошёл")
}

// No awake window may run across a sleep with no end.
func TestSleepProvider_WindowsStopAtAnOpenSleep(t *testing.T) {
	content := collectSleep(t, newSleepProvider(t,
		sleepFrom("nap", "2026-11-10 10:00", "2026-11-10 11:00"),
		sleepFrom("nap", "2026-11-10 12:00", ""),
		sleepFrom("nap", "2026-11-10 15:00", "2026-11-10 16:00"),
	), day("2026-11-10", "2026-11-10"))

	require.Contains(t, content, "окна бодрствования (от пробуждения до следующего засыпания): 1, среднее 1 ч, максимальное 1 ч (11:00 → 12:00)")
}
