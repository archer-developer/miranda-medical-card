package ask

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// Caps on a broken-down sleep answer, same as feedings.
const (
	maxSleepDays  = 93
	maxSleepWeeks = 53
)

var sleepTypeLabels = map[string]string{
	storage.SleepTypeNap:   "дневной сон",
	storage.SleepTypeNight: "ночной сон",
}

var sleepPlaceLabels = map[string]string{
	"crib": "кроватка", "arms": "на руках", "stroller": "коляска", "parents_bed": "кровать родителей", "other": "другое",
}

// SleepProvider answers counting questions about a baby's sleep journal
// (docs/adr/013-diaper-and-sleep-journals.md §4.3): "сколько спал за ночь",
// "какие окна бодрствования", "сколько раз просыпался". All arithmetic is
// Go; the model quotes the summary.
//
// The rules the summary keeps:
//   - minutes are split by local day: a sleep across midnight counts its
//     minutes to each day it covers, so per-day minutes add up to the
//     total; the number of sleeps is counted by the day it began, so those
//     add up too. A day that only holds the tail of a sleep from the day
//     before says so.
//   - a sleep with no end (still open, or a wake-up nobody logged) is
//     counted and named as left out of every sum, never given a length —
//     including one that began before the period, since "он ещё спит?"
//     at 00:40 is about last night's sleep.
//   - average and longest are both over whole sleeps that began in the
//     period, so the average can never exceed the longest.
//
// Reads From/To (required), Type and GroupBy ("total", "day", "week").
type SleepProvider struct {
	repo      storage.SleepRepository
	locations map[string]*time.Location
	now       func() time.Time
}

// NewSleepProvider builds a provider; locations is
// config.UserLocations(cfg.Users), nil falls back to UTC.
func NewSleepProvider(repo storage.SleepRepository, locations map[string]*time.Location) *SleepProvider {
	return &SleepProvider{repo: repo, locations: locations, now: time.Now}
}

// WithClock replaces the clock used to say how long an open sleep has been
// going; tests only.
func (p *SleepProvider) WithClock(now func() time.Time) *SleepProvider {
	p.now = now
	return p
}

func (p *SleepProvider) Metadata() ProviderMetadata {
	return ProviderMetadata{
		Name: "sleep",
		Description: "Журнал сна ребёнка: готовые подсчёты за период — сколько раз и сколько времени спал днём и " +
			"ночью, средняя и самая длинная продолжительность сна, число ночных пробуждений, окна бодрствования " +
			"между снами, когда последний раз проснулся, не идёт ли сон сейчас. Используйте для вопросов «сколько " +
			"спал», «как спал ночью», «какое окно бодрствования», «когда проснулся» — и берите числа из ответа как " +
			"есть, не пересчитывая.",
	}
}

// closedSleep is a sleep with a known end, as a [start, end) interval.
type closedSleep struct {
	storage.Sleep
	end time.Time
}

// minutesIn is how many whole minutes of s fall inside [from, to).
func (s closedSleep) minutesIn(from, to time.Time) int {
	start, end := s.StartedAt, s.end
	if start.Before(from) {
		start = from
	}
	if end.After(to) {
		end = to
	}
	if !end.After(start) {
		return 0
	}
	return int(end.Sub(start) / time.Minute)
}

