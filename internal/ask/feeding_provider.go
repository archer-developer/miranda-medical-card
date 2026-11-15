package ask

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// Caps on a broken-down feedings answer (the whole-period total needs
// none): one line per day for up to about a quarter, per week for a year.
const (
	maxFeedingDays  = 93
	maxFeedingWeeks = 53
)

// feedingTypeLabels are the Russian names the summary uses, matching the
// language of every other provider's content.
var feedingTypeLabels = map[string]string{
	storage.FeedingTypeBreast:        "грудь",
	storage.FeedingTypeExpressedMilk: "сцеженное молоко",
	storage.FeedingTypeFormula:       "смесь",
	storage.FeedingTypeWater:         "вода",
	storage.FeedingTypeSolids:        "прикорм",
}

// FeedingProvider answers counting questions about a baby's feeding
// journal (docs/adr/011-journals.md §7): "сколько смеси за неделю",
// "сколько раз из правой груди за месяц", "какой интервал между
// кормлениями". Like FetalMovementProvider it does all the arithmetic in
// Go and returns one finished summary; the model never adds rows up.
//
// The summary keeps three rules the ADR sets:
//   - units never mix: ml, grams and minutes are separate figures, and
//     there is no "всего съел" in one unit;
//   - breast milk has no volume — only feedings and minutes;
//   - entries without an amount are counted and named as left out of a
//     sum, so a partial total is never presented as the whole.
//
// Reads From/To (required, re-anchored to the subject's local days like
// FetalMovementProvider), FeedingType, BreastSide, Food and GroupBy
// ("total", "day", "week").
type FeedingProvider struct {
	repo      storage.FeedingRepository
	locations map[string]*time.Location
}

// NewFeedingProvider builds a provider; locations is
// config.UserLocations(cfg.Users), nil falls back to UTC.
func NewFeedingProvider(repo storage.FeedingRepository, locations map[string]*time.Location) *FeedingProvider {
	return &FeedingProvider{repo: repo, locations: locations}
}

func (p *FeedingProvider) Metadata() ProviderMetadata {
	return ProviderMetadata{
		Name: "feedings",
		Description: "Журнал кормлений ребёнка: готовые подсчёты за период — число кормлений по типам (грудь, " +
			"сцеженное молоко, смесь, вода, прикорм), минуты по каждой груди, мл смеси/молока, граммы прикорма " +
			"по продуктам, впервые введённые продукты, интервалы между кормлениями. Используйте для любых " +
			"вопросов «сколько съел/выпил», «сколько раз», «какой интервал», «когда впервые дали» — и берите " +
			"числа из ответа как есть, не пересчитывая. Объёма грудного молока в журнале нет.",
	}
}

type feedingFilter struct {
	feedingType string
	breastSide  string
	food        string
}

func (f feedingFilter) active() bool {
	return f.feedingType != "" || f.breastSide != "" || f.food != ""
}

