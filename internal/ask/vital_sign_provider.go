package ask

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// VitalSignRepository is the slice of storage.VitalSignRepository
// VitalSignProvider needs.
type VitalSignRepository interface {
	ListByUser(ctx context.Context, userID string) ([]normalization.VitalSign, error)
}

// DocumentTitleRepository resolves a document id to its title, for the
// "документ «…»" attribution — storage.DocumentRepository satisfies it.
type DocumentTitleRepository interface {
	Get(ctx context.Context, id, userID string) (storage.MedicalDocument, error)
}

// VitalSignProvider answers "how did X change" questions
// (docs/adr/012-self-reported-vital-signs.md §6): the full history of one
// vital sign over a period, from documents and from the user's own
// records together, plus the change from the first to the last
// measurement computed here — the motivating question being a newborn's
// weight gain.
//
// Document vital signs keep whatever unit the document printed (a
// discharge summary may give "3650 г", an adult's "82 кг"), so weight and
// height are brought to kg/cm here before any arithmetic; a measurement in
// a unit this can't map is shown as is but left out of the change, and the
// summary says so — units are never mixed silently.
//
// Reads Type (required), From/To (optional; both re-anchored to the
// subject's local days like the journal providers).
type VitalSignProvider struct {
	repo      VitalSignRepository
	documents DocumentTitleRepository
	locations map[string]*time.Location
}

// NewVitalSignProvider builds a provider; locations is
// config.UserLocations(cfg.Users), nil falls back to UTC.
func NewVitalSignProvider(repo VitalSignRepository, documents DocumentTitleRepository, locations map[string]*time.Location) *VitalSignProvider {
	return &VitalSignProvider{repo: repo, documents: documents, locations: locations}
}

func (p *VitalSignProvider) Metadata() ProviderMetadata {
	return ProviderMetadata{
		Name: "vital_signs",
		Description: "История одного жизненного показателя (вес, рост, температура, пульс, давление) за период — все " +
			"измерения из документов и из записей пользователя по порядку, с источником каждого, плюс уже посчитанная " +
			"динамика: изменение от первого измерения к последнему, в среднем за сутки, минимум и максимум. Используйте " +
			"для вопросов «как менялся вес», «сколько набрал за неделю», «какое было давление» — и берите числа из ответа " +
			"как есть. Только последнее значение каждого показателя есть и в profile.",
	}
}

// vitalSignUnits is the display unit per type, after canonicalization.
var vitalSignUnits = map[string]string{"weight": "кг", "height": "см", "temperature": "°C", "pulse": "уд/мин", "blood_pressure": "мм рт. ст."}

// canonicalVitalValue brings a stored value to the type's canonical unit
// (weight kg, height cm); ok is false for a unit it doesn't recognize.
// Types other than weight/height are stored in one unit already.
func canonicalVitalValue(v normalization.VitalSign) (float64, bool) {
	unit := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(v.Unit, ".")))
	switch v.Type {
	case "weight":
		switch unit {
		case "kg", "кг", "":
			return v.Value, true
		case "g", "г", "гр":
			return v.Value / 1000, true
		}
		return 0, false
	case "height":
		switch unit {
		case "cm", "см", "":
			return v.Value, true
		case "m", "м":
			return v.Value * 100, true
		}
		return 0, false
	}
	return v.Value, true
}

