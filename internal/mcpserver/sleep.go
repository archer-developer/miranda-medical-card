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

// Sleep journal tools (docs/adr/013-diaper-and-sleep-journals.md §4,
// docs/mcp/11-journals.md). Same shape and access rules as feedings.go,
// plus medical.finish_sleep for the open-sleep flow.

const (
	defaultSleepListLimit = 50
	maxSleepListLimit     = 200
)

func registerSleepTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.log_sleep",
		Description: "Records a baby's sleep in the sleep journal — usually called by a parent with subjectId set to the baby " +
			"(requires the caller in the baby's writable_with). type is nap (daytime sleep), night (night sleep) or auto — " +
			"use nap/night when the user names it, auto when they do not: the service picks night if the start time is between " +
			"23:00 and 07:00 (the baby's local time) and nap otherwise. Two ways to log: a finished sleep (\"спал с 13 до 14:30\") — give " +
			"startedAt and endedAt; or one that has just begun (\"уснул\") — give only startedAt (or nothing for right now) and " +
			"close it later with medical.finish_sleep when the baby wakes up. Never invent endedAt. Only one sleep can be open at a " +
			"time, and sleeps cannot overlap. To correct a sleep already logged use medical.edit_last_sleep, not this tool. place (crib, arms, stroller, parents_bed, other) and wakeups (night wakings, night " +
			"sleep only) only if stated. startedAt/endedAt are the times the user named, not the time of the message. Re-sending an " +
			"identical entry is safe: it comes back with duplicate=true.",
	}, logSleepHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.finish_sleep",
		Description: "Closes the baby's open sleep — the one logged with medical.log_sleep without endedAt — when the user says the " +
			"baby woke up (\"проснулся\"). endedAt is the time the user named (omit for right now); wakeups is the number of night " +
			"wakings, if stated, night sleep only. Fails if there is no open sleep: then, if the user gives both times, use " +
			"medical.log_sleep with startedAt and endedAt.",
	}, finishSleepHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.edit_last_sleep",
		Description: "Corrects the baby's most recent sleep (the one that started last) when the user fixes something already " +
			"logged: \"нет, проснулся в 15:20\", \"это был ночной сон\", \"спал в коляске\". Give only the fields that change; " +
			"the rest stay as logged. type may be nap, night or auto (night if the start is 23:00-07:00 local time). Switching " +
			"to nap drops wakeups. To close a sleep that is still going use medical.finish_sleep instead; to fix an older " +
			"sleep, delete it (medical.delete_sleep) and log it again. Returns the sleep before and after the change.",
	}, editLastSleepHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.list_sleeps",
		Description: "Shows sleep journal entries for a period, newest first — for \"покажи сон за сегодня\" or \"когда он " +
			"последний раз спал\" (limit 1). An entry with no endedAt is a sleep still open. Display only: one page of entries " +
			"(cut off by limit, with truncated=true), no totals. For any total, average or comparison (\"сколько спал за ночь\", " +
			"\"какое окно бодрствования\") use medical.ask instead — it computes them exactly over the whole period.",
	}, listSleepsHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.delete_sleep",
		Description: "Deletes one sleep journal entry, including an open one (to correct a mistake: delete, then log the right one). " +
			"Idempotent: a repeated call, or someone else's/a nonexistent id, returns {\"deleted\": false} rather than an error.",
	}, deleteSleepHandler(pl, gate, logger))
}

// --- shared output ---

type SleepOutput struct {
	SleepID   string `json:"sleepId"`
	Type      string `json:"type"`
	StartedAt string `json:"startedAt"`
	// EndedAt is empty for an open sleep.
	EndedAt string `json:"endedAt,omitempty"`
	Open    bool   `json:"open,omitempty"`
	// DurationMinutes is endedAt minus startedAt, for a closed sleep.
	DurationMinutes *int   `json:"durationMinutes,omitempty"`
	Place           string `json:"place,omitempty"`
	Wakeups         *int   `json:"wakeups,omitempty"`
	Note            string `json:"note,omitempty"`
	LoggedBy        string `json:"loggedBy,omitempty"`
}

