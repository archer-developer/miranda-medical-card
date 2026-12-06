package ask

import (
	"encoding/json"
	"fmt"
	"time"

	llm "github.com/archer-developer/miranda-llm"
)

// toolDateLayout is the date format the agent loop's tool schemas ask the
// model for (and decodeKnowledgeRequest parses) — matches medical-dev/CLI
// conventions elsewhere in this codebase (e.g. providers.go's formatDate).
const toolDateLayout = "2006-01-02"

// toolDefsForRegistry turns every registered ask.Provider into an
// llm.ToolDef the agent loop can offer the model — one tool per Provider,
// in registry order. Unlike the old Planner's single shared JSON schema
// (planner.go, removed) where every field was optional on every provider,
// each tool here exposes only the KnowledgeRequest fields that specific
// Provider actually reads (see toolParameters), which lets the schema
// itself enforce contracts a prompt could previously only ask nicely for —
// e.g. instrumental_findings requiring both structure and parameter.
func toolDefsForRegistry(r *Registry) []llm.ToolDef {
	meta := r.Metadata()
	defs := make([]llm.ToolDef, len(meta))
	for i, m := range meta {
		defs[i] = toolDefFor(m)
	}
	return defs
}

func toolDefFor(m ProviderMetadata) llm.ToolDef {
	return llm.ToolDef{
		Name:        m.Name,
		Description: m.Description,
		Parameters:  toolParameters(m.Name),
	}
}

// toolParameters returns providerName's JSON Schema tool parameters. The
// switch is keyed on the registry name each provider registers itself
// under (see providers.go/search_providers.go's Metadata() methods) —
// providers with no case here (medications, diagnoses, procedures,
// profile) fall through to the no-properties default, since none of them
// read anything beyond KnowledgeRequest.UserID (which is never
// LLM-controlled — see decodeKnowledgeRequest).
func toolParameters(providerName string) map[string]any {
	switch providerName {
	case "timeline", "self_reported_events":
		return objectSchema(map[string]any{
			"from":  dateProperty("Only include events on or after this date."),
			"to":    dateProperty("Only include events on or before this date."),
			"limit": limitProperty(),
		}, nil)
	case "lab_results":
		return objectSchema(map[string]any{
			"indicatorName": map[string]any{
				"type":        "string",
				"description": `A specific lab indicator (e.g. "ALT", "холестерин"). Omit to get every indicator's history.`,
			},
			"documentId": map[string]any{
				"type": "string",
				"description": "Return only results from one specific document/event — an id an earlier timeline " +
					"or documents call already returned for it. Takes priority over indicatorName.",
			},
			"from":  dateProperty("Only include results taken on or after this date."),
			"to":    dateProperty("Only include results taken on or before this date."),
			"limit": limitProperty(),
		}, nil)
	case "instrumental_findings":
		return objectSchema(map[string]any{
			"structure": map[string]any{
				"type":        "string",
				"description": `The anatomical structure examined (e.g. "печень", "щитовидная железа").`,
			},
			"parameter": map[string]any{
				"type":        "string",
				"description": `The measured parameter (e.g. "объём", "эхогенность").`,
			},
		}, []string{"structure", "parameter"})
	case "documents":
		return objectSchema(map[string]any{
			"searchQuery": map[string]any{
				"type":        "string",
				"description": "A short, focused search phrase capturing what to look for — not the entire question verbatim.",
			},
			"documentId": map[string]any{
				"type": "string",
				"description": "Fetch one specific document's full summary (not a truncated search snippet) by an " +
					"id this or another call (documents/timeline/lab_results/...) already returned for it. Takes " +
					"priority over searchQuery.",
			},
			"limit": limitProperty(),
		}, nil)
	case "fetal_movements":
		// from/to required: an unbounded "every entry ever" total is never
		// what a counting question means, and the provider's local-day
		// arithmetic needs both ends anyway.
		return objectSchema(map[string]any{
			"from": dateProperty("First day of the period, in the user's local calendar."),
			"to":   dateProperty("Last day of the period (inclusive), in the user's local calendar. For \"today\" pass today's date as both from and to."),
			"groupBy": map[string]any{
				"type":        "string",
				"enum":        []string{"total", "day"},
				"description": "\"total\" (default) — one summary for the whole period; \"day\" — the summary plus one line per day (max 93 days), for comparing days.",
			},
		}, []string{"from", "to"})
	case "feedings":
		return objectSchema(map[string]any{
			"from": dateProperty("First day of the period, in the child's local calendar."),
			"to":   dateProperty("Last day of the period (inclusive), in the child's local calendar. For \"today\" pass today's date as both from and to."),
			"type": map[string]any{
				"type":        "string",
				"enum":        []string{"breast", "expressed_milk", "formula", "water", "solids"},
				"description": "Only this feeding type. Omit for every type.",
			},
			"breastSide": map[string]any{
				"type":        "string",
				"enum":        []string{"left", "right"},
				"description": "Only breast feedings that used this side (a feeding on both sides counts for each).",
			},
			"food": map[string]any{
				"type":        "string",
				"description": "Only solids feedings containing this food, e.g. \"кабачок\".",
			},
			"groupBy": map[string]any{
				"type":        "string",
				"enum":        []string{"total", "day", "week"},
				"description": "\"total\" (default) — one summary; \"day\" (max 93 days) or \"week\" — plus one line per day/week, for comparing them.",
			},
		}, []string{"from", "to"})
	case "diapers":
		return objectSchema(map[string]any{
			"from": dateProperty("First day of the period, in the child's local calendar."),
			"to":   dateProperty("Last day of the period (inclusive), in the child's local calendar. For \"today\" pass today's date as both from and to."),
			"type": map[string]any{
				"type":        "string",
				"enum":        []string{"wet", "dirty", "mixed", "dry"},
				"description": "Only this diaper type (wet = urine only, dirty = stool only, mixed = both, dry = checked and empty). Omit for every type.",
			},
			"stoolColor": map[string]any{
				"type":        "string",
				"enum":        []string{"yellow", "green", "brown", "black", "red", "white"},
				"description": "Only changes with this stool colour.",
			},
			"groupBy": map[string]any{
				"type":        "string",
				"enum":        []string{"total", "day", "week"},
				"description": "\"total\" (default) — one summary; \"day\" (max 93 days) or \"week\" — plus one line per day/week, for comparing them.",
			},
		}, []string{"from", "to"})
	case "sleep":
		return objectSchema(map[string]any{
			"from": dateProperty("First day of the period, in the child's local calendar."),
			"to":   dateProperty("Last day of the period (inclusive), in the child's local calendar. For \"today\" pass today's date as both from and to."),
			"type": map[string]any{
				"type":        "string",
				"enum":        []string{"nap", "night"},
				"description": "Only this sleep type (nap = daytime sleep, night = night sleep). Omit for both.",
			},
			"groupBy": map[string]any{
				"type":        "string",
				"enum":        []string{"total", "day", "week"},
				"description": "\"total\" (default) — one summary; \"day\" (max 93 days) or \"week\" — plus one line per day/week, for comparing them.",
			},
		}, []string{"from", "to"})
	case "vital_signs":
		return objectSchema(map[string]any{
			"type": map[string]any{
				"type":        "string",
				"enum":        []string{"weight", "height", "temperature", "pulse", "blood_pressure"},
				"description": "Which vital sign — the history is always of one.",
			},
			"from": dateProperty("Only measurements on or after this day (the person's local calendar). Omit for the whole history."),
			"to":   dateProperty("Only measurements on or before this day (inclusive). Omit for up to now."),
		}, []string{"type"})
	case "embeddings":
		return objectSchema(map[string]any{
			"searchQuery": map[string]any{
				"type":        "string",
				"description": "A short, focused search phrase capturing what to look for — not the entire question verbatim.",
			},
			"limit": limitProperty(),
		}, []string{"searchQuery"})
	default:
		return objectSchema(map[string]any{}, nil)
	}
}

