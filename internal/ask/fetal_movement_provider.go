package ask

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// maxFetalMovementDays bounds groupBy=day so one call can't turn a
// year-long range into a 365-line chunk; the model is told to narrow the
// range instead (the whole-period total needs no such cap).
const maxFetalMovementDays = 93

// FetalMovementProvider answers counting questions about the fetal-movement
// journal (docs/adr/011-journals.md §7): "сколько шевелений сегодня", "какой
// самый долгий перерыв за сутки". The arithmetic happens here, in Go, and
// the model only receives finished totals — never raw rows to add up
// itself, which is exactly what went wrong when these entries lived in
// timeline_events and Miranda counted medical.timeline rows (see the ADR's
// §1.2).
//
// Reads KnowledgeRequest.From/To (both required) and GroupBy ("total" or
// "day"). From/To arrive from decodeKnowledgeRequest as UTC calendar
// dates; this provider re-anchors those same calendar dates to the
// subject's local timezone, since "сегодня" means the user's local day —
// an entry at 01:30 Minsk time belongs to that local date, not to the
// previous UTC one.
type FetalMovementProvider struct {
	repo      storage.FetalMovementRepository
	locations map[string]*time.Location // userID → local timezone; nil or absent → UTC
}

// NewFetalMovementProvider builds a provider. locations is
// config.UserLocations(cfg.Users); nil falls back to UTC for every user.
func NewFetalMovementProvider(repo storage.FetalMovementRepository, locations map[string]*time.Location) *FetalMovementProvider {
	return &FetalMovementProvider{repo: repo, locations: locations}
}

func (p *FetalMovementProvider) userLocation(userID string) *time.Location {
	if loc, ok := p.locations[userID]; ok && loc != nil {
		return loc
	}
	return time.UTC
}

func (p *FetalMovementProvider) Metadata() ProviderMetadata {
	return ProviderMetadata{
		Name: "fetal_movements",
		Description: "Журнал шевелений плода, который ведёт сама беременная: готовые подсчёты за период — " +
			"число записей (эпизодов замеченных шевелений), названные числа шевелений, окна подсчёта " +
			"(«10 за 2 часа»), самый долгий перерыв между записями, первая и последняя запись. Используйте для " +
			"любых вопросов «сколько шевелений», «как часто», «когда последний раз», «какой был перерыв» — и " +
			"берите числа из ответа как есть, не пересчитывая. Шевеления не хранятся в timeline и " +
			"self_reported_events.",
	}
}

