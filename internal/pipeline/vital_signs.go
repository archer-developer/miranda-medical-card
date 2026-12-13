package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/archer-developer/miranda-medical-card/internal/journalbus"
	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
	"github.com/archer-developer/miranda-medical-card/internal/timeline"
)

// ErrInvalidVitalSign wraps every validation failure of LogVitalSigns —
// the MCP layer maps it to INVALID_VITAL_SIGN.
var ErrInvalidVitalSign = errors.New("invalid vital sign")

// ErrDocumentVitalSign is returned by DeleteVitalSign for a vital sign
// that came from a document: it belongs to its document (removed or
// reprocessed with it) and can't be deleted on its own.
var ErrDocumentVitalSign = errors.New("vital sign comes from a document")

// selfReportedVitalSignEntity is the TimelineEvent.SourceEntityType of a
// self-reported vital sign — distinct from Build's "vital_sign" so a delete
// removes exactly its own event.
const selfReportedVitalSignEntity = "self_reported_vital_sign"

// Canonical units a self-reported vital sign is stored in — the same ones
// Structured Extraction is asked for (docs/domain/09-lab-result-and-vital-sign.md
// §3), so profile/timeline read both sources alike.
const (
	unitKg   = "kg"
	unitCm   = "cm"
	unitC    = "°C"
	unitBpm  = "bpm"
	unitMmHg = "mmHg"
)

const (
	maxVitalSignEntries    = 20
	maxVitalSignNoteRunes  = 500
	maxVitalSignFutureSkew = time.Hour
)

// VitalSignEntry is one measurement as the caller supplies it. Which
// value fields may be set depends on Type (docs/adr/012-self-reported-vital-signs.md
// §4); weight takes exactly one of WeightG/WeightKg — whichever unit the
// user named — and the conversion happens here, never in the caller.
type VitalSignEntry struct {
	Type string
	// MeasuredAt nil means now.
	MeasuredAt   *time.Time
	WeightG      *int
	WeightKg     *float64
	HeightCm     *float64
	TemperatureC *float64
	PulseBpm     *int
	Systolic     *int
	Diastolic    *int
	Note         string
}

// LoggedVitalSign is one entry's outcome; Duplicate means an identical
// measurement (type, minute, value) already existed and VitalSign is it.
type LoggedVitalSign struct {
	VitalSign normalization.VitalSign
	Duplicate bool
}

// LogVitalSigns records self-reported measurements in userID's card on
// behalf of loggedBy (userID itself, or someone in its writable_with). Each
// one is a VitalSign with SourceType self_reported plus a vital_sign
// TimelineEvent, and the Profile is rebuilt so latestVitalSigns reflects
// it. Every entry is validated before the first write.
func (p *Pipeline) LogVitalSigns(ctx context.Context, userID, loggedBy string, entries []VitalSignEntry) ([]LoggedVitalSign, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("pipeline: log vital signs: %w: entries must not be empty", ErrInvalidVitalSign)
	}
	if len(entries) > maxVitalSignEntries {
		return nil, fmt.Errorf("pipeline: log vital signs: %w: at most %d entries per call, got %d", ErrInvalidVitalSign, maxVitalSignEntries, len(entries))
	}
	now := time.Now().UTC()
	prepared := make([]normalization.VitalSign, len(entries))
	for i, e := range entries {
		v, err := prepareVitalSign(e, now)
		if err != nil {
			return nil, fmt.Errorf("pipeline: log vital signs: %w: entries[%d]: %s", ErrInvalidVitalSign, i, err)
		}
		v.UserID, v.LoggedBy = userID, loggedBy
		prepared[i] = v
	}

	existing, err := p.vitalSigns.ListByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("pipeline: log vital signs: %w", err)
	}
	result := make([]LoggedVitalSign, len(prepared))
	added := false
	for i, v := range prepared {
		if same := findSameVitalSign(existing, v); same != nil {
			result[i] = LoggedVitalSign{VitalSign: *same, Duplicate: true}
			continue
		}
		v.ID = "vital_self_" + uuid.New().String()
		if err := p.vitalSigns.Add(ctx, v); err != nil {
			return nil, fmt.Errorf("pipeline: log vital signs: %w", err)
		}
		title, summary := timeline.VitalSignText(v)
		if err := p.timelineRepo.Add(ctx, timeline.Event{
			ID: "evt_" + v.ID, UserID: userID, Date: *v.MeasuredAt, Type: "vital_sign",
			Title: title, Summary: summary,
			SourceEntityType: selfReportedVitalSignEntity, SourceEntityID: v.ID,
		}); err != nil {
			return nil, fmt.Errorf("pipeline: log vital signs: timeline: %w", err)
		}
		existing = append(existing, v)
		result[i] = LoggedVitalSign{VitalSign: v}
		added = true
		p.publishJournal(userID, journalbus.KindVitalSigns, journalbus.ActionCreated, v.ID, loggedBy)
	}
	if added {
		if err := p.rebuildProfileKeepingNutrition(ctx, userID); err != nil {
			return nil, fmt.Errorf("pipeline: log vital signs: rebuild profile: %w", err)
		}
	}
	return result, nil
}