func (f feedingFilter) matches(e storage.Feeding) bool {
	if f.feedingType != "" && e.Type != f.feedingType {
		return false
	}
	if f.breastSide != "" && !(e.Type == storage.FeedingTypeBreast && (e.BreastSide == f.breastSide || e.BreastSide == storage.BreastSideBoth)) {
		return false
	}
	if f.food != "" {
		if e.Type != storage.FeedingTypeSolids {
			return false
		}
		found := false
		for _, food := range e.Foods {
			if strings.Contains(strings.ToLower(food.Food), f.food) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (f feedingFilter) describe() string {
	var parts []string
	if f.feedingType != "" {
		parts = append(parts, "тип "+feedingTypeLabels[f.feedingType])
	}
	if f.breastSide == storage.BreastSideLeft {
		parts = append(parts, "левая грудь")
	} else if f.breastSide == storage.BreastSideRight {
		parts = append(parts, "правая грудь")
	}
	if f.food != "" {
		parts = append(parts, "продукт «"+f.food+"»")
	}
	return strings.Join(parts, ", ")
}

func (p *FeedingProvider) Collect(ctx context.Context, req KnowledgeRequest) ([]KnowledgeChunk, error) {
	if req.From == nil || req.To == nil {
		return nil, fmt.Errorf("ask: feeding provider: both from and to are required")
	}
	filter := feedingFilter{feedingType: req.FeedingType, breastSide: req.BreastSide, food: strings.ToLower(strings.TrimSpace(req.Food))}
	if filter.feedingType != "" && feedingTypeLabels[filter.feedingType] == "" {
		return nil, fmt.Errorf("ask: feeding provider: unknown type %q (want one of %s)", filter.feedingType, strings.Join(storage.FeedingTypes, ", "))
	}
	if filter.breastSide != "" && filter.breastSide != storage.BreastSideLeft && filter.breastSide != storage.BreastSideRight {
		return nil, fmt.Errorf("ask: feeding provider: breastSide must be left or right, got %q", filter.breastSide)
	}
	if filter.breastSide != "" && filter.feedingType != "" && filter.feedingType != storage.FeedingTypeBreast {
		return nil, fmt.Errorf("ask: feeding provider: breastSide only applies to type breast")
	}
	if filter.food != "" && filter.feedingType != "" && filter.feedingType != storage.FeedingTypeSolids {
		return nil, fmt.Errorf("ask: feeding provider: food only applies to type solids")
	}

	loc := userLocationIn(p.locations, req.UserID)
	firstDay, lastDay := localDay(*req.From, loc), localDay(*req.To, loc)
	if lastDay.Before(firstDay) {
		return nil, fmt.Errorf("ask: feeding provider: to (%s) is before from (%s)", lastDay.Format(toolDateLayout), firstDay.Format(toolDateLayout))
	}
	days := int(lastDay.Sub(firstDay).Hours()/24+0.5) + 1
	groupBy := req.GroupBy
	if groupBy == "" {
		groupBy = "total"
	}
	switch {
	case groupBy != "total" && groupBy != "day" && groupBy != "week":
		return nil, fmt.Errorf("ask: feeding provider: unknown groupBy %q (want total, day or week)", groupBy)
	case groupBy == "day" && days > maxFeedingDays:
		return nil, fmt.Errorf("ask: feeding provider: groupBy=day supports at most %d days, got %d — narrow the range or use week/total", maxFeedingDays, days)
	case groupBy == "week" && days > maxFeedingWeeks*7:
		return nil, fmt.Errorf("ask: feeding provider: groupBy=week supports at most %d weeks — narrow the range or use total", maxFeedingWeeks)
	}

	end := lastDay.AddDate(0, 0, 1).Add(-time.Second)
	all, err := p.repo.ListByUser(ctx, req.UserID, storage.DateRange{From: &firstDay, To: &end})
	if err != nil {
		return nil, fmt.Errorf("ask: feeding provider: %w", err)
	}
	var matched []storage.Feeding
	for _, e := range all {
		if filter.matches(e) {
			matched = append(matched, e)
		}
	}

	period := firstDay.Format(toolDateLayout)
	if days > 1 {
		period += " — " + lastDay.Format(toolDateLayout)
	}
	multiDay := days > 1
	var b strings.Builder
	fmt.Fprintf(&b, "Кормления за %s (%s), по записям пользователя", period, loc.String())
	if filter.active() {
		fmt.Fprintf(&b, "; фильтр: %s", filter.describe())
	}
	b.WriteString(":")
	writeFeedingSummary(&b, matched, all, filter, loc, multiDay)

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
				last := next.AddDate(0, 0, -1)
				if last.After(lastDay) {
					last = lastDay
				}
				label += " — " + last.Format(toolDateLayout)
			}
			var group []storage.Feeding
			for _, e := range matched {
				if !e.StartedAt.Before(start) && e.StartedAt.Before(next) {
					group = append(group, e)
				}
			}
			fmt.Fprintf(&b, "\n%s: %s", label, feedingGroupLine(group, filter))
			start = next
		}
	}
	if hasType(matched, storage.FeedingTypeBreast) {
		b.WriteString("\nОбъём грудного молока не измеряется: для груди есть только число кормлений и минуты.")
	}

	return []KnowledgeChunk{{Source: "feedings", Title: "Кормления", Confidence: 0.90, Content: b.String()}}, nil
}

// writeFeedingSummary appends the whole-period block. matched is what the
// filter selected; all is every feeding of the period, used for intervals
// — an interval is about any feeding, whatever the question filtered on.
func writeFeedingSummary(b *strings.Builder, matched, all []storage.Feeding, filter feedingFilter, loc *time.Location, multiDay bool) {
	stamp := func(t time.Time) string {
		if multiDay {
			return t.In(loc).Format("2006-01-02 15:04")
		}
		return t.In(loc).Format("15:04")
	}
	fmt.Fprintf(b, "\n- кормлений: %d", len(matched))
	if len(matched) == 0 {
		return
	}

	types := storage.FeedingTypes
	switch {
	case filter.feedingType != "":
		types = []string{filter.feedingType}
	case filter.breastSide != "":
		types = []string{storage.FeedingTypeBreast}
	case filter.food != "":
		types = []string{storage.FeedingTypeSolids}
	}
	byType := groupByType(matched)
	for _, t := range types {
		fmt.Fprintf(b, "\n- %s: %s", feedingTypeLabels[t], feedingTypeDetail(t, byType[t], filter, loc, multiDay))
	}

	if gaps := len(all) - 1; gaps > 0 {
		var maxGap time.Duration
		var maxFrom, maxTo time.Time
		for i := 1; i < len(all); i++ {
			if d := all[i].StartedAt.Sub(all[i-1].StartedAt); d > maxGap {
				maxGap, maxFrom, maxTo = d, all[i-1].StartedAt, all[i].StartedAt
			}
		}
		avg := all[len(all)-1].StartedAt.Sub(all[0].StartedAt) / time.Duration(gaps)
		fmt.Fprintf(b, "\n- интервал между кормлениями: средний %s, максимальный %s (%s → %s)", formatGap(avg), formatGap(maxGap), stamp(maxFrom), stamp(maxTo))
		if filter.active() {
			b.WriteString(" — по всем кормлениям периода, без учёта фильтра")
		}
	}
	fmt.Fprintf(b, "\n- последнее кормление: %s", stamp(matched[len(matched)-1].StartedAt))
}