func sleepOutput(s storage.Sleep, loc *time.Location) SleepOutput {
	out := SleepOutput{
		SleepID: s.ID, Type: s.Type, StartedAt: s.StartedAt.In(loc).Format("2006-01-02 15:04"),
		Place: s.Place, Wakeups: s.Wakeups, Note: s.Note,
	}
	if s.EndedAt != nil {
		out.EndedAt = s.EndedAt.In(loc).Format("2006-01-02 15:04")
		minutes := int(s.EndedAt.Sub(s.StartedAt) / time.Minute)
		out.DurationMinutes = &minutes
	} else {
		out.Open = true
	}
	// loggedBy only when someone other than the owner wrote it ("кто укладывал").
	if s.LoggedBy != s.UserID {
		out.LoggedBy = s.LoggedBy
	}
	return out
}

// --- medical.log_sleep ---

type SleepEntryInput struct {
	Type      string `json:"type" jsonschema:"nap (daytime sleep), night (night sleep), or auto when the user does not say: night if the start is 23:00-07:00 local time, else nap. wakeups needs night, or auto that resolves to night."`
	StartedAt string `json:"startedAt,omitempty" jsonschema:"When the baby fell asleep: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Must not be in the future. Omit only for right now."`
	EndedAt   string `json:"endedAt,omitempty" jsonschema:"When the baby woke up, same formats — only if the user said it. Omit to leave the sleep open until medical.finish_sleep."`
	Place     string `json:"place,omitempty" jsonschema:"Only if stated: crib, arms, stroller, parents_bed or other."`
	Wakeups   *int   `json:"wakeups,omitempty" jsonschema:"night only: number of night wakings, integer, only if stated."`
	Note      string `json:"note,omitempty" jsonschema:"Anything that didn't fit the fields, in the user's own words."`
}

type LogSleepInput struct {
	UserID    string            `json:"userId" jsonschema:"Who is logging."`
	SubjectID string            `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
	Entries   []SleepEntryInput `json:"entries" jsonschema:"One entry per sleep (1-20)."`
}

type LoggedSleepOutput struct {
	SleepOutput
	Duplicate bool `json:"duplicate,omitempty"`
	// Finished is true when the entry matched the open sleep and closed it.
	Finished bool `json:"finished,omitempty"`
}

type LogSleepOutput struct {
	Entries []LoggedSleepOutput `json:"entries"`
}

func logSleepHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[LogSleepInput, LogSleepOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in LogSleepInput) (*mcp.CallToolResult, LogSleepOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, LogSleepOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)

		entries := make([]pipeline.SleepEntry, len(in.Entries))
		for i, e := range in.Entries {
			started, ok := parseOptionalJournalTime(e.StartedAt, loc)
			if !ok {
				return nil, LogSleepOutput{}, mcpError(codeInvalidSleep, "entries[%d].startedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", i, e.StartedAt)
			}
			ended, ok := parseOptionalJournalTime(e.EndedAt, loc)
			if !ok {
				return nil, LogSleepOutput{}, mcpError(codeInvalidSleep, "entries[%d].endedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", i, e.EndedAt)
			}
			sleepType := strings.TrimSpace(e.Type)
			if sleepType == storage.SleepTypeAuto {
				// Decided here, not in the Pipeline: only this layer knows
				// the subject's timezone. A missing startedAt means now.
				at := time.Now()
				if started != nil {
					at = *started
				}
				sleepType = storage.AutoSleepType(at, loc)
			}
			entries[i] = pipeline.SleepEntry{
				Type: sleepType, StartedAt: started, EndedAt: ended,
				Place: e.Place, Wakeups: e.Wakeups, Note: e.Note,
			}
		}

		logged, err := pl.LogSleeps(ctx, subjectID, strings.TrimSpace(in.UserID), entries)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidSleep) {
				return nil, LogSleepOutput{}, mcpError(codeInvalidSleep, "%v", err)
			}
			logger.Error("log_sleep failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, LogSleepOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := LogSleepOutput{Entries: make([]LoggedSleepOutput, len(logged))}
		duplicates := 0
		for i, l := range logged {
			out.Entries[i] = LoggedSleepOutput{SleepOutput: sleepOutput(l.Sleep, loc), Duplicate: l.Duplicate, Finished: l.Finished}
			if l.Duplicate {
				duplicates++
			}
		}
		logger.Info("log_sleep", "userId", in.UserID, "subjectId", subjectID, "entries", len(logged), "duplicates", duplicates)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, out, nil
	}
}

// --- medical.finish_sleep ---

type FinishSleepInput struct {
	UserID    string `json:"userId" jsonschema:"Who is logging."`
	SubjectID string `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
	EndedAt   string `json:"endedAt,omitempty" jsonschema:"When the baby woke up: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Omit only for right now."`
	Wakeups   *int   `json:"wakeups,omitempty" jsonschema:"Night sleep only: number of night wakings, integer, only if stated."`
}

func finishSleepHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[FinishSleepInput, SleepOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FinishSleepInput) (*mcp.CallToolResult, SleepOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, SleepOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		ended, ok := parseOptionalJournalTime(in.EndedAt, loc)
		if !ok {
			return nil, SleepOutput{}, mcpError(codeInvalidSleep, "endedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", in.EndedAt)
		}
		done, err := pl.FinishSleep(ctx, subjectID, ended, in.Wakeups)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidSleep) {
				return nil, SleepOutput{}, mcpError(codeInvalidSleep, "%v", err)
			}
			logger.Error("finish_sleep failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, SleepOutput{}, mcpError(codeStorageError, "%v", err)
		}
		logger.Info("finish_sleep", "userId", in.UserID, "subjectId", subjectID, "sleepId", done.ID)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, sleepOutput(done, loc), nil
	}
}

// --- medical.edit_last_sleep ---

type EditLastSleepInput struct {
	UserID    string  `json:"userId" jsonschema:"Who is correcting."`
	SubjectID string  `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
	Type      *string `json:"type,omitempty" jsonschema:"New type: nap, night, or auto (night if the start is 23:00-07:00 local time, else nap). Only if the user corrects it."`
	StartedAt string  `json:"startedAt,omitempty" jsonschema:"New fall-asleep time: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. Only if corrected."`
	EndedAt   string  `json:"endedAt,omitempty" jsonschema:"New wake-up time, same formats. Only if corrected."`
	Place     *string `json:"place,omitempty" jsonschema:"New place: crib, arms, stroller, parents_bed or other. Only if corrected."`
	Wakeups   *int    `json:"wakeups,omitempty" jsonschema:"New number of night wakings, night sleep only. Only if corrected."`
	Note      *string `json:"note,omitempty" jsonschema:"New note, replacing the old one. Only if the user gives one."`
}

type EditLastSleepOutput struct {
	Before SleepOutput `json:"before"`
	After  SleepOutput `json:"after"`
}

func editLastSleepHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[EditLastSleepInput, EditLastSleepOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in EditLastSleepInput) (*mcp.CallToolResult, EditLastSleepOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, EditLastSleepOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		started, ok := parseOptionalJournalTime(in.StartedAt, loc)
		if !ok {
			return nil, EditLastSleepOutput{}, mcpError(codeInvalidSleep, "startedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", in.StartedAt)
		}
		ended, ok := parseOptionalJournalTime(in.EndedAt, loc)
		if !ok {
			return nil, EditLastSleepOutput{}, mcpError(codeInvalidSleep, "endedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", in.EndedAt)
		}
		// Location resolves type=auto against the edited start, which only
		// the Pipeline knows when startedAt isn't being changed.
		edit := pipeline.SleepEdit{Type: in.Type, Location: loc, StartedAt: started, EndedAt: ended, Place: in.Place, Wakeups: in.Wakeups, Note: in.Note}
		before, after, err := pl.EditLastSleep(ctx, subjectID, edit)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidSleep) {
				return nil, EditLastSleepOutput{}, mcpError(codeInvalidSleep, "%v", err)
			}
			logger.Error("edit_last_sleep failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, EditLastSleepOutput{}, mcpError(codeStorageError, "%v", err)
		}
		logger.Info("edit_last_sleep", "userId", in.UserID, "subjectId", subjectID, "sleepId", after.ID)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, EditLastSleepOutput{Before: sleepOutput(before, loc), After: sleepOutput(after, loc)}, nil
	}
}

// --- medical.list_sleeps ---

type ListSleepsInput struct {
	UserID    string `json:"userId" jsonschema:"User identifier."`
	SubjectID string `json:"subjectId,omitempty" jsonschema:"Whose journal to show — normally the baby's user_id (e.g. \"kid\"), never a display name. Omit for the caller's own journal."`
	From      string `json:"from" jsonschema:"First day of the period (YYYY-MM-DD), in the baby's local calendar."`
	To        string `json:"to" jsonschema:"Last day of the period (YYYY-MM-DD, inclusive), in the baby's local calendar. For today, pass today's date as both from and to."`
	Type      string `json:"type,omitempty" jsonschema:"Only this sleep type: nap or night."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum entries, newest first. Default 50, max 200."`
}

