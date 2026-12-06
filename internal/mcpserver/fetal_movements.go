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

// Fetal-movement journal tools (docs/adr/011-journals.md §6, docs/mcp/11-journals.md).
// Write tools resolve subjectId through writable_with, the read tool
// through shared_with, exactly like every other read tool.

const (
	defaultFetalMovementListLimit = 50
	maxFetalMovementListLimit     = 200
)

func registerFetalMovementTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.log_fetal_movements",
		Description: "Records fetal movements in the pregnancy journal. Use it — not medical.log_event — whenever the user only reports " +
			"movements (\"толкается\", \"шевеления в 12:25\", \"10 шевелений за 2 часа\"). One entry per time the user named: " +
			"\"шевеления в 13:12 и 13:57\" is two entries in one call. occurredAt is the time the user named, not the time of the " +
			"message — omit it only when the user means right now. count only if the user stated a number; a bare mention " +
			"(\"толкается\") is one episode: leave count empty, never estimate it. windowMinutes only for a stated duration " +
			"(\"за 2 часа\" = 120). note is for the user's own qualifiers (\"интенсивные\", \"икота\"). If the user also reports a " +
			"symptom or a worry (pain, \"почти не шевелится\"), log that separately with medical.log_event. Re-sending an identical " +
			"entry is safe: it comes back with duplicate=true instead of being stored twice. With subjectId, writes to another " +
			"household member's journal — only if they listed the caller in writable_with.",
	}, logFetalMovementsHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.list_fetal_movements",
		Description: "Shows fetal-movement journal entries for a period, newest first — for \"покажи шевеления за сегодня\" or " +
			"\"когда последний раз толкался\" (limit 1). Display only: it returns one page of entries (cut off by limit, with " +
			"truncated=true) and no totals. For any count, sum, average, gap or comparison (\"сколько шевелений\", \"самый долгий " +
			"перерыв\", \"меньше, чем вчера?\") use medical.ask instead — it computes them exactly over the whole period, which " +
			"adding up a page of entries cannot.",
	}, listFetalMovementsHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.delete_fetal_movements",
		Description: "Deletes one fetal-movement journal entry (to correct a mistake: delete, then log the right one). Idempotent: " +
			"a repeated call, or someone else's/a nonexistent id, returns {\"deleted\": false} rather than an error.",
	}, deleteFetalMovementsHandler(pl, gate, logger))
}

// --- medical.log_fetal_movements ---

type FetalMovementEntryInput struct {
	OccurredAt    string `json:"occurredAt,omitempty" jsonschema:"When the movements happened: local time YYYY-MM-DDTHH:MM (in the subject's own timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Must not be in the future. Omit only for right now."`
	Count         *int   `json:"count,omitempty" jsonschema:"Number of movements, only if the user stated one. Integer. Omit for a bare mention (one episode). 0 only together with windowMinutes (\"none in 2 hours\")."`
	WindowMinutes *int   `json:"windowMinutes,omitempty" jsonschema:"Length of the counting window in minutes, only if the user stated one (\"за 2 часа\" = 120). Integer."`
	Note          string `json:"note,omitempty" jsonschema:"The user's own qualifiers, e.g. \"интенсивные\", \"икота\". Not for symptoms — those go to medical.log_event."`
}

type LogFetalMovementsInput struct {
	UserID    string                    `json:"userId" jsonschema:"Who is logging."`
	SubjectID string                    `json:"subjectId,omitempty" jsonschema:"Whose journal to write to, if not the caller's own — that household member's user_id (e.g. \"anna\"), never a display name. Requires the caller to be in their writable_with. Omit for the caller's own journal."`
	Entries   []FetalMovementEntryInput `json:"entries" jsonschema:"One entry per time the user named (1-50)."`
}

type FetalMovementOutput struct {
	FetalMovementID string `json:"fetalMovementId"`
	OccurredAt      string `json:"occurredAt"`
	Count           *int   `json:"count,omitempty"`
	WindowMinutes   *int   `json:"windowMinutes,omitempty"`
	Note            string `json:"note,omitempty"`
	LoggedBy        string `json:"loggedBy,omitempty"`
}