// feedingTypeDetail is one type's figures over entries (all of that type).
func feedingTypeDetail(feedingType string, entries []storage.Feeding, filter feedingFilter, loc *time.Location, multiDay bool) string {
	n := len(entries)
	if n == 0 {
		return "0"
	}
	switch feedingType {
	case storage.FeedingTypeBreast:
		left, right := breastSideTotals(entries)
		parts := []string{times(n)}
		if filter.breastSide != storage.BreastSideRight {
			parts = append(parts, "левая: "+left.String())
		}
		if filter.breastSide != storage.BreastSideLeft {
			parts = append(parts, "правая: "+right.String())
		}
		return strings.Join(parts, "; ")
	case storage.FeedingTypeExpressedMilk, storage.FeedingTypeFormula, storage.FeedingTypeWater:
		eaten, eatenN := sumOptional(entries, func(f storage.Feeding) *int { return f.EatenMl })
		verb := "съедено"
		if feedingType == storage.FeedingTypeWater {
			verb = "выпито"
		}
		line := fmt.Sprintf("%s; %s %d мл", times(n), verb, eaten)
		if eatenN < n {
			line += fmt.Sprintf(" (в %s с объёмом; %d без объёма в сумму не вошли)", inEntries(eatenN), n-eatenN)
		}
		if feedingType != storage.FeedingTypeWater {
			if offered, offeredN := sumOptional(entries, func(f storage.Feeding) *int { return f.OfferedMl }); offeredN > 0 {
				line += fmt.Sprintf("; предложено %d мл (в %s)", offered, inEntries(offeredN))
			}
		}
		if feedingType == storage.FeedingTypeFormula {
			if names := countStrings(entries, func(f storage.Feeding) []string { return []string{f.FormulaName} }); names != "" {
				line += "; смеси: " + names
			}
		}
		return line
	case storage.FeedingTypeSolids:
		line := times(n)
		if foods := solidsFoodTotals(entries, filter.food); foods != "" {
			line += "; " + foods
		}
		var firsts []string
		for _, e := range entries {
			for _, food := range e.Foods {
				if food.FirstTime && (filter.food == "" || strings.Contains(strings.ToLower(food.Food), filter.food)) {
					when := e.StartedAt.In(loc).Format("15:04")
					if multiDay {
						when = e.StartedAt.In(loc).Format("2006-01-02")
					}
					firsts = append(firsts, fmt.Sprintf("%s (%s)", food.Food, when))
				}
			}
		}
		if len(firsts) > 0 {
			line += "; впервые введены: " + strings.Join(firsts, ", ")
		}
		return line
	}
	return times(n)
}