func objectSchema(properties map[string]any, required []string) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func dateProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description + " Format: YYYY-MM-DD."}
}

func limitProperty() map[string]any {
	return map[string]any{"type": "integer", "description": "Maximum number of results, most recent first. Omit for the default."}
}

// toolCallArgs is the union of every tool parameter across every provider
// (see toolParameters) — decoded generically rather than per-provider,
// since each tool's own schema already constrains which fields the model
// can actually populate for a given call; a field absent from that
// provider's schema simply never gets set by the model and is ignored here.
type toolCallArgs struct {
	From          string `json:"from"`
	To            string `json:"to"`
	Limit         int    `json:"limit"`
	IndicatorName string `json:"indicatorName"`
	DocumentID    string `json:"documentId"`
	Structure     string `json:"structure"`
	Parameter     string `json:"parameter"`
	SearchQuery   string `json:"searchQuery"`
	GroupBy       string `json:"groupBy"`
	Type          string `json:"type"`
	BreastSide    string `json:"breastSide"`
	Food          string `json:"food"`
	StoolColor    string `json:"stoolColor"`
}

// decodeKnowledgeRequest parses a tool call's raw JSON arguments into a
// KnowledgeRequest for providerName. UserID is deliberately left unset
// here — the caller (executeToolCall) injects it from the MCP-authenticated
// subjectID, never from the model-supplied JSON, so a tool call can never
// name a different user's data even if the model hallucinated a userId
// argument (no tool schema here exposes one).
func decodeKnowledgeRequest(providerName, argsJSON string) (KnowledgeRequest, error) {
	var args toolCallArgs
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return KnowledgeRequest{}, fmt.Errorf("ask: decode %s tool call arguments: %w", providerName, err)
		}
	}

	req := KnowledgeRequest{
		Query:         args.SearchQuery,
		IndicatorName: args.IndicatorName,
		DocumentID:    args.DocumentID,
		Structure:     args.Structure,
		Parameter:     args.Parameter,
		Limit:         args.Limit,
		GroupBy:       args.GroupBy,
		Type:          args.Type,
		BreastSide:    args.BreastSide,
		Food:          args.Food,
		StoolColor:    args.StoolColor,
	}
	if args.From != "" {
		t, err := time.Parse(toolDateLayout, args.From)
		if err != nil {
			return KnowledgeRequest{}, fmt.Errorf("ask: %s: parse from date %q: %w", providerName, args.From, err)
		}
		req.From = &t
	}
	if args.To != "" {
		t, err := time.Parse(toolDateLayout, args.To)
		if err != nil {
			return KnowledgeRequest{}, fmt.Errorf("ask: %s: parse to date %q: %w", providerName, args.To, err)
		}
		// The model passes a date like "2026-09-15"; time.Parse gives midnight
		// (00:00:00 UTC). Storage compares date <= To.Unix(), so midnight would
		// exclude every event logged later that day. Move to end-of-day so the
		// full calendar day is included.
		endOfDay := t.Add(24*time.Hour - time.Nanosecond)
		req.To = &endOfDay
	}
	return req, nil
}
