package ask

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// Caps on a broken-down diapers answer, same as feedings.
const (
	maxDiaperDays  = 93
	maxDiaperWeeks = 53
)

// diaperTypeLabels are the names the summary uses. wet/dirty/mixed are
// worded as what is in the diaper, so "только стул" and "стул вообще"
// (dirty plus mixed) can never be confused.
var diaperTypeLabels = map[string]string{
	storage.DiaperTypeWet:   "только моча",
	storage.DiaperTypeDirty: "только стул",
	storage.DiaperTypeMixed: "моча и стул",
	storage.DiaperTypeDry:   "сухой",
}

var stoolColorLabels = map[string]string{
	"yellow": "жёлтый", "green": "зелёный", "brown": "коричневый", "black": "чёрный", "red": "красный", "white": "белый",
}

var stoolConsistencyLabels = map[string]string{
	"liquid": "жидкий", "soft": "мягкий", "formed": "оформленный", "hard": "твёрдый",
}

// concerningStoolColors are the colours the summary flags for a paediatrician
// without interpreting them.
var concerningStoolColors = []string{"red", "white", "black"}

// DiaperProvider answers counting questions about a baby's diaper journal
// (docs/adr/013-diaper-and-sleep-journals.md §3.3): "сколько мокрых за
// сутки", "какого цвета был стул", "когда последний раз какал". As with
// FeedingProvider the arithmetic is all Go and the model quotes the summary.
//
// Reads From/To (required, re-anchored to the subject's local days), Type,
// StoolColor and GroupBy ("total", "day", "week").
type DiaperProvider struct {
	repo      storage.DiaperRepository
	locations map[string]*time.Location
}

// NewDiaperProvider builds a provider; locations is
// config.UserLocations(cfg.Users), nil falls back to UTC.
func NewDiaperProvider(repo storage.DiaperRepository, locations map[string]*time.Location) *DiaperProvider {
	return &DiaperProvider{repo: repo, locations: locations}
}

func (p *DiaperProvider) Metadata() ProviderMetadata {
	return ProviderMetadata{
		Name: "diapers",
		Description: "Журнал подгузников ребёнка: готовые подсчёты за период — число смен по типам (только моча, " +
			"только стул, моча и стул, сухой), сколько всего было с мочой и со стулом, цвет и консистенция стула, " +
			"время последней смены и последнего стула, интервалы между стулами. Используйте для вопросов «сколько " +
			"мокрых подгузников», «сколько раз какал», «какого цвета стул», «когда последний раз» — и берите числа из " +
			"ответа как есть, не пересчитывая.",
	}
}

type diaperFilter struct {
	diaperType string
	stoolColor string
}

func (f diaperFilter) active() bool { return f.diaperType != "" || f.stoolColor != "" }

func (f diaperFilter) matches(d storage.Diaper) bool {
	if f.diaperType != "" && d.Type != f.diaperType {
		return false
	}
	return f.stoolColor == "" || d.StoolColor == f.stoolColor
}

func (f diaperFilter) describe() string {
	var parts []string
	if f.diaperType != "" {
		parts = append(parts, "тип «"+diaperTypeLabels[f.diaperType]+"»")
	}
	if f.stoolColor != "" {
		parts = append(parts, "цвет стула «"+stoolColorLabels[f.stoolColor]+"»")
	}
	return strings.Join(parts, ", ")
}

func hasStool(d storage.Diaper) bool {
	return d.Type == storage.DiaperTypeDirty || d.Type == storage.DiaperTypeMixed
}

