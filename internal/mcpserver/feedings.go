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

// Feeding journal tools (docs/adr/011-journals.md §5, docs/mcp/11-journals.md).
// Same shape and access rules as fetal_movements.go, plus
// medical.finish_feeding for a feeding started open (docs/mcp/11-journals.md §21).

const (
	defaultFeedingListLimit = 50
	maxFeedingListLimit     = 200
)

func registerFeedingTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.log_feeding",
		Description: "Records a baby's feedings in the feeding journal — usually called by a parent with subjectId set to the " +
			"baby (requires the caller in the baby's writable_with). One entry per feeding: \"в 6 грудь, в 9 смесь 120\" is two " +
			"entries in one call. Amounts have fixed units — never convert: breast → breastSide (required) and leftMinutes/" +
			"rightMinutes; expressed_milk/formula → eatenMl/offeredMl (ready formula in ml, never scoops of powder); water → " +
			"eatenMl; solids → foods[] with eatenG in grams. A field that doesn't belong to the type is rejected. If the user " +
			"gave an amount in any other unit (\"3 ложки\", \"полбаночки\", \"3 унции\", \"2 мерные ложки\") leave the amount " +
			"empty and put their words in note — you may ask for ml/grams, but never estimate. Breast milk has no volume. For a " +
			"breast feeding with minutes, endedAt is set by the service (startedAt + left + right minutes) — don't compute it " +
			"and don't call finish_feeding. Food " +
			"names: the plain product in the nominative singular (\"кабачок\", not \"пюре из кабачка Gerber\"; the brand goes in " +
			"note); firstTime=true only if the user says it's the first time. startedAt is the time the user named, not the " +
			"time of the message. Symptoms or reactions (rash, vomiting, refusing to eat with a fever) are not stored here — " +
			"log them with medical.log_event. Re-sending an identical entry is safe: it comes back with duplicate=true. A " +
			"breast or bottle feeding that has only just begun (\"начала кормить, левая грудь\", \"дала бутылочку 120\") is " +
			"logged without endedAt and without the minutes/eatenMl that aren't known yet, and closed later with " +
			"medical.finish_feeding — never log it a second time when it ends.",
	}, logFeedingHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.finish_feeding",
		Description: "Closes a feeding that is still going — a breast, expressed_milk or formula feeding logged with " +
			"medical.log_feeding without endedAt (by voice or in the baby terminal) — when the user says it is over: " +
			"\"закончила кормить\", \"покормила, левая 15 минут\", \"допил 90 из 120\". Use this tool for it instead of logging it again " +
			"with medical.log_feeding, which would store a second feeding. Without feedingId it closes the baby's most recent " +
			"unfinished feeding started within the last 4 hours. endedAt is the time the user named (omit for right now). Give " +
			"only what the user said, with log_feeding's units: breastSide if it changed (both), leftMinutes/rightMinutes, " +
			"eatenMl/offeredMl in ml, formulaName, note. For one breast side without minutes the service records the elapsed " +
			"time; for both sides it needs both minutes. Fails with INVALID_FEEDING if there is no open feeding (then, if the " +
			"user gives both times, log the whole feeding with medical.log_feeding) or it is already finished.",
	}, finishFeedingHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.list_feedings",
		Description: "Shows feeding journal entries for a period, newest first — for \"покажи кормления за сегодня\" or \"когда он " +
			"последний раз ел\" (limit 1). Display only: one page of entries (cut off by limit, with truncated=true), no totals. " +
			"For any total, count, interval or comparison (\"сколько смеси за неделю\", \"сколько раз из правой груди\", \"какой " +
			"интервал между кормлениями\") use medical.ask instead — it computes them exactly over the whole period.",
	}, listFeedingsHandler(pl, gate, locations, logger))

	mcp.AddTool(server, &mcp.Tool{
		Name: "medical.delete_feeding",
		Description: "Deletes one feeding journal entry (to correct a mistake: delete, then log the right one). Idempotent: a " +
			"repeated call, or someone else's/a nonexistent id, returns {\"deleted\": false} rather than an error.",
	}, deleteFeedingHandler(pl, gate, logger))
}

// --- medical.log_feeding ---

type FeedingFoodInput struct {
	Food      string `json:"food" jsonschema:"Plain product name, nominative singular, e.g. \"кабачок\"."`
	EatenG    *int   `json:"eatenG,omitempty" jsonschema:"Grams eaten, integer, only if stated in grams."`
	FirstTime bool   `json:"firstTime,omitempty" jsonschema:"True only if the user says this food was given for the first time."`
}

