package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// Diaper journal tools (docs/adr/013-diaper-and-sleep-journals.md §3,
// docs/mcp/11-journals.md). Same shape and access rules as feedings.go.

const (
	defaultDiaperListLimit = 50
	maxDiaperListLimit     = 200
)

func registerDiaperTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.log_diaper",
		Description: "Records a baby's diaper changes in the diaper journal — usually called by a parent with subjectId set to the " +
			"baby (requires the caller in the baby's writable_with). One entry per change: \"в 9 мокрый, в 12 покакал\" is two " +
			"entries in one call. type: wet (urine only), dirty (stool only), mixed (both), dry (checked, nothing in it). " +
			"stoolColor (yellow, green, brown, black, red, white) and stoolConsistency (liquid, soft, formed, hard) only for dirty/" +
			"mixed and only if the user said so — never guess a colour from \"обычный\"; leave it empty. A field that doesn't " +
			"belong to the type is rejected. changedAt is the time the user named, not the time of the message. A rash, redness " +
			"or other reaction is not stored here — log it with medical.log_event. Re-sending an identical entry is safe: it " +
			"comes back with duplicate=true.",
	}, logDiaperHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.list_diapers",
		Description: "Shows diaper journal entries for a period, newest first — for \"покажи подгузники за сегодня\" or \"когда " +
			"последний раз меняли\" (limit 1). Display only: one page of entries (cut off by limit, with truncated=true), no totals. " +
			"For any total, count or comparison (\"сколько мокрых за сутки\", \"какого цвета был стул\") use medical.ask instead — " +
			"it computes them exactly over the whole period.",
	}, listDiapersHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.delete_diaper",
		Description: "Deletes one diaper journal entry (to correct a mistake: delete, then log the right one). Idempotent: a " +
			"repeated call, or someone else's/a nonexistent id, returns {\"deleted\": false} rather than an error.",
	}, deleteDiaperHandler(pl, gate, logger))
}

// --- medical.log_diaper ---

type DiaperEntryInput struct {
	Type             string `json:"type" jsonschema:"One of: wet, dirty, mixed, dry."`
	ChangedAt        string `json:"changedAt,omitempty" jsonschema:"When the diaper was changed: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Must not be in the future. Omit only for right now."`
	StoolColor       string `json:"stoolColor,omitempty" jsonschema:"dirty/mixed only, only if stated: yellow, green, brown, black, red or white."`
	StoolConsistency string `json:"stoolConsistency,omitempty" jsonschema:"dirty/mixed only, only if stated: liquid, soft, formed or hard."`
	Note             string `json:"note,omitempty" jsonschema:"Anything that didn't fit the fields, in the user's own words."`
}

type LogDiaperInput struct {
	UserID    string             `json:"userId" jsonschema:"Who is logging."`
	SubjectID string             `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
	Entries   []DiaperEntryInput `json:"entries" jsonschema:"One entry per diaper change (1-20)."`
}

type DiaperOutput struct {
	DiaperID         string `json:"diaperId"`
	Type             string `json:"type"`
	ChangedAt        string `json:"changedAt"`
	StoolColor       string `json:"stoolColor,omitempty"`
	StoolConsistency string `json:"stoolConsistency,omitempty"`
	Note             string `json:"note,omitempty"`
	LoggedBy         string `json:"loggedBy,omitempty"`
}

type LoggedDiaperOutput struct {
	DiaperOutput
	Duplicate bool `json:"duplicate,omitempty"`
}

type LogDiaperOutput struct {
	Entries []LoggedDiaperOutput `json:"entries"`
}

func logDiaperHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[LogDiaperInput, LogDiaperOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in LogDiaperInput) (*mcp.CallToolResult, LogDiaperOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, LogDiaperOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)

		entries := make([]pipeline.DiaperEntry, len(in.Entries))
		for i, e := range in.Entries {
			changed, ok := parseOptionalJournalTime(e.ChangedAt, loc)
			if !ok {
				return nil, LogDiaperOutput{}, mcpError(codeInvalidDiaper, "entries[%d].changedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", i, e.ChangedAt)
			}
			entries[i] = pipeline.DiaperEntry{
				Type: strings.TrimSpace(e.Type), ChangedAt: changed, StoolColor: e.StoolColor, StoolConsistency: e.StoolConsistency, Note: e.Note,
			}
		}

		logged, err := pl.LogDiapers(ctx, subjectID, strings.TrimSpace(in.UserID), entries)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidDiaper) {
				return nil, LogDiaperOutput{}, mcpError(codeInvalidDiaper, "%v", err)
			}
			logger.Error("log_diaper failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, LogDiaperOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := LogDiaperOutput{Entries: make([]LoggedDiaperOutput, len(logged))}
		duplicates := 0
		for i, l := range logged {
			out.Entries[i] = LoggedDiaperOutput{DiaperOutput: diaperOutput(l.Diaper, loc), Duplicate: l.Duplicate}
			if l.Duplicate {
				duplicates++
			}
		}
		logger.Info("log_diaper", "userId", in.UserID, "subjectId", subjectID, "entries", len(logged), "duplicates", duplicates)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, out, nil
	}
}

// --- medical.list_diapers ---

type ListDiapersInput struct {
	UserID    string `json:"userId" jsonschema:"User identifier."`
	SubjectID string `json:"subjectId,omitempty" jsonschema:"Whose journal to show — normally the baby's user_id (e.g. \"kid\"), never a display name. Omit for the caller's own journal."`
	From      string `json:"from" jsonschema:"First day of the period (YYYY-MM-DD), in the baby's local calendar."`
	To        string `json:"to" jsonschema:"Last day of the period (YYYY-MM-DD, inclusive), in the baby's local calendar. For today, pass today's date as both from and to."`
	Type      string `json:"type,omitempty" jsonschema:"Only this diaper type: wet, dirty, mixed or dry."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum entries, newest first. Default 50, max 200."`
}