type LoggedFetalMovementOutput struct {
	FetalMovementOutput
	Duplicate bool `json:"duplicate,omitempty"`
}

type LogFetalMovementsOutput struct {
	Entries []LoggedFetalMovementOutput `json:"entries"`
}

func logFetalMovementsHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[LogFetalMovementsInput, LogFetalMovementsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in LogFetalMovementsInput) (*mcp.CallToolResult, LogFetalMovementsOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, LogFetalMovementsOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)

		entries := make([]pipeline.FetalMovementEntry, len(in.Entries))
		for i, e := range in.Entries {
			entries[i] = pipeline.FetalMovementEntry{Count: e.Count, WindowMinutes: e.WindowMinutes, Note: e.Note}
			if e.OccurredAt != "" {
				t, ok := parseJournalTime(e.OccurredAt, loc)
				if !ok {
					return nil, LogFetalMovementsOutput{}, mcpError(codeInvalidFetalMovements, "entries[%d].occurredAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", i, e.OccurredAt)
				}
				entries[i].OccurredAt = &t
			}
		}

		logged, err := pl.LogFetalMovements(ctx, subjectID, strings.TrimSpace(in.UserID), entries)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidFetalMovement) {
				return nil, LogFetalMovementsOutput{}, mcpError(codeInvalidFetalMovements, "%v", err)
			}
			logger.Error("log_fetal_movements failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, LogFetalMovementsOutput{}, mcpError(codeStorageError, "%v", err)
		}

		out := LogFetalMovementsOutput{Entries: make([]LoggedFetalMovementOutput, len(logged))}
		duplicates := 0
		for i, l := range logged {
			out.Entries[i] = LoggedFetalMovementOutput{FetalMovementOutput: fetalMovementOutput(l.Movement, loc), Duplicate: l.Duplicate}
			if l.Duplicate {
				duplicates++
			}
		}
		logger.Info("log_fetal_movements", "userId", in.UserID, "subjectId", subjectID, "entries", len(logged), "duplicates", duplicates)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, out, nil
	}
}

// --- medical.list_fetal_movements ---

type ListFetalMovementsInput struct {
	UserID    string `json:"userId" jsonschema:"User identifier."`
	SubjectID string `json:"subjectId,omitempty" jsonschema:"Whose journal to show, if not the caller's own — that household member's user_id (e.g. \"anna\"), never a display name. Omit for the caller's own journal."`
	From      string `json:"from" jsonschema:"First day of the period (YYYY-MM-DD), in the subject's local calendar."`
	To        string `json:"to" jsonschema:"Last day of the period (YYYY-MM-DD, inclusive), in the subject's local calendar. For today, pass today's date as both from and to."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum entries, newest first. Default 50, max 200."`
}

type ListFetalMovementsOutput struct {
	Entries   []FetalMovementOutput `json:"entries"`
	Truncated bool                  `json:"truncated,omitempty"`
}

func listFetalMovementsHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[ListFetalMovementsInput, ListFetalMovementsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListFetalMovementsInput) (*mcp.CallToolResult, ListFetalMovementsOutput, error) {
		subjectID, err := gate.resolveSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, ListFetalMovementsOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)

		// Unlike medical.timeline's UTC dates, from/to here are local
		// calendar days: "за сегодня" must be the subject's day, or an
		// entry at 01:30 Minsk time would land on yesterday.
		from, errFrom := time.ParseInLocation("2006-01-02", in.From, loc)
		to, errTo := time.ParseInLocation("2006-01-02", in.To, loc)
		if errFrom != nil || errTo != nil {
			return nil, ListFetalMovementsOutput{}, mcpError(codeInvalidFetalMovements, "from and to are required, both YYYY-MM-DD (got %q, %q)", in.From, in.To)
		}
		if to.Before(from) {
			return nil, ListFetalMovementsOutput{}, mcpError(codeInvalidFetalMovements, "to (%s) is before from (%s)", in.To, in.From)
		}
		end := to.AddDate(0, 0, 1).Add(-time.Second)

		limit := in.Limit
		if limit <= 0 {
			limit = defaultFetalMovementListLimit
		}
		if limit > maxFetalMovementListLimit {
			limit = maxFetalMovementListLimit
		}

		entries, truncated, err := pl.ListFetalMovements(ctx, subjectID, from, end, limit)
		if err != nil {
			logger.Error("list_fetal_movements failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, ListFetalMovementsOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := ListFetalMovementsOutput{Entries: make([]FetalMovementOutput, len(entries)), Truncated: truncated}
		for i, m := range entries {
			out.Entries[i] = fetalMovementOutput(m, loc)
		}
		logger.Info("list_fetal_movements", "userId", in.UserID, "subjectId", subjectID, "count", len(out.Entries), "truncated", truncated)
		// Content deliberately left nil — see timeline.go's timelineHandler.
		return nil, out, nil
	}
}

