package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
)

// Self-reported vital sign tools (docs/adr/012-self-reported-vital-signs.md,
// docs/mcp/12-vital-signs.md). Writes go through writable_with, reads
// through shared_with, like the journals — but unlike them these are
// medical records: they reach the Timeline and the Profile, and
// list_vital_signs returns the whole history in one answer.

const (
	defaultVitalSignListLimit = 100
	maxVitalSignListLimit     = 500
)

var vitalSignTypes = []string{"weight", "height", "temperature", "pulse", "blood_pressure"}

func registerVitalSignTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.log_vital_signs",
		Description: "Records measurements the user reports — weight, height, temperature, pulse, blood pressure (e.g. \"Женя весит " +
			"3650\", \"давление 130 на 85\") — as vital signs, so they appear in the profile and in the history of that measurement. " +
			"Use it instead of medical.log_event for a bare measurement; a symptom reported with it (\"температура 38, вялый\") " +
			"still also goes to medical.log_event. Fixed units, never convert: weight → weightG if the user said grams (\"3650\", " +
			"\"3650 г\") or weightKg if kilograms (\"82.5 кг\") — exactly one of them; height → heightCm; temperature → " +
			"temperatureC; pulse → pulseBpm; blood_pressure → systolic and diastolic. measuredAt is when it was measured, not when " +
			"the user said it — a date alone (YYYY-MM-DD) is fine when only the day is known. With subjectId, records into another " +
			"household member's card (e.g. a parent weighing the baby) — requires the caller in their writable_with. Re-sending an " +
			"identical measurement is safe: it comes back with duplicate=true. To fix a wrong one: medical.delete_vital_sign, then " +
			"log the right value.",
	}, logVitalSignsHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.list_vital_signs",
		Description: "Returns the measurement history — from documents and from the user's own records — newest first, optionally " +
			"of one type and within a period (e.g. every weight since birth). Data only: fine for showing or comparing a few " +
			"measurements; for computed dynamics (\"сколько набрал за неделю\", \"в среднем в сутки\") or whether it's normal, use " +
			"medical.ask.",
	}, listVitalSignsHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.delete_vital_sign",
		Description: "Deletes one measurement the user entered (to fix a mistake: delete, then log the right value). A measurement " +
			"from a document can't be deleted on its own — that is an error; it goes away only with its document. Idempotent for " +
			"user-entered ones: a repeated call, or someone else's/a nonexistent id, returns {\"deleted\": false}.",
	}, deleteVitalSignHandler(pl, gate, logger))
}

// --- medical.log_vital_signs ---

type VitalSignEntryInput struct {
	Type         string   `json:"type" jsonschema:"One of: weight, height, temperature, pulse, blood_pressure."`
	MeasuredAt   string   `json:"measuredAt,omitempty" jsonschema:"When it was measured: YYYY-MM-DD (day only), YYYY-MM-DDTHH:MM (local time in the person's timezone), or RFC 3339 with an offset. Must not be in the future. Omit only for right now."`
	WeightG      *int     `json:"weightG,omitempty" jsonschema:"weight in grams, integer — when the user gave grams (\"3650\", \"3650 г\"). Exactly one of weightG/weightKg."`
	WeightKg     *float64 `json:"weightKg,omitempty" jsonschema:"weight in kilograms — when the user gave kilograms (\"82.5 кг\"). Exactly one of weightG/weightKg."`
	HeightCm     *float64 `json:"heightCm,omitempty" jsonschema:"height in centimetres."`
	TemperatureC *float64 `json:"temperatureC,omitempty" jsonschema:"body temperature in °C."`
	PulseBpm     *int     `json:"pulseBpm,omitempty" jsonschema:"pulse, beats per minute, integer."`
	Systolic     *int     `json:"systolic,omitempty" jsonschema:"blood_pressure: systolic, mmHg, integer."`
	Diastolic    *int     `json:"diastolic,omitempty" jsonschema:"blood_pressure: diastolic, mmHg, integer."`
	Note         string   `json:"note,omitempty" jsonschema:"Context in the user's words, e.g. \"после кормления\", \"у педиатра\"."`
}

type LogVitalSignsInput struct {
	UserID    string                `json:"userId" jsonschema:"Who is logging."`
	SubjectID string                `json:"subjectId,omitempty" jsonschema:"Whose card, if not the caller's own — that household member's user_id (e.g. \"eugene\"), never a display name. Requires the caller in their writable_with."`
	Entries   []VitalSignEntryInput `json:"entries" jsonschema:"One entry per measurement (1-20)."`
}