func (p *FetalMovementProvider) Collect(ctx context.Context, req KnowledgeRequest) ([]KnowledgeChunk, error) {
	if req.From == nil || req.To == nil {
		return nil, fmt.Errorf("ask: fetal movement provider: both from and to are required")
	}
	loc := p.userLocation(req.UserID)
	firstDay := localDay(*req.From, loc)
	lastDay := localDay(*req.To, loc)
	if lastDay.Before(firstDay) {
		return nil, fmt.Errorf("ask: fetal movement provider: to (%s) is before from (%s)", lastDay.Format(toolDateLayout), firstDay.Format(toolDateLayout))
	}
	days := int(lastDay.Sub(firstDay).Hours()/24+0.5) + 1
	groupBy := req.GroupBy
	if groupBy == "" {
		groupBy = "total"
	}
	if groupBy != "total" && groupBy != "day" {
		return nil, fmt.Errorf("ask: fetal movement provider: unknown groupBy %q (want total or day)", groupBy)
	}
	if groupBy == "day" && days > maxFetalMovementDays {
		return nil, fmt.Errorf("ask: fetal movement provider: groupBy=day supports at most %d days, got %d — narrow the range or use groupBy=total", maxFetalMovementDays, days)
	}

	// AddDate rather than +24h: a DST transition makes a local day 23 or
	// 25 hours long, and the range end must be the real end of lastDay.
	end := lastDay.AddDate(0, 0, 1).Add(-time.Second)
	entries, err := p.repo.ListByUser(ctx, req.UserID, storage.DateRange{From: &firstDay, To: &end})
	if err != nil {
		return nil, fmt.Errorf("ask: fetal movement provider: %w", err)
	}

	period := firstDay.Format(toolDateLayout)
	if days > 1 {
		period += " — " + lastDay.Format(toolDateLayout)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Шевеления плода за %s (%s), по записям пользователя:", period, loc.String())
	writeFetalMovementSummary(&b, entries, loc, days > 1)
	if groupBy == "day" {
		b.WriteString("\nПо дням:")
		for d := firstDay; !d.After(lastDay); d = d.AddDate(0, 0, 1) {
			next := d.AddDate(0, 0, 1)
			var dayEntries []storage.FetalMovement
			for _, e := range entries {
				if !e.OccurredAt.Before(d) && e.OccurredAt.Before(next) {
					dayEntries = append(dayEntries, e)
				}
			}
			fmt.Fprintf(&b, "\n%s: %s", d.Format(toolDateLayout), fetalMovementDayLine(dayEntries, loc))
		}
	}
	b.WriteString("\nПерерыв считается между записями: отсутствие записи не означает, что шевелений не было.")

	return []KnowledgeChunk{{
		Source: "fetal_movements", Title: "Шевеления плода", Confidence: 0.90,
		Content: b.String(),
	}}, nil
}

// writeFetalMovementSummary appends the whole-period totals block.
// multiDay controls whether times carry a date — "14:05" is unambiguous
// within one day, not across a week.
func writeFetalMovementSummary(b *strings.Builder, entries []storage.FetalMovement, loc *time.Location, multiDay bool) {
	stamp := func(t time.Time) string {
		if multiDay {
			return t.In(loc).Format("2006-01-02 15:04")
		}
		return t.In(loc).Format("15:04")
	}
	if len(entries) == 0 {
		b.WriteString("\n- записей нет")
		return
	}
	fmt.Fprintf(b, "\n- записей (эпизодов замеченных шевелений): %d", len(entries))

	stated, withCount := 0, 0
	var windows []string
	notes := map[string]int{}
	for _, e := range entries {
		if e.Count != nil {
			stated += *e.Count
			withCount++
		}
		if e.WindowMinutes != nil {
			if e.Count != nil {
				windows = append(windows, fmt.Sprintf("%d за %d мин в %s", *e.Count, *e.WindowMinutes, stamp(e.OccurredAt)))
			} else {
				windows = append(windows, fmt.Sprintf("активность %d мин в %s", *e.WindowMinutes, stamp(e.OccurredAt)))
			}
		}
		if e.Note != "" {
			notes[e.Note]++
		}
	}
	// The stated-count line only appears when someone actually named a
	// number — otherwise "названо шевелений: 0" would read as "zero
	// movements" rather than "nobody counted".
	if withCount > 0 {
		fmt.Fprintf(b, "\n- названо шевелений: %d (в %s из %d; записи без числа в эту сумму не входят)", stated, inEntries(withCount), len(entries))
	}
	if len(windows) > 0 {
		fmt.Fprintf(b, "\n- окна подсчёта: %s", strings.Join(windows, "; "))
	}
	if gap, from, to, ok := longestGap(entries); ok {
		fmt.Fprintf(b, "\n- самый долгий перерыв между записями: %s (%s → %s)", formatGap(gap), stamp(from), stamp(to))
	}
	fmt.Fprintf(b, "\n- первая запись: %s; последняя запись: %s", stamp(entries[0].OccurredAt), stamp(entries[len(entries)-1].OccurredAt))
	if len(notes) > 0 {
		keys := make([]string, 0, len(notes))
		for k := range notes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s ×%d", k, notes[k])
		}
		fmt.Fprintf(b, "\n- пометки: %s", strings.Join(parts, ", "))
	}
}

// fetalMovementDayLine is one groupBy=day row. A day with no entries is
// still listed ("записей нет") — "в какой день было меньше всего" must see
// the empty days too, not just skip them.
func fetalMovementDayLine(entries []storage.FetalMovement, loc *time.Location) string {
	if len(entries) == 0 {
		return "записей нет"
	}
	line := fmt.Sprintf("записей %d", len(entries))
	stated, withCount := 0, 0
	for _, e := range entries {
		if e.Count != nil {
			stated += *e.Count
			withCount++
		}
	}
	if withCount > 0 {
		line += fmt.Sprintf(", названо шевелений %d (в %s)", stated, inEntries(withCount))
	}
	if gap, from, to, ok := longestGap(entries); ok {
		line += fmt.Sprintf(", макс. перерыв %s (%s → %s)", formatGap(gap), from.In(loc).Format("15:04"), to.In(loc).Format("15:04"))
	}
	line += fmt.Sprintf(", первая %s, последняя %s", entries[0].OccurredAt.In(loc).Format("15:04"), entries[len(entries)-1].OccurredAt.In(loc).Format("15:04"))
	return line
}

// longestGap returns the longest interval between two consecutive entries
// (entries must be oldest first, as ListByUser returns them). ok is false
// with fewer than two entries — there is no interval to report.
func longestGap(entries []storage.FetalMovement) (gap time.Duration, from, to time.Time, ok bool) {
	for i := 1; i < len(entries); i++ {
		d := entries[i].OccurredAt.Sub(entries[i-1].OccurredAt)
		if !ok || d > gap {
			gap, from, to, ok = d, entries[i-1].OccurredAt, entries[i].OccurredAt, true
		}
	}
	return gap, from, to, ok
}

// formatGap renders a duration as "6 ч 40 мин" / "25 мин" — the same
// units a person would say, not Go's "6h40m0s".
func formatGap(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	if minutes < 60 {
		return fmt.Sprintf("%d мин", minutes)
	}
	if minutes%60 == 0 {
		return fmt.Sprintf("%d ч", minutes/60)
	}
	return fmt.Sprintf("%d ч %d мин", minutes/60, minutes%60)
}

// localDay re-anchors t's calendar date (as decodeKnowledgeRequest parsed
// it — a UTC instant whose Y-M-D is the date the model asked for) to
// midnight of that same date in loc.
func localDay(t time.Time, loc *time.Location) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}