// prepareVitalSign validates e and converts it to the stored shape. The
// error text is shown to the caller verbatim.
func prepareVitalSign(e VitalSignEntry, now time.Time) (normalization.VitalSign, error) {
	measured := now
	if e.MeasuredAt != nil {
		measured = e.MeasuredAt.UTC()
	}
	if measured.After(now.Add(maxVitalSignFutureSkew)) {
		return normalization.VitalSign{}, errors.New("measuredAt is in the future — it must be when the measurement was taken; omit it to mean now")
	}
	measured = measured.Truncate(time.Minute)
	note := strings.TrimSpace(e.Note)
	if utf8.RuneCountInString(note) > maxVitalSignNoteRunes {
		return normalization.VitalSign{}, fmt.Errorf("note must be at most %d characters", maxVitalSignNoteRunes)
	}
	v := normalization.VitalSign{Type: e.Type, MeasuredAt: &measured, SourceType: normalization.VitalSignSourceSelfReported, Note: note}

	present := map[string]bool{
		"weightG": e.WeightG != nil, "weightKg": e.WeightKg != nil, "heightCm": e.HeightCm != nil,
		"temperatureC": e.TemperatureC != nil, "pulseBpm": e.PulseBpm != nil,
		"systolic": e.Systolic != nil, "diastolic": e.Diastolic != nil,
	}
	var allowed []string
	switch e.Type {
	case "weight":
		allowed = []string{"weightG", "weightKg"}
	case "height":
		allowed = []string{"heightCm"}
	case "temperature":
		allowed = []string{"temperatureC"}
	case "pulse":
		allowed = []string{"pulseBpm"}
	case "blood_pressure":
		allowed = []string{"systolic", "diastolic"}
	default:
		return normalization.VitalSign{}, fmt.Errorf("type must be one of weight, height, temperature, pulse, blood_pressure, got %q", e.Type)
	}
	for _, field := range []string{"weightG", "weightKg", "heightCm", "temperatureC", "pulseBpm", "systolic", "diastolic"} {
		if present[field] && !contains(allowed, field) {
			return normalization.VitalSign{}, fmt.Errorf("%s is not allowed for type %s", field, e.Type)
		}
	}

	switch e.Type {
	case "weight":
		switch {
		case e.WeightG != nil && e.WeightKg != nil:
			return normalization.VitalSign{}, errors.New("give exactly one of weightG or weightKg — the unit the user named — not both")
		case e.WeightG != nil:
			v.Value = float64(*e.WeightG) / 1000
		case e.WeightKg != nil:
			v.Value = roundTo(*e.WeightKg, 3)
		default:
			return normalization.VitalSign{}, errors.New("weight needs weightG or weightKg")
		}
		if v.Value < 0.3 || v.Value > 300 {
			return normalization.VitalSign{}, fmt.Errorf("weight must be 0.3..300 kg (300..300000 g), got %g kg", v.Value)
		}
		v.Unit = unitKg
	case "height":
		if e.HeightCm == nil {
			return normalization.VitalSign{}, errors.New("height needs heightCm")
		}
		v.Value, v.Unit = roundTo(*e.HeightCm, 1), unitCm
		if v.Value < 20 || v.Value > 250 {
			return normalization.VitalSign{}, fmt.Errorf("heightCm must be 20..250, got %g", v.Value)
		}
	case "temperature":
		if e.TemperatureC == nil {
			return normalization.VitalSign{}, errors.New("temperature needs temperatureC")
		}
		v.Value, v.Unit = roundTo(*e.TemperatureC, 1), unitC
		if v.Value < 30 || v.Value > 45 {
			return normalization.VitalSign{}, fmt.Errorf("temperatureC must be 30..45, got %g", v.Value)
		}
	case "pulse":
		if e.PulseBpm == nil {
			return normalization.VitalSign{}, errors.New("pulse needs pulseBpm")
		}
		v.Value, v.Unit = float64(*e.PulseBpm), unitBpm
		if *e.PulseBpm < 20 || *e.PulseBpm > 250 {
			return normalization.VitalSign{}, fmt.Errorf("pulseBpm must be 20..250, got %d", *e.PulseBpm)
		}
	case "blood_pressure":
		if e.Systolic == nil || e.Diastolic == nil {
			return normalization.VitalSign{}, errors.New("blood_pressure needs both systolic and diastolic")
		}
		if *e.Systolic < 50 || *e.Systolic > 260 || *e.Diastolic < 30 || *e.Diastolic > 160 {
			return normalization.VitalSign{}, fmt.Errorf("blood pressure must be 50..260 / 30..160 mmHg, got %d/%d", *e.Systolic, *e.Diastolic)
		}
		if *e.Systolic <= *e.Diastolic {
			return normalization.VitalSign{}, fmt.Errorf("systolic (%d) must be greater than diastolic (%d)", *e.Systolic, *e.Diastolic)
		}
		v.Systolic, v.Diastolic, v.Unit = float64(*e.Systolic), float64(*e.Diastolic), unitMmHg
	}
	return v, nil
}