// --- medical.delete_fetal_movements ---

type DeleteFetalMovementsInput struct {
	UserID          string `json:"userId" jsonschema:"User identifier."`
	FetalMovementID string `json:"fetalMovementId" jsonschema:"Journal entry identifier, as returned by medical.log_fetal_movements or medical.list_fetal_movements."`
}

type DeleteFetalMovementsOutput struct {
	Deleted bool `json:"deleted"`
}

func deleteFetalMovementsHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[DeleteFetalMovementsInput, DeleteFetalMovementsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteFetalMovementsInput) (*mcp.CallToolResult, DeleteFetalMovementsOutput, error) {
		if err := gate.requireUser(in.UserID); err != nil {
			return nil, DeleteFetalMovementsOutput{}, err
		}
		id := strings.TrimSpace(in.FetalMovementID)
		if id == "" {
			return nil, DeleteFetalMovementsOutput{}, mcpError(codeInvalidFetalMovements, "fetalMovementId is required")
		}
		for _, owner := range gate.resolveWritableOwnersToTry(strings.TrimSpace(in.UserID)) {
			deleted, err := pl.DeleteFetalMovement(ctx, owner, id)
			if err != nil {
				logger.Error("delete_fetal_movements failed", "userId", in.UserID, "fetalMovementId", id, "error", err)
				return nil, DeleteFetalMovementsOutput{}, mcpError(codeStorageError, "%v", err)
			}
			if deleted {
				logger.Info("delete_fetal_movements", "userId", in.UserID, "ownerId", owner, "fetalMovementId", id)
				return nil, DeleteFetalMovementsOutput{Deleted: true}, nil
			}
		}
		logger.Info("delete_fetal_movements", "userId", in.UserID, "fetalMovementId", id, "deleted", false)
		return nil, DeleteFetalMovementsOutput{Deleted: false}, nil
	}
}

// --- helpers ---

func subjectLocation(locations map[string]*time.Location, subjectID string) *time.Location {
	if l, ok := locations[subjectID]; ok && l != nil {
		return l
	}
	return time.UTC
}

// journalLocalLayouts are the offset-less forms parseJournalTime accepts,
// read as the subject's local wall-clock time. Accepting these (not just
// RFC 3339) is deliberate: in the migrated data the caller most often got
// the time wrong by not passing the one the user named at all (70 of 367
// notes), and asking it to also compute a UTC offset only adds a second
// way to get it wrong.
var journalLocalLayouts = []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04"}

func parseJournalTime(s string, loc *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	for _, layout := range journalLocalLayouts {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// parseOptionalJournalTime parses value as the subject's local time; the
// zero value means "not given".
func parseOptionalJournalTime(value string, loc *time.Location) (*time.Time, bool) {
	if value == "" {
		return nil, true
	}
	t, ok := parseJournalTime(value, loc)
	if !ok {
		return nil, false
	}
	return &t, true
}

func fetalMovementOutput(m storage.FetalMovement, loc *time.Location) FetalMovementOutput {
	out := FetalMovementOutput{
		FetalMovementID: m.ID, OccurredAt: m.OccurredAt.In(loc).Format("2006-01-02 15:04"),
		Count: m.Count, WindowMinutes: m.WindowMinutes, Note: m.Note,
	}
	// loggedBy only when someone else wrote it — the common case (the
	// owner herself) is noise in every row.
	if m.LoggedBy != m.UserID {
		out.LoggedBy = m.LoggedBy
	}
	return out
}
