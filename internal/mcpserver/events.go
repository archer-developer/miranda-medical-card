package mcpserver

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
)

func registerEventTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "medical.log_event",
		Description: "Records a medical fact the user reported directly in conversation, with no source document (e.g. 'headache, took ibuprofen'). Pass the text exactly as the user said it, without trying to parse it into parts yourself — categorization and medication/dose extraction are done by the service. Not for fetal movements on their own (\"толкается\", \"шевеления в 12:25\") — those go to medical.log_fetal_movements — nor for a baby's feedings (\"покормила смесью 120\") — those go to medical.log_feeding — nor for a baby's diaper changes (\"поменяли подгузник, какашка\") — those go to medical.log_diaper — nor for a baby's sleep (\"уснул\", \"проснулся\") — that goes to medical.log_sleep / medical.finish_sleep; a symptom reported alongside any of these (a rash after a new food, diaper rash, vomiting, restless sleep with a fever) still comes here. A bare measurement (weight, temperature, blood pressure) goes to medical.log_vital_signs instead. With subjectId, records into another household member's card — only if they listed the caller in writable_with (e.g. a parent logging a child's temperature).",
	}, logEventHandler(pl, gate, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "medical.delete_event",
		Description: "Deletes a self-reported event (and its associated Timeline entries) — the caller's own, or one in the card of a household member who listed the caller in writable_with. Idempotent: calling it again, or for someone else's/a nonexistent eventId, both return {\"deleted\": false} rather than an error.",
	}, deleteEventHandler(pl, gate, logger))
}

// --- medical.log_event ---

type LogEventInput struct {
	UserID     string `json:"userId" jsonschema:"User identifier."`
	SubjectID  string `json:"subjectId,omitempty" jsonschema:"Whose card to record into, if not the caller's own — that household member's user_id (e.g. \"kid\"), never a display name. Requires the caller to be in their writable_with. Omit for the caller's own card."`
	Text       string `json:"text" jsonschema:"The event's text in natural language, exactly as the user reported it."`
	OccurredAt string `json:"occurredAt,omitempty" jsonschema:"When the event happened (RFC 3339, with offset). Must not be in the future. Defaults to the time of the call — omit it for something happening now."`
}

type MedicationIntakeOutput struct {
	DrugName   string  `json:"drugName"`
	DoseAmount float64 `json:"doseAmount,omitempty"`
	DoseUnit   string  `json:"doseUnit,omitempty"`
}

// LoggedPlannedActionOutput mirrors docs/mcp/07-events.md §3's plannedAction
// response object — see PlannedActionOutput (planned_actions.go) for the
// read-tool's fuller shape; this one is intentionally smaller (no status/
// overdue — an action is always freshly pending the moment it's logged).
type LoggedPlannedActionOutput struct {
	PlannedActionID string `json:"plannedActionId"`
	Type            string `json:"type"`
	Description     string `json:"description"`
	DueDateFrom     string `json:"dueDateFrom,omitempty"`
	DueDateTo       string `json:"dueDateTo,omitempty"`
}

type LogEventOutput struct {
	EventID          string                     `json:"eventId"`
	Status           string                     `json:"status"`
	Category         string                     `json:"category,omitempty"`
	TimelineEventIDs []string                   `json:"timelineEventIds"`
	MedicationIntake *MedicationIntakeOutput    `json:"medicationIntake,omitempty"`
	PlannedAction    *LoggedPlannedActionOutput `json:"plannedAction,omitempty"`
}

// maxOccurredAtSkew tolerates clock skew and "in a minute" rounding between
// the caller and this service before an occurredAt counts as in the future.
const maxOccurredAtSkew = time.Hour

func logEventHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[LogEventInput, LogEventOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in LogEventInput) (*mcp.CallToolResult, LogEventOutput, error) {
		// writable_with, not shared_with: read access never grants write
		// access (docs/adr/011-journals.md §3).
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, LogEventOutput{}, err
		}
		if strings.TrimSpace(in.Text) == "" {
			return nil, LogEventOutput{}, mcpError(codeInvalidEvent, "text must not be empty")
		}

		var occurredAt *time.Time
		if in.OccurredAt != "" {
			t, err := time.Parse(time.RFC3339, in.OccurredAt)
			if err != nil {
				return nil, LogEventOutput{}, mcpError(codeInvalidEvent, "occurredAt must be RFC3339, got %q", in.OccurredAt)
			}
			// A self-reported event is something that already happened. A
			// future occurredAt is the caller's date arithmetic gone wrong —
			// found in production: a note logged 2026-10-01 arrived dated
			// 2026-12-11, then sat outside every "today"/"this week" timeline
			// query. Refused (not clamped) so the caller notices and retries
			// with the right date, or omits it for "now".
			if t.After(time.Now().Add(maxOccurredAtSkew)) {
				return nil, LogEventOutput{}, mcpError(codeInvalidEvent, "occurredAt %s is in the future — it must be when the event already happened; omit it to mean now", in.OccurredAt)
			}
			occurredAt = &t
		}

		result, err := pl.LogEvent(ctx, subjectID, in.Text, occurredAt)
		if err != nil {
			logger.Error("log_event failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, LogEventOutput{}, mcpError(codeStorageError, "%v", err)
		}

		out := LogEventOutput{EventID: result.EventID, Status: result.Status, Category: result.Category, TimelineEventIDs: result.TimelineEventIDs}
		if result.MedicationIntake != nil {
			out.MedicationIntake = &MedicationIntakeOutput{
				DrugName: result.MedicationIntake.DrugName, DoseAmount: result.MedicationIntake.DoseAmount, DoseUnit: result.MedicationIntake.DoseUnit,
			}
		}
		if result.PlannedAction != nil {
			out.PlannedAction = &LoggedPlannedActionOutput{
				PlannedActionID: result.PlannedAction.PlannedActionID, Type: result.PlannedAction.Type,
				Description: result.PlannedAction.Description,
				DueDateFrom: formatOptionalDate(result.PlannedAction.DueDateFrom), DueDateTo: formatOptionalDate(result.PlannedAction.DueDateTo),
			}
		}
		logger.Info("log_event", "userId", in.UserID, "subjectId", subjectID, "eventId", out.EventID, "category", out.Category)
		// Content deliberately left nil so the MCP SDK serializes the full
		// out (category, medicationIntake, timelineEventIds) as Content
		// instead of a hand-built "Logged. eventId: ..." summary that would
		// hide everything else from Miranda, which only reads Content, not
		// StructuredContent — see documents.go's listDocumentsHandler and
		// docs/adr/002-structured-profile-response.md.
		return nil, out, nil
	}
}

// --- medical.delete_event ---

type DeleteEventInput struct {
	UserID  string `json:"userId" jsonschema:"User identifier."`
	EventID string `json:"eventId" jsonschema:"Event identifier."`
}

type DeleteEventOutput struct {
	Deleted bool `json:"deleted"`
}

func deleteEventHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[DeleteEventInput, DeleteEventOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteEventInput) (*mcp.CallToolResult, DeleteEventOutput, error) {
		if err := gate.requireUser(in.UserID); err != nil {
			return nil, DeleteEventOutput{}, err
		}
		if strings.TrimSpace(in.EventID) == "" {
			return nil, DeleteEventOutput{}, mcpError(codeInvalidEvent, "eventId is required")
		}

		// The caller's own card first, then every card whose writable_with
		// names it — DeleteEvent is owner-scoped and reports (false, nil)
		// for an event it doesn't own, so trying in order is safe.
		deleted := false
		for _, owner := range gate.resolveWritableOwnersToTry(strings.TrimSpace(in.UserID)) {
			ok, err := pl.DeleteEvent(ctx, owner, in.EventID)
			if err != nil {
				logger.Error("delete_event failed", "userId", in.UserID, "ownerId", owner, "eventId", in.EventID, "error", err)
				return nil, DeleteEventOutput{}, mcpError(codeStorageError, "%v", err)
			}
			if ok {
				deleted = true
				break
			}
		}

		logger.Info("delete_event", "userId", in.UserID, "eventId", in.EventID, "deleted", deleted)
		out := DeleteEventOutput{Deleted: deleted}
		// Content deliberately left nil — see logEventHandler above.
		return nil, out, nil
	}
}