func (p *VitalSignProvider) Collect(ctx context.Context, req KnowledgeRequest) ([]KnowledgeChunk, error) {
	label := vitalSignLabels[req.Type]
	if label == "" {
		return nil, fmt.Errorf("ask: vital sign provider: type must be one of weight, height, temperature, pulse, blood_pressure, got %q", req.Type)
	}
	loc := userLocationIn(p.locations, req.UserID)
	var from, to *time.Time
	if req.From != nil {
		d := localDay(*req.From, loc)
		from = &d
	}
	if req.To != nil {
		d := localDay(*req.To, loc).AddDate(0, 0, 1).Add(-time.Second)
		to = &d
	}

	all, err := p.repo.ListByUser(ctx, req.UserID)
	if err != nil {
		return nil, fmt.Errorf("ask: vital sign provider: %w", err)
	}
	var dated []normalization.VitalSign
	undated := 0
	for _, v := range all {
		if v.Type != req.Type {
			continue
		}
		if v.MeasuredAt == nil {
			if from == nil && to == nil {
				undated++
			}
			continue
		}
		if (from != nil && v.MeasuredAt.Before(*from)) || (to != nil && v.MeasuredAt.After(*to)) {
			continue
		}
		dated = append(dated, v)
	}
	sort.SliceStable(dated, func(i, j int) bool { return dated[i].MeasuredAt.Before(*dated[j].MeasuredAt) })

	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s)", label, loc.String())
	if len(dated) == 0 {
		b.WriteString(": измерений за период нет")
		if undated > 0 {
			fmt.Fprintf(&b, " (ещё %d без даты)", undated)
		}
		return []KnowledgeChunk{{Source: "vital_signs", Title: label, Confidence: 0.95, Content: b.String()}}, nil
	}
	fmt.Fprintf(&b, ", %d %s с %s по %s:", len(dated), ruPlural(len(dated), "измерение", "измерения", "измерений"),
		dated[0].MeasuredAt.In(loc).Format(toolDateLayout), dated[len(dated)-1].MeasuredAt.In(loc).Format(toolDateLayout))

	titles := map[string]string{}
	var comparable []normalization.VitalSign
	var values []float64
	unknownUnits := 0
	for _, v := range dated {
		line := "\n- " + vitalStamp(*v.MeasuredAt, loc) + ": "
		if v.Type == "blood_pressure" {
			line += fmt.Sprintf("%g/%g мм рт. ст.", v.Systolic, v.Diastolic)
			comparable = append(comparable, v)
		} else if value, ok := canonicalVitalValue(v); ok {
			line += formatVitalValue(v.Type, value)
			comparable, values = append(comparable, v), append(values, value)
		} else {
			line += fmt.Sprintf("%g %s (единица не распознана — в расчёт динамики не входит)", v.Value, v.Unit)
			unknownUnits++
		}
		line += " — " + p.vitalSource(ctx, req.UserID, v, titles)
		if v.Note != "" {
			line += "; " + v.Note
		}
		b.WriteString(line)
	}

	if len(comparable) >= 2 {
		first, last := comparable[0], comparable[len(comparable)-1]
		span := last.MeasuredAt.Sub(*first.MeasuredAt)
		days := span.Hours() / 24
		if req.Type == "blood_pressure" {
			fmt.Fprintf(&b, "\n- изменение: с %g/%g до %g/%g мм рт. ст. за %s", first.Systolic, first.Diastolic, last.Systolic, last.Diastolic, formatDays(days))
		} else {
			delta := values[len(values)-1] - values[0]
			line := fmt.Sprintf("\n- изменение: %s за %s", formatVitalDelta(req.Type, delta), formatDays(days))
			if days >= 1 {
				line += fmt.Sprintf(" (в среднем %s/сутки)", formatVitalRate(req.Type, delta/days))
			}
			minI, maxI := 0, 0
			for i, x := range values {
				if x < values[minI] {
					minI = i
				}
				if x > values[maxI] {
					maxI = i
				}
			}
			line += fmt.Sprintf("; минимум %s (%s), максимум %s (%s)",
				formatVitalValue(req.Type, values[minI]), comparable[minI].MeasuredAt.In(loc).Format(toolDateLayout),
				formatVitalValue(req.Type, values[maxI]), comparable[maxI].MeasuredAt.In(loc).Format(toolDateLayout))
			// From the minimum on, when it sits strictly inside the period:
			// a newborn first loses weight and the gain that matters is the
			// one since the lowest point — computed here, since a model
			// doing this date arithmetic itself got the day count wrong
			// on the first real check.
			if minI > 0 && minI < len(values)-1 {
				lastAt := comparable[len(comparable)-1].MeasuredAt
				sinceMin := values[len(values)-1] - values[minI]
				minDays := lastAt.Sub(*comparable[minI].MeasuredAt).Hours() / 24
				line += fmt.Sprintf("\n- от минимума (%s, %s) до последнего: %s за %s", formatVitalValue(req.Type, values[minI]),
					comparable[minI].MeasuredAt.In(loc).Format(toolDateLayout), formatVitalDelta(req.Type, sinceMin), formatDays(minDays))
				if minDays >= 1 {
					line += fmt.Sprintf(" (в среднем %s/сутки)", formatVitalRate(req.Type, sinceMin/minDays))
				}
			}
			b.WriteString(line)
		}
	}
	if unknownUnits > 0 {
		fmt.Fprintf(&b, "\nИзмерений с нераспознанной единицей: %d — они не учтены в изменении.", unknownUnits)
	}
	if undated > 0 {
		fmt.Fprintf(&b, "\nЕщё %d %s без даты в историю не включены.", undated, ruPlural(undated, "измерение", "измерения", "измерений"))
	}
	return []KnowledgeChunk{{Source: "vital_signs", Title: label, Confidence: 0.95, Content: b.String()}}, nil
}