type ListSleepsOutput struct {
	Entries   []SleepOutput `json:"entries"`
	Truncated bool          `json:"truncated,omitempty"`
}

func listSleepsHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[ListSleepsInput, ListSleepsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListSleepsInput) (*mcp.CallToolResult, ListSleepsOutput, error) {
		subjectID, err := gate.resolveSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, ListSleepsOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		from, errFrom := time.ParseInLocation("2006-01-02", in.From, loc)
		to, errTo := time.ParseInLocation("2006-01-02", in.To, loc)
		if errFrom != nil || errTo != nil {
			return nil, ListSleepsOutput{}, mcpError(codeInvalidSleep, "from and to are required, both YYYY-MM-DD (got %q, %q)", in.From, in.To)
		}
		if to.Before(from) {
			return nil, ListSleepsOutput{}, mcpError(codeInvalidSleep, "to (%s) is before from (%s)", in.To, in.From)
		}
		sleepType := strings.TrimSpace(in.Type)
		if sleepType != "" && !contains(storage.SleepTypes, sleepType) {
			return nil, ListSleepsOutput{}, mcpError(codeInvalidSleep, "type must be one of %s, got %q", strings.Join(storage.SleepTypes, ", "), in.Type)
		}
		limit := in.Limit
		if limit <= 0 {
			limit = defaultSleepListLimit
		}
		if limit > maxSleepListLimit {
			limit = maxSleepListLimit
		}

		entries, truncated, err := pl.ListSleeps(ctx, subjectID, from, to.AddDate(0, 0, 1).Add(-time.Second), sleepType, limit)
		if err != nil {
			logger.Error("list_sleeps failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, ListSleepsOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := ListSleepsOutput{Entries: make([]SleepOutput, len(entries)), Truncated: truncated}
		for i, s := range entries {
			out.Entries[i] = sleepOutput(s, loc)
		}
		logger.Info("list_sleeps", "userId", in.UserID, "subjectId", subjectID, "count", len(out.Entries), "truncated", truncated)
		// Content deliberately left nil — see timeline.go's timelineHandler.
		return nil, out, nil
	}
}

// --- medical.delete_sleep ---

type DeleteSleepInput struct {
	UserID  string `json:"userId" jsonschema:"User identifier."`
	SleepID string `json:"sleepId" jsonschema:"Sleep identifier, as returned by medical.log_sleep or medical.list_sleeps."`
}

type DeleteSleepOutput struct {
	Deleted bool `json:"deleted"`
}

func deleteSleepHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[DeleteSleepInput, DeleteSleepOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteSleepInput) (*mcp.CallToolResult, DeleteSleepOutput, error) {
		if err := gate.requireUser(in.UserID); err != nil {
			return nil, DeleteSleepOutput{}, err
		}
		id := strings.TrimSpace(in.SleepID)
		if id == "" {
			return nil, DeleteSleepOutput{}, mcpError(codeInvalidSleep, "sleepId is required")
		}
		for _, owner := range gate.resolveWritableOwnersToTry(strings.TrimSpace(in.UserID)) {
			deleted, err := pl.DeleteSleep(ctx, owner, id)
			if err != nil {
				logger.Error("delete_sleep failed", "userId", in.UserID, "sleepId", id, "error", err)
				return nil, DeleteSleepOutput{}, mcpError(codeStorageError, "%v", err)
			}
			if deleted {
				logger.Info("delete_sleep", "userId", in.UserID, "ownerId", owner, "sleepId", id)
				return nil, DeleteSleepOutput{Deleted: true}, nil
			}
		}
		logger.Info("delete_sleep", "userId", in.UserID, "sleepId", id, "deleted", false)
		return nil, DeleteSleepOutput{Deleted: false}, nil
	}
}