// feedingGroupLine is one groupBy row: the same figures, compressed.
func feedingGroupLine(entries []storage.Feeding, filter feedingFilter) string {
	if len(entries) == 0 {
		return "кормлений нет"
	}
	byType := groupByType(entries)
	parts := []string{fmt.Sprintf("кормлений %d", len(entries))}
	for _, t := range storage.FeedingTypes {
		group := byType[t]
		if len(group) == 0 {
			continue
		}
		part := fmt.Sprintf("%s %d", feedingTypeLabels[t], len(group))
		switch t {
		case storage.FeedingTypeBreast:
			left, right := breastSideTotals(group)
			var sides []string
			if filter.breastSide != storage.BreastSideRight {
				sides = append(sides, "левая "+left.String())
			}
			if filter.breastSide != storage.BreastSideLeft {
				sides = append(sides, "правая "+right.String())
			}
			part += " (" + strings.Join(sides, "; ") + ")"
		case storage.FeedingTypeExpressedMilk, storage.FeedingTypeFormula, storage.FeedingTypeWater:
			sum, withAmount := sumOptional(group, func(f storage.Feeding) *int { return f.EatenMl })
			part += fmt.Sprintf(" — %d мл", sum)
			if withAmount < len(group) {
				part += fmt.Sprintf(" (%d без объёма)", len(group)-withAmount)
			}
		case storage.FeedingTypeSolids:
			if foods := solidsFoodTotals(group, filter.food); foods != "" {
				part += " — " + foods
			}
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

// breastSide is one side's tally: feedings that used it, the minutes
// stated for it, and how many of those feedings had no minutes.
type breastSide struct{ feedings, minutes, withoutMinutes int }

func (s breastSide) String() string {
	if s.feedings == 0 {
		return times(0)
	}
	out := fmt.Sprintf("%s, %d мин", times(s.feedings), s.minutes)
	if s.withoutMinutes > 0 {
		out += fmt.Sprintf(" (у %d без длительности)", s.withoutMinutes)
	}
	return out
}

// breastSideTotals counts a "both" feeding on each side.
func breastSideTotals(entries []storage.Feeding) (left, right breastSide) {
	for _, e := range entries {
		if e.BreastSide == storage.BreastSideLeft || e.BreastSide == storage.BreastSideBoth {
			left.feedings++
			if e.LeftMinutes != nil {
				left.minutes += *e.LeftMinutes
			} else {
				left.withoutMinutes++
			}
		}
		if e.BreastSide == storage.BreastSideRight || e.BreastSide == storage.BreastSideBoth {
			right.feedings++
			if e.RightMinutes != nil {
				right.minutes += *e.RightMinutes
			} else {
				right.withoutMinutes++
			}
		}
	}
	return left, right
}

// solidsFoodTotals renders "кабачок: 3 раза, 120 г (1 без веса)" per food,
// in first-seen order, restricted to foods containing onlyFood if set.
func solidsFoodTotals(entries []storage.Feeding, onlyFood string) string {
	type tally struct{ times, grams, withoutGrams int }
	tallies := map[string]*tally{}
	var order []string
	for _, e := range entries {
		for _, food := range e.Foods {
			key := strings.ToLower(food.Food)
			if onlyFood != "" && !strings.Contains(key, onlyFood) {
				continue
			}
			t, ok := tallies[key]
			if !ok {
				t = &tally{}
				tallies[key] = t
				order = append(order, key)
			}
			t.times++
			if food.EatenG != nil {
				t.grams += *food.EatenG
			} else {
				t.withoutGrams++
			}
		}
	}
	parts := make([]string, 0, len(order))
	for _, key := range order {
		t := tallies[key]
		part := fmt.Sprintf("%s: %s, %d г", key, times(t.times), t.grams)
		if t.withoutGrams > 0 {
			part += fmt.Sprintf(" (%d без веса)", t.withoutGrams)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

func sumOptional(entries []storage.Feeding, field func(storage.Feeding) *int) (sum, present int) {
	for _, e := range entries {
		if v := field(e); v != nil {
			sum += *v
			present++
		}
	}
	return sum, present
}

// countStrings renders distinct non-empty values with counts, "Nutrilon 1 ×3".
func countStrings(entries []storage.Feeding, values func(storage.Feeding) []string) string {
	counts := map[string]int{}
	for _, e := range entries {
		for _, v := range values(e) {
			if v != "" {
				counts[v]++
			}
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s ×%d", k, counts[k])
	}
	return strings.Join(parts, ", ")
}

func groupByType(entries []storage.Feeding) map[string][]storage.Feeding {
	m := map[string][]storage.Feeding{}
	for _, e := range entries {
		m[e.Type] = append(m[e.Type], e)
	}
	return m
}

func hasType(entries []storage.Feeding, t string) bool {
	for _, e := range entries {
		if e.Type == t {
			return true
		}
	}
	return false
}

// weekStart is the Monday on or before d (d is a local midnight).
func weekStart(d time.Time) time.Time {
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

// userLocationIn is the locations-map lookup every journal provider shares.
func userLocationIn(locations map[string]*time.Location, userID string) *time.Location {
	if loc, ok := locations[userID]; ok && loc != nil {
		return loc
	}
	return time.UTC
}

// ruPlural picks the Russian form for n: one (1, 21), few (2-4, 22-24),
// many (0, 5-20, 25...). The summary is quoted to the user as is, so
// "3 раза" rather than "3 раз" matters.
func ruPlural(n int, one, few, many string) string {
	n10, n100 := n%10, n%100
	switch {
	case n10 == 1 && n100 != 11:
		return one
	case n10 >= 2 && n10 <= 4 && (n100 < 12 || n100 > 14):
		return few
	default:
		return many
	}
}

func times(n int) string { return fmt.Sprintf("%d %s", n, ruPlural(n, "раз", "раза", "раз")) }

// inEntries is "в 1 записи" / "в 5 записях" (prepositional: one form for 1, 21...).
func inEntries(n int) string {
	return fmt.Sprintf("%d %s", n, ruPlural(n, "записи", "записях", "записях"))
}