func (p *SleepProvider) Collect(ctx context.Context, req KnowledgeRequest) ([]KnowledgeChunk, error) {
	if req.From == nil || req.To == nil {
		return nil, fmt.Errorf("ask: sleep provider: both from and to are required")
	}
	sleepType := req.Type
	if sleepType != "" && sleepTypeLabels[sleepType] == "" {
		return nil, fmt.Errorf("ask: sleep provider: unknown type %q (want nap or night)", sleepType)
	}

	loc := userLocationIn(p.locations, req.UserID)
	firstDay, lastDay := localDay(*req.From, loc), localDay(*req.To, loc)
	if lastDay.Before(firstDay) {
		return nil, fmt.Errorf("ask: sleep provider: to (%s) is before from (%s)", lastDay.Format(toolDateLayout), firstDay.Format(toolDateLayout))
	}
	days := int(lastDay.Sub(firstDay).Hours()/24+0.5) + 1
	groupBy := req.GroupBy
	if groupBy == "" {
		groupBy = "total"
	}
	switch {
	case groupBy != "total" && groupBy != "day" && groupBy != "week":
		return nil, fmt.Errorf("ask: sleep provider: unknown groupBy %q (want total, day or week)", groupBy)
	case groupBy == "day" && days > maxSleepDays:
		return nil, fmt.Errorf("ask: sleep provider: groupBy=day supports at most %d days, got %d — narrow the range or use week/total", maxSleepDays, days)
	case groupBy == "week" && days > maxSleepWeeks*7:
		return nil, fmt.Errorf("ask: sleep provider: groupBy=week supports at most %d weeks — narrow the range or use total", maxSleepWeeks)
	}

	periodEnd := lastDay.AddDate(0, 0, 1)
	// Look back by the longest possible sleep: one that began before the
	// period but ended inside it still has minutes in it.
	lookback := firstDay.Add(-pipeline.MaxSleepDuration)
	last := periodEnd.Add(-time.Second)
	all, err := p.repo.ListByUser(ctx, req.UserID, storage.DateRange{From: &lookback, To: &last})
	if err != nil {
		return nil, fmt.Errorf("ask: sleep provider: %w", err)
	}

	// closed: every sleep with a known end overlapping the period; open:
	// every sleep with no end found by the query, including one begun up
	// to MaxSleepDuration before the period. timeline is both, in start
	// order — the awake windows run over it whatever the filter.
	var closed []closedSleep
	var open, timeline []storage.Sleep
	for _, s := range all {
		switch {
		case s.EndedAt == nil:
			open = append(open, s)
			timeline = append(timeline, s)
		case s.EndedAt.After(firstDay):
			closed = append(closed, closedSleep{Sleep: s, end: *s.EndedAt})
			timeline = append(timeline, s)
		}
	}
	var matched []closedSleep
	for _, s := range closed {
		if sleepType == "" || s.Type == sleepType {
			matched = append(matched, s)
		}
	}
	var matchedOpen []storage.Sleep
	for _, s := range open {
		if sleepType == "" || s.Type == sleepType {
			matchedOpen = append(matchedOpen, s)
		}
	}

	period := firstDay.Format(toolDateLayout)
	if days > 1 {
		period += " — " + lastDay.Format(toolDateLayout)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Сон за %s (%s), по записям пользователя", period, loc.String())
	if sleepType != "" {
		fmt.Fprintf(&b, "; фильтр: %s", sleepTypeLabels[sleepType])
	}
	b.WriteString(":")
	p.writeSleepSummary(&b, matched, matchedOpen, open, timeline, sleepType, firstDay, periodEnd, loc, days > 1)

	if groupBy != "total" {
		if groupBy == "day" {
			b.WriteString("\nПо дням:")
		} else {
			b.WriteString("\nПо неделям (пн–вс):")
		}
		for start := firstDay; !start.After(lastDay); {
			next := start.AddDate(0, 0, 1)
			label := start.Format(toolDateLayout)
			if groupBy == "week" {
				next = weekStart(start).AddDate(0, 0, 7)
				if next.After(periodEnd) {
					next = periodEnd
				}
				label += " — " + next.AddDate(0, 0, -1).Format(toolDateLayout)
			}
			fmt.Fprintf(&b, "\n%s: %s", label, sleepGroupLine(matched, matchedOpen, start, next, sleepType))
			start = next
		}
	}
	return []KnowledgeChunk{{Source: "sleep", Title: "Сон", Confidence: 0.90, Content: b.String()}}, nil
}

// sleepTally is one type's figures over a window.
type sleepTally struct {
	count   int // sleeps that began inside the window
	minutes int // minutes inside the window, including sleeps begun earlier
	carried int // of minutes, those from sleeps that began before the window
	// wholeMinutes sums the full length of the sleeps counted in count,
	// including any part past the window end — the base for the average.
	wholeMinutes int
	longest      closedSleep
	// longestMin is the longest whole sleep among those that began inside.
	longestMin int
	wakeups    int
	withWakeup int
}

func tally(sleeps []closedSleep, sleepType string, from, to time.Time) sleepTally {
	var t sleepTally
	for _, s := range sleeps {
		if s.Type != sleepType {
			continue
		}
		m := s.minutesIn(from, to)
		if m == 0 {
			continue
		}
		t.minutes += m
		if s.StartedAt.Before(from) {
			t.carried += m
			continue
		}
		t.count++
		whole := int(s.end.Sub(s.StartedAt) / time.Minute)
		t.wholeMinutes += whole
		if whole > t.longestMin {
			t.longestMin, t.longest = whole, s
		}
		if s.Wakeups != nil {
			t.wakeups += *s.Wakeups
			t.withWakeup++
		}
	}
	return t
}

func minutesString(m int) string { return formatGap(time.Duration(m) * time.Minute) }

// writeSleepSummary appends the whole-period block. open is the filtered
// sleeps with no end; allOpen and timeline ignore the filter, because
// awake windows and "fell asleep again" are about the baby, not the type.
func (p *SleepProvider) writeSleepSummary(b *strings.Builder, matched []closedSleep, open, allOpen, timeline []storage.Sleep, sleepType string, from, to time.Time, loc *time.Location, multiDay bool) {
	stamp := func(t time.Time) string {
		// Anything outside the period's single day carries its date, or
		// "уснул 21:30" would read as today's 21:30.
		if multiDay || t.Before(from) || !t.Before(to) {
			return t.In(loc).Format("2006-01-02 15:04")
		}
		return t.In(loc).Format("15:04")
	}
	types := storage.SleepTypes
	if sleepType != "" {
		types = []string{sleepType}
	}
	tallies := map[string]sleepTally{}
	totalCount, totalMinutes := 0, 0
	for _, t := range types {
		tallies[t] = tally(matched, t, from, to)
		totalCount += tallies[t].count
		totalMinutes += tallies[t].minutes
	}
	fmt.Fprintf(b, "\n- снов с известным временем пробуждения: %d", totalCount)
	if totalCount == 0 && totalMinutes == 0 && len(open) == 0 {
		return
	}
	if len(types) > 1 {
		fmt.Fprintf(b, "; всего сна: %s", minutesString(totalMinutes))
	}
	for _, t := range types {
		ty := tallies[t]
		line := fmt.Sprintf("\n- %s: %s", sleepTypeLabels[t], times(ty.count))
		if ty.count > 0 || ty.minutes > 0 {
			line += "; всего " + minutesString(ty.minutes)
		}
		if ty.count > 0 {
			line += fmt.Sprintf("; средний %s; самый длинный %s (%s)",
				minutesString(ty.wholeMinutes/ty.count), minutesString(ty.longestMin), stamp(ty.longest.StartedAt))
		}
		if ty.carried > 0 {
			line += fmt.Sprintf("; в том числе %s — окончание сна, начавшегося до периода (в число снов не входит)", minutesString(ty.carried))
		}
		if t == storage.SleepTypeNight && ty.count > 0 {
			switch {
			case ty.withWakeup == 0:
				line += "; число пробуждений не указано"
			default:
				line += fmt.Sprintf("; ночных пробуждений: %d (в %s с указанием", ty.wakeups, inEntries(ty.withWakeup))
				if ty.withWakeup < ty.count {
					line += fmt.Sprintf("; %d без указания в сумму не вошли", ty.count-ty.withWakeup)
				}
				line += ")"
			}
		}
		b.WriteString(line)
	}
	if places := sleepPlaces(matched, from, to); places != "" {
		fmt.Fprintf(b, "\n- где спал: %s", places)
	}

	// Awake windows: the gap between one sleep's end and the next one's
	// start, over every sleep of the period — a window is about the baby,
	// not about the filtered type. A sleep with no end still counts as
	// the next falling asleep (the window before it is known), but no
	// window starts after it: when the baby woke is unknown.
	var windows []time.Duration
	var maxGap time.Duration
	var maxFrom, maxTo time.Time
	for i := 1; i < len(timeline); i++ {
		prev, next := timeline[i-1], timeline[i]
		if prev.EndedAt == nil || next.StartedAt.Before(from) || !next.StartedAt.Before(to) {
			continue
		}
		if gap := next.StartedAt.Sub(*prev.EndedAt); gap > 0 {
			windows = append(windows, gap)
			if gap > maxGap {
				maxGap, maxFrom, maxTo = gap, *prev.EndedAt, next.StartedAt
			}
		}
	}
	if len(windows) > 0 {
		var sum time.Duration
		for _, w := range windows {
			sum += w
		}
		fmt.Fprintf(b, "\n- окна бодрствования (от пробуждения до следующего засыпания): %d, среднее %s, максимальное %s (%s → %s)",
			len(windows), formatGap(sum/time.Duration(len(windows))), formatGap(maxGap), stamp(maxFrom), stamp(maxTo))
		if sleepType != "" {
			b.WriteString(" — по всем снам периода, без учёта фильтра")
		}
	}
	// The last wake-up inside the period; a sleep that runs past the
	// period's end did not wake the baby in it.
	var lastWake *time.Time
	for _, s := range matched {
		if s.end.Before(to) && (lastWake == nil || s.end.After(*lastWake)) {
			end := s.end
			lastWake = &end
		}
	}
	if lastWake != nil {
		line := fmt.Sprintf("\n- последнее пробуждение: %s", stamp(*lastWake))
		// Without this, "когда проснулся?" gets 13:00 while he has been
		// asleep again since 15:00.
		for _, s := range allOpen {
			if !s.StartedAt.Before(*lastWake) {
				line += fmt.Sprintf("; после него снова уснул %s (время пробуждения не записано)", stamp(s.StartedAt))
				break
			}
		}
		b.WriteString(line)
	}
	for _, s := range open {
		if s.StartedAt.Before(from) {
			fmt.Fprintf(b, "\n- сон без времени пробуждения, начавшийся до периода: %s, уснул %s", sleepTypeLabels[s.Type], stamp(s.StartedAt))
			if age := p.now().Sub(s.StartedAt); age >= 0 && age <= pipeline.MaxSleepDuration {
				fmt.Fprintf(b, " — возможно, спит сейчас (идёт уже %s)", formatGap(age))
			}
			b.WriteString("; в суммы не вошёл")
			continue
		}
		if age := p.now().Sub(s.StartedAt); age >= 0 && age <= pipeline.MaxSleepDuration {
			fmt.Fprintf(b, "\n- сон без времени пробуждения: %s, уснул %s — возможно, спит сейчас (идёт уже %s); в суммы не вошёл",
				sleepTypeLabels[s.Type], stamp(s.StartedAt), formatGap(age))
		} else {
			fmt.Fprintf(b, "\n- сон без времени пробуждения: %s, уснул %s — время пробуждения не записано; в суммы не вошёл",
				sleepTypeLabels[s.Type], stamp(s.StartedAt))
		}
	}
}

// sleepPlaces renders where the baby slept, counting each sleep that began
// in the window once; sleeps with no place stated are named.
func sleepPlaces(sleeps []closedSleep, from, to time.Time) string {
	counts, noPlace := map[string]int{}, 0
	for _, s := range sleeps {
		if s.StartedAt.Before(from) || !s.StartedAt.Before(to) {
			continue
		}
		if s.Place == "" {
			noPlace++
		} else {
			counts[s.Place]++
		}
	}
	line := countLabels(counts, storage.SleepPlaces, sleepPlaceLabels)
	if line == "" {
		return ""
	}
	if noPlace > 0 {
		line += fmt.Sprintf(" (у %d не указано)", noPlace)
	}
	return line
}

// sleepGroupLine is one groupBy row for [from, to).
func sleepGroupLine(matched []closedSleep, open []storage.Sleep, from, to time.Time, sleepType string) string {
	types := storage.SleepTypes
	if sleepType != "" {
		types = []string{sleepType}
	}
	var parts []string
	total := 0
	for _, t := range types {
		ty := tally(matched, t, from, to)
		total += ty.minutes
		switch {
		case ty.count == 0 && ty.minutes == 0:
		case ty.count == 0:
			parts = append(parts, fmt.Sprintf("%s 0 снов, %s (окончание сна, начавшегося накануне)", sleepTypeLabels[t], minutesString(ty.minutes)))
		default:
			part := fmt.Sprintf("%s %d, %s", sleepTypeLabels[t], ty.count, minutesString(ty.minutes))
			if ty.carried > 0 {
				part += fmt.Sprintf(" (в том числе %s — окончание сна, начавшегося накануне)", minutesString(ty.carried))
			}
			if t == storage.SleepTypeNight && ty.withWakeup > 0 {
				part += fmt.Sprintf(", пробуждений %d", ty.wakeups)
			}
			parts = append(parts, part)
		}
	}
	openHere := 0
	for _, s := range open {
		if !s.StartedAt.Before(from) && s.StartedAt.Before(to) {
			openHere++
		}
	}
	if len(parts) == 0 && openHere == 0 {
		return "снов нет"
	}
	line := ""
	if len(types) > 1 && len(parts) > 0 {
		line = "всего " + minutesString(total) + ": "
	}
	line += strings.Join(parts, "; ")
	if openHere > 0 {
		if line != "" {
			line += "; "
		}
		line += fmt.Sprintf("без времени пробуждения %d (в суммы не вошли)", openHere)
	}
	return line
}