type FeedingEntryInput struct {
	Type         string             `json:"type" jsonschema:"One of: breast, expressed_milk, formula, water, solids."`
	StartedAt    string             `json:"startedAt,omitempty" jsonschema:"When the feeding started: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Must not be in the future. Omit only for right now."`
	EndedAt      string             `json:"endedAt,omitempty" jsonschema:"When it ended, same formats, only if stated."`
	BreastSide   string             `json:"breastSide,omitempty" jsonschema:"breast only, required for it: left, right or both."`
	LeftMinutes  *int               `json:"leftMinutes,omitempty" jsonschema:"breast only: minutes on the left breast, integer, only if stated."`
	RightMinutes *int               `json:"rightMinutes,omitempty" jsonschema:"breast only: minutes on the right breast, integer, only if stated."`
	EatenMl      *int               `json:"eatenMl,omitempty" jsonschema:"expressed_milk, formula, water: ml actually drunk, integer, only if stated in ml. 0 if the baby refused."`
	OfferedMl    *int               `json:"offeredMl,omitempty" jsonschema:"expressed_milk, formula: ml in the bottle, integer, only if stated."`
	FormulaName  string             `json:"formulaName,omitempty" jsonschema:"formula only: the formula's name/brand, if stated."`
	Foods        []FeedingFoodInput `json:"foods,omitempty" jsonschema:"solids only, required for it: one item per food."`
	Note         string             `json:"note,omitempty" jsonschema:"Anything that didn't fit the fields, including amounts in units other than ml/g/minutes, in the user's own words."`
}

type LogFeedingInput struct {
	UserID    string              `json:"userId" jsonschema:"Who is logging."`
	SubjectID string              `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
	Entries   []FeedingEntryInput `json:"entries" jsonschema:"One entry per feeding (1-20)."`
}

type FeedingFoodOutput struct {
	Food      string `json:"food"`
	EatenG    *int   `json:"eatenG,omitempty"`
	FirstTime bool   `json:"firstTime,omitempty"`
}

type FeedingOutput struct {
	FeedingID    string              `json:"feedingId"`
	Type         string              `json:"type"`
	StartedAt    string              `json:"startedAt"`
	EndedAt      string              `json:"endedAt,omitempty"`
	BreastSide   string              `json:"breastSide,omitempty"`
	LeftMinutes  *int                `json:"leftMinutes,omitempty"`
	RightMinutes *int                `json:"rightMinutes,omitempty"`
	EatenMl      *int                `json:"eatenMl,omitempty"`
	OfferedMl    *int                `json:"offeredMl,omitempty"`
	FormulaName  string              `json:"formulaName,omitempty"`
	Foods        []FeedingFoodOutput `json:"foods,omitempty"`
	Note         string              `json:"note,omitempty"`
	LoggedBy     string              `json:"loggedBy,omitempty"`
}

type LoggedFeedingOutput struct {
	FeedingOutput
	Duplicate bool `json:"duplicate,omitempty"`
}

type LogFeedingOutput struct {
	Entries []LoggedFeedingOutput `json:"entries"`
}

func logFeedingHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[LogFeedingInput, LogFeedingOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in LogFeedingInput) (*mcp.CallToolResult, LogFeedingOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, LogFeedingOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)

		entries := make([]pipeline.FeedingEntry, len(in.Entries))
		for i, e := range in.Entries {
			entry := pipeline.FeedingEntry{
				Type: strings.TrimSpace(e.Type), BreastSide: e.BreastSide,
				LeftMinutes: e.LeftMinutes, RightMinutes: e.RightMinutes, EatenMl: e.EatenMl, OfferedMl: e.OfferedMl,
				FormulaName: e.FormulaName, Note: e.Note,
			}
			for _, food := range e.Foods {
				entry.Foods = append(entry.Foods, storage.FeedingFood{Food: food.Food, EatenG: food.EatenG, FirstTime: food.FirstTime})
			}
			for _, field := range []struct {
				name, value string
				dst         **time.Time
			}{{"startedAt", e.StartedAt, &entry.StartedAt}, {"endedAt", e.EndedAt, &entry.EndedAt}} {
				if field.value == "" {
					continue
				}
				t, ok := parseJournalTime(field.value, loc)
				if !ok {
					return nil, LogFeedingOutput{}, mcpError(codeInvalidFeeding, "entries[%d].%s must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", i, field.name, field.value)
				}
				*field.dst = &t
			}
			entries[i] = entry
		}

		logged, err := pl.LogFeedings(ctx, subjectID, strings.TrimSpace(in.UserID), entries)
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidFeeding) {
				return nil, LogFeedingOutput{}, mcpError(codeInvalidFeeding, "%v", err)
			}
			logger.Error("log_feeding failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, LogFeedingOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := LogFeedingOutput{Entries: make([]LoggedFeedingOutput, len(logged))}
		duplicates := 0
		for i, l := range logged {
			out.Entries[i] = LoggedFeedingOutput{FeedingOutput: feedingOutput(l.Feeding, loc), Duplicate: l.Duplicate}
			if l.Duplicate {
				duplicates++
			}
		}
		logger.Info("log_feeding", "userId", in.UserID, "subjectId", subjectID, "entries", len(logged), "duplicates", duplicates)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, out, nil
	}
}

// --- medical.finish_feeding ---

type FinishFeedingInput struct {
	UserID       string `json:"userId" jsonschema:"Who is finishing the feeding."`
	SubjectID    string `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
	FeedingID    string `json:"feedingId,omitempty" jsonschema:"The feeding to finish, as returned by medical.log_feeding or medical.list_feedings. Omit for the baby's most recent unfinished feeding started within the last 4 hours."`
	EndedAt      string `json:"endedAt,omitempty" jsonschema:"When the feeding ended: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Omit only for right now."`
	BreastSide   string `json:"breastSide,omitempty" jsonschema:"breast only: left, right or both — only if it differs from the side the feeding was started with."`
	LeftMinutes  *int   `json:"leftMinutes,omitempty" jsonschema:"breast only: minutes on the left breast, integer, only if stated."`
	RightMinutes *int   `json:"rightMinutes,omitempty" jsonschema:"breast only: minutes on the right breast, integer, only if stated."`
	EatenMl      *int   `json:"eatenMl,omitempty" jsonschema:"expressed_milk, formula: ml actually drunk, integer, only if stated in ml. 0 if the baby refused."`
	OfferedMl    *int   `json:"offeredMl,omitempty" jsonschema:"expressed_milk, formula: ml in the bottle, integer, only if stated."`
	FormulaName  string `json:"formulaName,omitempty" jsonschema:"formula only: the formula's name/brand, if stated."`
	Note         string `json:"note,omitempty" jsonschema:"Anything that didn't fit the fields, in the user's own words. Replaces the note the feeding was started with."`
}

func finishFeedingHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[FinishFeedingInput, FeedingOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FinishFeedingInput) (*mcp.CallToolResult, FeedingOutput, error) {
		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, FeedingOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		ended, ok := parseOptionalJournalTime(in.EndedAt, loc)
		if !ok {
			return nil, FeedingOutput{}, mcpError(codeInvalidFeeding, "endedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", in.EndedAt)
		}
		done, err := pl.FinishFeeding(ctx, subjectID, pipeline.FeedingFinish{
			FeedingID: in.FeedingID, EndedAt: ended, BreastSide: in.BreastSide,
			LeftMinutes: in.LeftMinutes, RightMinutes: in.RightMinutes, EatenMl: in.EatenMl, OfferedMl: in.OfferedMl,
			FormulaName: in.FormulaName, Note: in.Note,
		})
		if err != nil {
			if errors.Is(err, pipeline.ErrInvalidFeeding) {
				return nil, FeedingOutput{}, mcpError(codeInvalidFeeding, "%v", err)
			}
			logger.Error("finish_feeding failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, FeedingOutput{}, mcpError(codeStorageError, "%v", err)
		}
		logger.Info("finish_feeding", "userId", in.UserID, "subjectId", subjectID, "feedingId", done.ID)
		// Content deliberately left nil — see events.go's logEventHandler.
		return nil, feedingOutput(done, loc), nil
	}
}

// --- medical.list_feedings ---

type ListFeedingsInput struct {
	UserID    string `json:"userId" jsonschema:"User identifier."`
	SubjectID string `json:"subjectId,omitempty" jsonschema:"Whose journal to show — normally the baby's user_id (e.g. \"kid\"), never a display name. Omit for the caller's own journal."`
	From      string `json:"from" jsonschema:"First day of the period (YYYY-MM-DD), in the baby's local calendar."`
	To        string `json:"to" jsonschema:"Last day of the period (YYYY-MM-DD, inclusive), in the baby's local calendar. For today, pass today's date as both from and to."`
	Type      string `json:"type,omitempty" jsonschema:"Only this feeding type: breast, expressed_milk, formula, water or solids."`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum entries, newest first. Default 50, max 200."`
}

type ListFeedingsOutput struct {
	Entries   []FeedingOutput `json:"entries"`
	Truncated bool            `json:"truncated,omitempty"`
}

func listFeedingsHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[ListFeedingsInput, ListFeedingsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListFeedingsInput) (*mcp.CallToolResult, ListFeedingsOutput, error) {
		subjectID, err := gate.resolveSubject(in.UserID, in.SubjectID)
		if err != nil {
			return nil, ListFeedingsOutput{}, err
		}
		loc := subjectLocation(locations, subjectID)
		from, errFrom := time.ParseInLocation("2006-01-02", in.From, loc)
		to, errTo := time.ParseInLocation("2006-01-02", in.To, loc)
		if errFrom != nil || errTo != nil {
			return nil, ListFeedingsOutput{}, mcpError(codeInvalidFeeding, "from and to are required, both YYYY-MM-DD (got %q, %q)", in.From, in.To)
		}
		if to.Before(from) {
			return nil, ListFeedingsOutput{}, mcpError(codeInvalidFeeding, "to (%s) is before from (%s)", in.To, in.From)
		}
		feedingType := strings.TrimSpace(in.Type)
		if feedingType != "" && !contains(storage.FeedingTypes, feedingType) {
			return nil, ListFeedingsOutput{}, mcpError(codeInvalidFeeding, "type must be one of %s, got %q", strings.Join(storage.FeedingTypes, ", "), in.Type)
		}
		limit := in.Limit
		if limit <= 0 {
			limit = defaultFeedingListLimit
		}
		if limit > maxFeedingListLimit {
			limit = maxFeedingListLimit
		}

		entries, truncated, err := pl.ListFeedings(ctx, subjectID, from, to.AddDate(0, 0, 1).Add(-time.Second), feedingType, limit)
		if err != nil {
			logger.Error("list_feedings failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
			return nil, ListFeedingsOutput{}, mcpError(codeStorageError, "%v", err)
		}
		out := ListFeedingsOutput{Entries: make([]FeedingOutput, len(entries)), Truncated: truncated}
		for i, f := range entries {
			out.Entries[i] = feedingOutput(f, loc)
		}
		logger.Info("list_feedings", "userId", in.UserID, "subjectId", subjectID, "count", len(out.Entries), "truncated", truncated)
		// Content deliberately left nil — see timeline.go's timelineHandler.
		return nil, out, nil
	}
}

// --- medical.delete_feeding ---

type DeleteFeedingInput struct {
	UserID    string `json:"userId" jsonschema:"User identifier."`
	FeedingID string `json:"feedingId" jsonschema:"Feeding identifier, as returned by medical.log_feeding or medical.list_feedings."`
}

type DeleteFeedingOutput struct {
	Deleted bool `json:"deleted"`
}

func deleteFeedingHandler(pl *pipeline.Pipeline, gate *userGate, logger *slog.Logger) mcp.ToolHandlerFor[DeleteFeedingInput, DeleteFeedingOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DeleteFeedingInput) (*mcp.CallToolResult, DeleteFeedingOutput, error) {
		if err := gate.requireUser(in.UserID); err != nil {
			return nil, DeleteFeedingOutput{}, err
		}
		id := strings.TrimSpace(in.FeedingID)
		if id == "" {
			return nil, DeleteFeedingOutput{}, mcpError(codeInvalidFeeding, "feedingId is required")
		}
		for _, owner := range gate.resolveWritableOwnersToTry(strings.TrimSpace(in.UserID)) {
			deleted, err := pl.DeleteFeeding(ctx, owner, id)
			if err != nil {
				logger.Error("delete_feeding failed", "userId", in.UserID, "feedingId", id, "error", err)
				return nil, DeleteFeedingOutput{}, mcpError(codeStorageError, "%v", err)
			}
			if deleted {
				logger.Info("delete_feeding", "userId", in.UserID, "ownerId", owner, "feedingId", id)
				return nil, DeleteFeedingOutput{Deleted: true}, nil
			}
		}
		logger.Info("delete_feeding", "userId", in.UserID, "feedingId", id, "deleted", false)
		return nil, DeleteFeedingOutput{Deleted: false}, nil
	}
}

func feedingOutput(f storage.Feeding, loc *time.Location) FeedingOutput {
	out := FeedingOutput{
		FeedingID: f.ID, Type: f.Type, StartedAt: f.StartedAt.In(loc).Format("2006-01-02 15:04"),
		BreastSide: f.BreastSide, LeftMinutes: f.LeftMinutes, RightMinutes: f.RightMinutes,
		EatenMl: f.EatenMl, OfferedMl: f.OfferedMl, FormulaName: f.FormulaName, Note: f.Note,
	}
	if f.EndedAt != nil {
		out.EndedAt = f.EndedAt.In(loc).Format("2006-01-02 15:04")
	}
	for _, food := range f.Foods {
		out.Foods = append(out.Foods, FeedingFoodOutput{Food: food.Food, EatenG: food.EatenG, FirstTime: food.FirstTime})
	}
	// loggedBy only when someone other than the owner wrote it — for a
	// baby's journal that's every entry, which is exactly when it's useful
	// ("кто кормил").
	if f.LoggedBy != f.UserID {
		out.LoggedBy = f.LoggedBy
	}
	return out
}