func (p *DiaperProvider) Collect(ctx context.Context, req KnowledgeRequest) ([]KnowledgeChunk, error) {
	if req.From == nil || req.To == nil {
		return nil, fmt.Errorf("ask: diaper provider: both from and to are required")
	}
	filter := diaperFilter{diaperType: req.Type, stoolColor: req.StoolColor}
	if filter.diaperType != "" && diaperTypeLabels[filter.diaperType] == "" {
		return nil, fmt.Errorf("ask: diaper provider: unknown type %q (want one of %s)", filter.diaperType, strings.Join(storage.DiaperTypes, ", "))
	}
	if filter.stoolColor != "" && stoolColorLabels[filter.stoolColor] == "" {
		return nil, fmt.Errorf("ask: diaper provider: unknown stoolColor %q (want one of %s)", filter.stoolColor, strings.Join(storage.StoolColors, ", "))
	}
	if filter.stoolColor != "" && filter.diaperType != "" && filter.diaperType != storage.DiaperTypeDirty && filter.diaperType != storage.DiaperTypeMixed {
		return nil, fmt.Errorf("ask: diaper provider: stoolColor only applies to type dirty or mixed")
	}

	loc := userLocationIn(p.locations, req.UserID)
	firstDay, lastDay := localDay(*req.From, loc), localDay(*req.To, loc)
	if lastDay.Before(firstDay) {
		return nil, fmt.Errorf("ask: diaper provider: to (%s) is before from (%s)", lastDay.Format(toolDateLayout), firstDay.Format(toolDateLayout))
	}
	days := int(lastDay.Sub(firstDay).Hours()/24+0.5) + 1
	groupBy := req.GroupBy
	if groupBy == "" {
		groupBy = "total"
	}
	switch {
	case groupBy != "total" && groupBy != "day" && groupBy != "week":
		return nil, fmt.Errorf("ask: diaper provider: unknown groupBy %q (want total, day or week)", groupBy)
	case groupBy == "day" && days > maxDiaperDays:
		return nil, fmt.Errorf("ask: diaper provider: groupBy=day supports at most %d days, got %d — narrow the range or use week/total", maxDiaperDays, days)
	case groupBy == "week" && days > maxDiaperWeeks*7:
		return nil, fmt.Errorf("ask: diaper provider: groupBy=week supports at most %d weeks — narrow the range or use total", maxDiaperWeeks)
	}

	end := lastDay.AddDate(0, 0, 1).Add(-time.Second)
	all, err := p.repo.ListByUser(ctx, req.UserID, storage.DateRange{From: &firstDay, To: &end})
	if err != nil {
		return nil, fmt.Errorf("ask: diaper provider: %w", err)
	}
	var matched []storage.Diaper
	for _, d := range all {
		if filter.matches(d) {
			matched = append(matched, d)
		}
	}

	period := firstDay.Format(toolDateLayout)
	if days > 1 {
		period += " — " + lastDay.Format(toolDateLayout)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Подгузники за %s (%s), по записям пользователя", period, loc.String())
	if filter.active() {
		fmt.Fprintf(&b, "; фильтр: %s", filter.describe())
	}
	b.WriteString(":")
	writeDiaperSummary(&b, matched, all, filter, loc, days > 1)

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
			var group []storage.Diaper
			for _, d := range matched {
				if !d.ChangedAt.Before(start) && d.ChangedAt.Before(next) {
					group = append(group, d)
				}
			}
			fmt.Fprintf(&b, "\n%s: %s", label, diaperGroupLine(group))
			start = next
		}
	}
	return []KnowledgeChunk{{Source: "diapers", Title: "Подгузники", Confidence: 0.90, Content: b.String()}}, nil
}

// writeDiaperSummary appends the whole-period block. matched is what the
// filter selected; all is every change of the period, used for the
// stool-colour warning and the stool intervals, which are about the baby's
// stools whatever the question filtered on.
func writeDiaperSummary(b *strings.Builder, matched, all []storage.Diaper, filter diaperFilter, loc *time.Location, multiDay bool) {
	stamp := func(t time.Time) string {
		if multiDay {
			return t.In(loc).Format("2006-01-02 15:04")
		}
		return t.In(loc).Format("15:04")
	}
	fmt.Fprintf(b, "\n- смен: %d", len(matched))
	if len(matched) > 0 {
		writeMatchedDiapers(b, matched, filter, stamp)
	}

	// Below is about every stool of the period, so it is written even when
	// the filter matched nothing: a question about green stools must still
	// carry the warning about a red one.
	var allStools []storage.Diaper
	for _, d := range all {
		if hasStool(d) {
			allStools = append(allStools, d)
		}
	}
	if gaps := len(allStools) - 1; gaps > 0 {
		var maxGap time.Duration
		var maxFrom, maxTo time.Time
		for i := 1; i < len(allStools); i++ {
			if d := allStools[i].ChangedAt.Sub(allStools[i-1].ChangedAt); d > maxGap {
				maxGap, maxFrom, maxTo = d, allStools[i-1].ChangedAt, allStools[i].ChangedAt
			}
		}
		avg := allStools[len(allStools)-1].ChangedAt.Sub(allStools[0].ChangedAt) / time.Duration(gaps)
		fmt.Fprintf(b, "\n- интервал между стулами: средний %s, максимальный %s (%s → %s)", formatGap(avg), formatGap(maxGap), stamp(maxFrom), stamp(maxTo))
		if filter.active() {
			b.WriteString(" — по всем стулам периода, без учёта фильтра")
		}
	}

	if warning := concerningStoolLine(allStools, loc); warning != "" {
		fmt.Fprintf(b, "\n- %s", warning)
	}
}