func roundTo(x float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(x*p) / p
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// findSameVitalSign returns a stored measurement of the same type at the
// same minute with the same value, or nil — the same re-send protection
// the journals have.
func findSameVitalSign(existing []normalization.VitalSign, v normalization.VitalSign) *normalization.VitalSign {
	for i := range existing {
		e := existing[i]
		if e.Type == v.Type && e.MeasuredAt != nil && e.MeasuredAt.Equal(*v.MeasuredAt) &&
			e.Value == v.Value && e.Systolic == v.Systolic && e.Diastolic == v.Diastolic {
			return &existing[i]
		}
	}
	return nil
}

// DeleteVitalSign removes one of userID's self-reported measurements and
// its TimelineEvent. (false, nil) for a missing or someone else's id;
// ErrDocumentVitalSign for one that came from a document.
func (p *Pipeline) DeleteVitalSign(ctx context.Context, userID, id string) (bool, error) {
	v, err := p.vitalSigns.Get(ctx, id, userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("pipeline: delete vital sign: %w", err)
	}
	if !v.IsSelfReported() {
		return false, fmt.Errorf("pipeline: delete vital sign: %w", ErrDocumentVitalSign)
	}
	if err := p.timelineRepo.RemoveBySourceEntity(ctx, selfReportedVitalSignEntity, id); err != nil {
		return false, fmt.Errorf("pipeline: delete vital sign: timeline: %w", err)
	}
	if err := p.vitalSigns.Remove(ctx, id, userID); err != nil {
		return false, fmt.Errorf("pipeline: delete vital sign: %w", err)
	}
	if err := p.rebuildProfileKeepingNutrition(ctx, userID); err != nil {
		return false, fmt.Errorf("pipeline: delete vital sign: rebuild profile: %w", err)
	}
	p.publishJournal(userID, journalbus.KindVitalSigns, journalbus.ActionDeleted, id, "")
	return true, nil
}

// ListVitalSigns returns userID's measurements from every source, newest
// first, optionally of one type and within [from, to]; at most limit, with
// truncated set when more exist. A document vital sign with no date is
// listed only when no range is given (it can't be placed inside one), last.
func (p *Pipeline) ListVitalSigns(ctx context.Context, userID, vitalType string, from, to *time.Time, limit int) (signs []normalization.VitalSign, truncated bool, err error) {
	all, err := p.vitalSigns.ListByUser(ctx, userID)
	if err != nil {
		return nil, false, fmt.Errorf("pipeline: list vital signs: %w", err)
	}
	var result []normalization.VitalSign
	for _, v := range all {
		if vitalType != "" && v.Type != vitalType {
			continue
		}
		if v.MeasuredAt == nil {
			if from == nil && to == nil {
				result = append(result, v)
			}
			continue
		}
		if (from != nil && v.MeasuredAt.Before(*from)) || (to != nil && v.MeasuredAt.After(*to)) {
			continue
		}
		result = append(result, v)
	}
	SortVitalSignsNewestFirst(result)
	if limit > 0 && len(result) > limit {
		return result[:limit], true, nil
	}
	return result, false, nil
}

// SortVitalSignsNewestFirst orders by MeasuredAt descending, undated last,
// id as a stable tie-break.
func SortVitalSignsNewestFirst(signs []normalization.VitalSign) {
	sort.SliceStable(signs, func(i, j int) bool {
		a, b := signs[i].MeasuredAt, signs[j].MeasuredAt
		switch {
		case a == nil && b == nil:
			return signs[i].ID < signs[j].ID
		case a == nil:
			return false
		case b == nil:
			return true
		case !a.Equal(*b):
			return a.After(*b)
		default:
			return signs[i].ID < signs[j].ID
		}
	})
}