// vitalSource attributes a measurement — documents are verified records,
// a user's own entry must be worded as theirs (docs/domain/12-self-reported-events.md §6).
func (p *VitalSignProvider) vitalSource(ctx context.Context, userID string, v normalization.VitalSign, titles map[string]string) string {
	if v.IsSelfReported() {
		if v.LoggedBy != "" && v.LoggedBy != v.UserID {
			return "запись пользователя (" + v.LoggedBy + ")"
		}
		return "запись пользователя"
	}
	title, ok := titles[v.DocumentID]
	if !ok && p.documents != nil && v.DocumentID != "" {
		if doc, err := p.documents.Get(ctx, v.DocumentID, userID); err == nil {
			title = doc.Title
		}
		titles[v.DocumentID] = title
	}
	if title == "" {
		return "документ"
	}
	return "документ «" + title + "»"
}

// vitalStamp is a date, plus the time when one was recorded — a weighing
// at the pediatrician is often known to the day only (stored at local
// midnight).
func vitalStamp(t time.Time, loc *time.Location) string {
	local := t.In(loc)
	if local.Hour() == 0 && local.Minute() == 0 {
		return local.Format(toolDateLayout)
	}
	return local.Format("2006-01-02 15:04")
}

// formatVitalValue renders a canonical value; weight under 20 kg also in
// grams, since for a baby a 20 g difference matters.
func formatVitalValue(vitalType string, value float64) string {
	s := trimFloat(value, 3) + " " + vitalSignUnits[vitalType]
	if vitalType == "weight" && value < 20 {
		s += fmt.Sprintf(" (%d г)", int(math.Round(value*1000)))
	}
	return s
}

func formatVitalDelta(vitalType string, delta float64) string {
	sign := "+"
	if delta < 0 {
		sign = "−"
	}
	abs := math.Abs(delta)
	if vitalType == "weight" {
		grams := int(math.Round(abs * 1000))
		if grams < 20000 {
			return fmt.Sprintf("%s%s кг (%s%d г)", sign, trimFloat(abs, 3), sign, grams)
		}
	}
	return sign + trimFloat(abs, 3) + " " + vitalSignUnits[vitalType]
}

// formatVitalRate is a per-day change: weight in grams ("+20 г/сутки" —
// how a newborn's gain is talked about), anything else as formatVitalDelta.
func formatVitalRate(vitalType string, perDay float64) string {
	if vitalType == "weight" && math.Abs(perDay) < 1 {
		grams := int(math.Round(perDay * 1000))
		if grams < 0 {
			return fmt.Sprintf("−%d г", -grams)
		}
		return fmt.Sprintf("+%d г", grams)
	}
	return formatVitalDelta(vitalType, perDay)
}

func formatDays(days float64) string {
	if days < 1 {
		return fmt.Sprintf("%d ч", int(math.Round(days*24)))
	}
	d := trimFloat(days, 1)
	return d + " дн"
}

func trimFloat(x float64, decimals int) string {
	p := math.Pow(10, float64(decimals))
	return strconv.FormatFloat(math.Round(x*p)/p, 'f', -1, 64)
}