// writeMatchedDiapers appends the figures about what the filter selected;
// matched is non-empty.
func writeMatchedDiapers(b *strings.Builder, matched []storage.Diaper, filter diaperFilter, stamp func(time.Time) string) {
	types := storage.DiaperTypes
	if filter.diaperType != "" {
		types = []string{filter.diaperType}
	}
	counts := map[string]int{}
	for _, d := range matched {
		counts[d.Type]++
	}
	parts := make([]string, 0, len(types))
	for _, t := range types {
		parts = append(parts, fmt.Sprintf("%s %d", diaperTypeLabels[t], counts[t]))
	}
	fmt.Fprintf(b, "\n- по типам: %s", strings.Join(parts, ", "))
	if filter.diaperType == "" {
		fmt.Fprintf(b, "\n- всего с мочой (только моча + моча и стул): %d; всего со стулом (только стул + моча и стул): %d",
			counts[storage.DiaperTypeWet]+counts[storage.DiaperTypeMixed], counts[storage.DiaperTypeDirty]+counts[storage.DiaperTypeMixed])
	}

	var stools []storage.Diaper
	for _, d := range matched {
		if hasStool(d) {
			stools = append(stools, d)
		}
	}
	if len(stools) > 0 {
		fmt.Fprintf(b, "\n- стул: %s", stoolDetail(stools))
	}

	fmt.Fprintf(b, "\n- последняя смена: %s", stamp(matched[len(matched)-1].ChangedAt))
	if len(stools) > 0 {
		fmt.Fprintf(b, "; последний стул: %s", stamp(stools[len(stools)-1].ChangedAt))
	}
}

// stoolDetail renders colours and consistencies with counts, naming how
// many stools had none stated so a partial breakdown isn't read as whole.
func stoolDetail(stools []storage.Diaper) string {
	colors, noColor := map[string]int{}, 0
	consistencies, noConsistency := map[string]int{}, 0
	for _, d := range stools {
		if d.StoolColor == "" {
			noColor++
		} else {
			colors[d.StoolColor]++
		}
		if d.StoolConsistency == "" {
			noConsistency++
		} else {
			consistencies[d.StoolConsistency]++
		}
	}
	parts := []string{fmt.Sprintf("всего %s", times(len(stools)))}
	if line := countLabels(colors, storage.StoolColors, stoolColorLabels); line != "" {
		part := "цвет: " + line
		if noColor > 0 {
			part += fmt.Sprintf(" (у %d не указан)", noColor)
		}
		parts = append(parts, part)
	} else {
		parts = append(parts, "цвет не указан ни у одного")
	}
	if line := countLabels(consistencies, storage.StoolConsistencies, stoolConsistencyLabels); line != "" {
		part := "консистенция: " + line
		if noConsistency > 0 {
			part += fmt.Sprintf(" (у %d не указана)", noConsistency)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// countLabels renders counts in the fixed order of keys: "жёлтый ×2, зелёный ×1".
func countLabels(counts map[string]int, keys []string, labels map[string]string) string {
	var parts []string
	for _, k := range keys {
		if counts[k] > 0 {
			parts = append(parts, fmt.Sprintf("%s ×%d", labels[k], counts[k]))
		}
	}
	return strings.Join(parts, ", ")
}

// concerningStoolLine states, as a fact, that a red, white or black stool
// was logged in the period and when — without interpreting it. Empty when
// there was none. The answer rules tell the model what to do with it.
func concerningStoolLine(stools []storage.Diaper, loc *time.Location) string {
	byColor := map[string][]string{}
	for _, d := range stools {
		for _, c := range concerningStoolColors {
			if d.StoolColor == c {
				byColor[c] = append(byColor[c], d.ChangedAt.In(loc).Format("2006-01-02 15:04"))
			}
		}
	}
	var parts []string
	for _, c := range concerningStoolColors {
		if when := byColor[c]; len(when) > 0 {
			sort.Strings(when)
			parts = append(parts, fmt.Sprintf("%s ×%d (%s)", stoolColorLabels[c], len(when), strings.Join(when, ", ")))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "ВНИМАНИЕ: в журнале есть стул цвета, о котором стоит сообщить педиатру: " + strings.Join(parts, "; ")
}

// diaperGroupLine is one groupBy row: the same figures, compressed.
func diaperGroupLine(entries []storage.Diaper) string {
	if len(entries) == 0 {
		return "смен нет"
	}
	counts := map[string]int{}
	for _, d := range entries {
		counts[d.Type]++
	}
	parts := make([]string, 0, len(storage.DiaperTypes))
	for _, t := range storage.DiaperTypes {
		if counts[t] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", diaperTypeLabels[t], counts[t]))
		}
	}
	return fmt.Sprintf("смен %d (%s); с мочой %d, со стулом %d", len(entries), strings.Join(parts, ", "),
		counts[storage.DiaperTypeWet]+counts[storage.DiaperTypeMixed], counts[storage.DiaperTypeDirty]+counts[storage.DiaperTypeMixed])
}