type VitalSignOutput struct {
	VitalSignID string   `json:"vitalSignId"`
	Type        string   `json:"type"`
	Value       *float64 `json:"value,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	Systolic    *float64 `json:"systolic,omitempty"`
	Diastolic   *float64 `json:"diastolic,omitempty"`
	MeasuredAt  string   `json:"measuredAt,omitempty"`
	// Source is "document" or "self_reported".
	Source     string `json:"source"`
	DocumentID string `json:"documentId,omitempty"`
	LoggedBy   string `json:"loggedBy,omitempty"`
	Note       string `json:"note,omitempty"`
}

type LoggedVitalSignOutput struct {
	VitalSignOutput
	Duplicate bool `json:"duplicate,omitempty"`
}

type LogVitalSignsOutput struct {
	Entries []LoggedVitalSignOutput `json:"entries"`
}

func logVitalSignsHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[LogVitalSignsInput, LogVitalSignsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in LogVitalSignsInput) (*mcp.CallToolResult, LogVitalSignsOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, LogVitalSignsOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		entries := make([]pipeline.VitalSignEntry, len(in.Entries))
		for i, e := range in.Entries {
			entries[i] = pipeline.VitalSignEntry{
				Type: strings.TrimSpace(e.Type), WeightG: e.WeightG, WeightKg: e.WeightKg, HeightCm: e.HeightCm,
				TemperatureC: e.TemperatureC, PulseBpm: e.PulseBpm, Systolic: e.Systolic, Diastolic: e.Diastolic, Note: e.Note,
			}
			if e.MeasuredAt != "" {
				t, ok := parseMeasuredAt(e.MeasuredAt, loc)
				if !ok {
					return nil, LogVitalSignsOutput{}, mcpError(codeInvalidVitalSign, "entries[%d].measuredAt must be YYYY-MM-DD, YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", i, e.MeasuredAt)
				}
				entries[i].MeasuredAt = &t
			}
		}

		logged, err := pl.LogVitalSigns(ctx, subjectID, strings.TrimSpace(in.UserID), entries)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidVitalSign) {
				return nil, LogVitalSignsOutput{}, mcpError(codeInvalidVitalSign, "%v", err)
			}
			logger.Error("log_vital_signs failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, LogVitalSignsOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := LogVitalSignsOutput{Entries: make([]LoggedVitalSignOutput, len(logged))}
		for i, l := range logged {
			out.Entries[i] = LoggedVitalSignOutput{VitalSignOutput: vitalSignOutput(l.VitalSign, loc), Duplicate: l.Duplicate}
		}
		logger.Info("log_vital_signs", "userId", in.UserID, "subjectId", subjectID, "entries", len(logged))
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, out, nil
	}
}

// parseMeasuredAt is parseJournalTime plus a bare date (local midnight) —
// a weighing at the pediatrician is often known to the day only.
func parseMeasuredAt(s string, loc *time.Location) (time.Time, bool) {
	if t, ok := parseJournalTime(s, loc); ok {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), loc); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// --- medical.list_vital_signs ---

type ListVitalSignsInput struct {
	UserID    string `json:"userId" jsonschema:"User identifier."`
	SubjectID string `json:"subjectId,omitempty" jsonschema:"Whose history, if not the caller's own — that household member's user_id, never a display name."`
	Type      string `json:"type,omitempty" jsonschema:"Only this type: weight, height, temperature, pulse or blood_pressure. Omit for all."`
	From      string `json:"from,omitempty" jsonschema:"Only measurements on or after this day (YYYY-MM-DD, the person's local calendar)."`
	To        string `json:"to,omitempty" jsonschema:"Only measurements on or before this day (YYYY-MM-DD, inclusive)."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum measurements, newest first. Default 100, max 500."`
}

type ListVitalSignsOutput struct {
	Entries   []VitalSignOutput `json:"entries"`
	Truncated bool              `json:"truncated,omitempty"`
}

func listVitalSignsHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[ListVitalSignsInput, ListVitalSignsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListVitalSignsInput) (*mcp.CallToolResult, ListVitalSignsOutput, error) {
		subjectID, err := gate.resolveSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, ListVitalSignsOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		vitalType := strings.TrimSpace(in.Type)
		if vitalType != "" && !contains(vitalSignTypes, vitalType) {
			return nil, ListVitalSignsOutput{}, mcpError(codeInvalidVitalSign, "type must be one of %s, got %q", strings.Join(vitalSignTypes, ", "), in.Type)
		}
		var from, to *time.Time
		if in.From != "" {
			t, err := time.ParseInLocation("2006-01-02", in.From, loc)
			if err != nil {
				return nil, ListVitalSignsOutput{}, mcpError(codeInvalidVitalSign, "from must be YYYY-MM-DD, got %q", in.From)
			}
			from = &t
		}
		if in.To != "" {
			t, err := time.ParseInLocation("2006-01-02", in.To, loc)
			if err != nil {
				return nil, ListVitalSignsOutput{}, mcpError(codeInvalidVitalSign, "to must be YYYY-MM-DD, got %q", in.To)
			}
			end := t.AddDate(0, 0, 1).Add(-time.Second)
			to = &end
		}
		limit := in.Limit
		if limit <= 0 {
			limit = defaultVitalSignListLimit
		}
		if limit > maxVitalSignListLimit {
			limit = maxVitalSignListLimit
		}

		signs, truncated, err := pl.ListVitalSigns(ctx, subjectID, vitalType, from, to, limit)
		if err != nil {
			logger.Error("list_vital_signs failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, ListVitalSignsOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := ListVitalSignsOutput{Entries: make([]VitalSignOutput, len(signs)), Truncated: truncated}
		for i, v := range signs {
			out.Entries[i] = vitalSignOutput(v, loc)
		}
		logger.Info("list_vital_signs", "userId", in.UserID, "subjectId", subjectID, "count", len(out.Entries))
		// Content deliberately left nil — see timeline.go's timelineHandler.
		return nil, out, nil
	}
}

// --- medical.delete_vital_sign ---

type DeleteVitalSignInput struct {
	UserID      string `json:"userId" jsonschema:"User identifier."`
	VitalSignID string `json:"vitalSignId" jsonschema:"Measurement identifier, from medical.log_vital_signs or medical.list_vital_signs."`
}

type DeleteVitalSignOutput struct {
	Deleted bool `json:"deleted"`
}

func deleteVitalSignHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[DeleteVitalSignInput, DeleteVitalSignOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteVitalSignInput) (*mcp.CallToolResult, DeleteVitalSignOutput, error) {
		if err := gate.requireUser(in.UserID); err != nil {
			return nil, DeleteVitalSignOutput{}, err
		}
		id := strings.TrimSpace(in.VitalSignID)
		if id == "" {
			return nil, DeleteVitalSignOutput{}, mcpError(codeInvalidVitalSign, "vitalSignId is required")
		}
		for _, owner := range gate.resolveWritableOwnersToTry(strings.TrimSpace(in.UserID)) {
			deleted, err := pl.DeleteVitalSign(ctx, owner, id)
			if errors.Is(err, pipeline.ErrDocumentVitalSign) {
				return nil, DeleteVitalSignOutput{}, mcpError(codeInvalidVitalSign, "this measurement comes from a document and can't be deleted on its own — it goes away only with its document (or is replaced by reprocessing it)")
			}
			if err != nil {
				logger.Error("delete_vital_sign failed", "userId", in.UserID, "vitalSignId", id, "error", err)
				return nil, DeleteVitalSignOutput{}, mcpError(codeStorageError, "%v", err)
			}
			if deleted {
				logger.Info("delete_vital_sign", "userId", in.UserID, "ownerId", owner, "vitalSignId", id)
				return nil, DeleteVitalSignOutput{Deleted: true}, nil
			}
		}
		logger.Info("delete_vital_sign", "userId", in.UserID, "vitalSignId", id, "deleted", false)
		return nil, DeleteVitalSignOutput{Deleted: false}, nil
	}
}

func vitalSignOutput(v normalization.VitalSign, loc *time.Location) VitalSignOutput {
	out := VitalSignOutput{VitalSignID: v.ID, Type: v.Type, Unit: v.Unit, DocumentID: v.DocumentID, Note: v.Note, Source: normalization.VitalSignSourceDocument}
	if v.IsSelfReported() {
		out.Source, out.LoggedBy = normalization.VitalSignSourceSelfReported, v.LoggedBy
	}
	if v.Type == "blood_pressure" {
		sys, dia := v.Systolic, v.Diastolic
		out.Systolic, out.Diastolic = &sys, &dia
	} else {
		value := v.Value
		out.Value = &value
	}
	if v.MeasuredAt != nil {
		local := v.MeasuredAt.In(loc)
		// A date-only measurement is stored at local midnight; show it as
		// a date rather than a misleading "00:00".
		if local.Hour() == 0 && local.Minute() == 0 {
			out.MeasuredAt = local.Format("2006-01-02")
		} else {
			out.MeasuredAt = local.Format("2006-01-02 15:04")
		}
	}
	return out
}