type ListDiapersOutput struct {
	Entries   []DiaperOutput `json:"entries"`
	Truncated bool           `json:"truncated,omitempty"`
}

func listDiapersHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[ListDiapersInput, ListDiapersOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListDiapersInput) (*mcp.CallToolResult, ListDiapersOutput, error) {
		subjectID, err := gate.resolveSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, ListDiapersOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		from, errFrom := time.ParseInLocation("2006-01-02", in.From, loc)
		to, errTo := time.ParseInLocation("2006-01-02", in.To, loc)
		if errFrom != nil || errTo != nil {
			return nil, ListDiapersOutput{}, mcpError(codeInvalidDiaper, "from and to are required, both YYYY-MM-DD (got %q, %q)", in.From, in.To)
		}
		if to.Before(from) {
			return nil, ListDiapersOutput{}, mcpError(codeInvalidDiaper, "to (%s) is before from (%s)", in.To, in.From)
		}
		diaperType := strings.TrimSpace(in.Type)
		if diaperType != "" && !contains(storage.DiaperTypes, diaperType) {
			return nil, ListDiapersOutput{}, mcpError(codeInvalidDiaper, "type must be one of %s, got %q", strings.Join(storage.DiaperTypes, ", "), in.Type)
		}
		limit := in.Limit
		if limit <= 0 {
			limit = defaultDiaperListLimit
		}
		if limit > maxDiaperListLimit {
			limit = maxDiaperListLimit
		}

		entries, truncated, err := pl.ListDiapers(ctx, subjectID, from, to.AddDate(0, 0, 1).Add(-time.Second), diaperType, limit)
		if err != nil {
			logger.Error("list_diapers failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, ListDiapersOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := ListDiapersOutput{Entries: make([]DiaperOutput, len(entries)), Truncated: truncated}
		for i, d := range entries {
			out.Entries[i] = diaperOutput(d, loc)
		}
		logger.Info("list_diapers", "userId", in.UserID, "subjectId", subjectID, "count", len(out.Entries), "truncated", truncated)
		// Content deliberately left nil — see timeline.go's timelineHandler.
		return nil, out, nil
	}
}

// --- medical.delete_diaper ---

type DeleteDiaperInput struct {
	UserID   string `json:"userId" jsonschema:"User identifier."`
	DiaperID string `json:"diaperId" jsonschema:"Diaper entry identifier, as returned by medical.log_diaper or medical.list_diapers."`
}

type DeleteDiaperOutput struct {
	Deleted bool `json:"deleted"`
}

func deleteDiaperHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[DeleteDiaperInput, DeleteDiaperOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteDiaperInput) (*mcp.CallToolResult, DeleteDiaperOutput, error) {
		if err := gate.requireUser(in.UserID); err != nil {
			return nil, DeleteDiaperOutput{}, err
		}
		id := strings.TrimSpace(in.DiaperID)
		if id == "" {
			return nil, DeleteDiaperOutput{}, mcpError(codeInvalidDiaper, "diaperId is required")
		}
		for _, owner := range gate.resolveWritableOwnersToTry(strings.TrimSpace(in.UserID)) {
			deleted, err := pl.DeleteDiaper(ctx, owner, id)
			if err != nil {
				logger.Error("delete_diaper failed", "userId", in.UserID, "diaperId", id, "error", err)
				return nil, DeleteDiaperOutput{}, mcpError(codeStorageError, "%v", err)
			}
			if deleted {
				logger.Info("delete_diaper", "userId", in.UserID, "ownerId", owner, "diaperId", id)
				return nil, DeleteDiaperOutput{Deleted: true}, nil
			}
		}
		logger.Info("delete_diaper", "userId", in.UserID, "diaperId", id, "deleted", false)
		return nil, DeleteDiaperOutput{Deleted: false}, nil
	}
}

func diaperOutput(d storage.Diaper, loc *time.Location) DiaperOutput {
	out := DiaperOutput{
		DiaperID: d.ID, Type: d.Type, ChangedAt: d.ChangedAt.In(loc).Format("2006-01-02 15:04"),
		StoolColor: d.StoolColor, StoolConsistency: d.StoolConsistency, Note: d.Note,
	}
	// loggedBy only when someone other than the owner wrote it ("кто менял").
	if d.LoggedBy != d.UserID {
		out.LoggedBy = d.LoggedBy
	}
	return out
}
