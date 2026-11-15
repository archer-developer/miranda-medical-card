package mcpserver_test

import (
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/config"
)

type fetalEntryOut struct {
	FetalMovementID string `json:"fetalMovementId"`
	OccurredAt      string `json:"occurredAt"`
	Count           *int   `json:"count"`
	WindowMinutes   *int   `json:"windowMinutes"`
	Note            string `json:"note"`
	LoggedBy        string `json:"loggedBy"`
	Duplicate       bool   `json:"duplicate"`
}

type fetalLogOut struct {
	Entries []fetalEntryOut `json:"entries"`
}

type fetalListOut struct {
	Entries   []fetalEntryOut `json:"entries"`
	Truncated bool            `json:"truncated"`
}

// journalUsers: anna writes her own journal, archer may write it too
// (writable_with), grandma may only read it (shared_with alone).
func journalUsers() []config.UserConfig {
	return []config.UserConfig{
		{ID: "archer"},
		{ID: "grandma"},
		{ID: "anna", Timezone: "Europe/Minsk", SharedWith: []string{"archer", "grandma"}, WritableWith: []string{"archer"}},
	}
}

func errorText(r *mcp.CallToolResult) string { return r.Content[0].(*mcp.TextContent).Text }

// yesterdayMinsk is a fixed past local day, so these tests never trip the
// future-occurredAt check whatever time they run at.
func yesterdayMinsk() string {
	loc, _ := time.LoadLocation("Europe/Minsk")
	return time.Now().In(loc).AddDate(0, 0, -1).Format("2006-01-02")
}

func TestServer_LogFetalMovements_LocalTimeIsTheSubjectsTimezone(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), journalUsers())
	day := yesterdayMinsk()

	result := callTool(t, session, "medical.log_fetal_movements", map[string]any{
		"userId": "anna",
		"entries": []map[string]any{
			{"occurredAt": day + "T13:12"},
			{"occurredAt": day + "T13:57", "note": "интенсивные"},
			{"occurredAt": day + "T09:00:00Z", "count": 10, "windowMinutes": 95},
		},
	})
	require.False(t, result.IsError, "%v", result.Content)
	out := requireContentMirrorsStructured[fetalLogOut](t, result)
	require.Len(t, out.Entries, 3)
	require.Equal(t, day+" 13:12", out.Entries[0].OccurredAt, "an offset-less time is the subject's local wall clock, echoed back unchanged")
	require.Equal(t, day+" 12:00", out.Entries[2].OccurredAt, "an RFC 3339 time is converted to the subject's local time for display")
	require.Equal(t, 10, *out.Entries[2].Count)
	require.Empty(t, out.Entries[0].LoggedBy, "loggedBy is shown only when someone other than the owner wrote the entry")
}

func TestServer_LogFetalMovements_RepeatedSendComesBackAsDuplicate(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), journalUsers())
	args := map[string]any{"userId": "anna", "entries": []map[string]any{{"occurredAt": yesterdayMinsk() + "T21:58"}}}

	first := requireContentMirrorsStructured[fetalLogOut](t, callTool(t, session, "medical.log_fetal_movements", args))
	again := requireContentMirrorsStructured[fetalLogOut](t, callTool(t, session, "medical.log_fetal_movements", args))
	require.True(t, again.Entries[0].Duplicate)
	require.Equal(t, first.Entries[0].FetalMovementID, again.Entries[0].FetalMovementID)
}

func TestServer_LogFetalMovements_RejectsBadInput(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), journalUsers())
	day := yesterdayMinsk()
	for name, entry := range map[string]map[string]any{
		"future":           {"occurredAt": time.Now().Add(72 * time.Hour).Format(time.RFC3339)},
		"unparseable time": {"occurredAt": "в 12:25"},
		"count too large":  {"occurredAt": day + "T10:00", "count": 5000},
		"zero, no window":  {"occurredAt": day + "T10:00", "count": 0},
	} {
		result := callTool(t, session, "medical.log_fetal_movements", map[string]any{"userId": "anna", "entries": []map[string]any{entry}})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_FETAL_MOVEMENTS", name)
	}

	// A fractional count is refused by the schema itself (count is an
	// integer) — before the handler even runs, so the error code differs.
	result := callTool(t, session, "medical.log_fetal_movements", map[string]any{"userId": "anna", "entries": []map[string]any{{"count": 2.5}}})
	require.True(t, result.IsError, "a non-integer count must never be stored")
}

func TestServer_FetalMovements_WritableWithGatesWritesSharedWithGatesReads(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), journalUsers())
	day := yesterdayMinsk()

	byPartner := callTool(t, session, "medical.log_fetal_movements", map[string]any{
		"userId": "archer", "subjectId": "anna", "entries": []map[string]any{{"occurredAt": day + "T08:00"}},
	})
	require.False(t, byPartner.IsError, "%v", byPartner.Content)
	logged := requireContentMirrorsStructured[fetalLogOut](t, byPartner)
	require.Equal(t, "archer", logged.Entries[0].LoggedBy)

	readOnly := callTool(t, session, "medical.log_fetal_movements", map[string]any{
		"userId": "grandma", "subjectId": "anna", "entries": []map[string]any{{"occurredAt": day + "T09:00"}},
	})
	require.True(t, readOnly.IsError, "shared_with alone must not allow writing")
	require.Contains(t, errorText(readOnly), "USER_NOT_FOUND")

	list := callTool(t, session, "medical.list_fetal_movements", map[string]any{"userId": "grandma", "subjectId": "anna", "from": day, "to": day})
	require.False(t, list.IsError, "%v", list.Content)
	listed := requireContentMirrorsStructured[fetalListOut](t, list)
	require.Len(t, listed.Entries, 1)

	notShared := callTool(t, session, "medical.list_fetal_movements", map[string]any{"userId": "archer", "subjectId": "grandma", "from": day, "to": day})
	require.True(t, notShared.IsError)

	denied := callTool(t, session, "medical.delete_fetal_movements", map[string]any{"userId": "grandma", "fetalMovementId": logged.Entries[0].FetalMovementID})
	require.False(t, denied.IsError)
	require.False(t, requireContentMirrorsStructured[struct {
		Deleted bool `json:"deleted"`
	}](t, denied).Deleted, "a read-only viewer can't delete")

	deleted := callTool(t, session, "medical.delete_fetal_movements", map[string]any{"userId": "archer", "fetalMovementId": logged.Entries[0].FetalMovementID})
	require.True(t, requireContentMirrorsStructured[struct {
		Deleted bool `json:"deleted"`
	}](t, deleted).Deleted, "a writer can delete an entry in the card they may write")
}

func TestServer_ListFetalMovements_LocalDaysNewestFirstTruncated(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), journalUsers())
	day := yesterdayMinsk()
	loc, _ := time.LoadLocation("Europe/Minsk")
	d, _ := time.ParseInLocation("2006-01-02", day, loc)
	dayBefore := d.AddDate(0, 0, -1).Format("2006-01-02")

	logResult := callTool(t, session, "medical.log_fetal_movements", map[string]any{
		"userId": "anna",
		"entries": []map[string]any{
			{"occurredAt": dayBefore + "T23:50"}, // previous local day — excluded
			{"occurredAt": day + "T00:30"},       // 21:30 UTC the day before — included
			{"occurredAt": day + "T12:00"},
			{"occurredAt": day + "T22:00"},
		},
	})
	require.False(t, logResult.IsError, "%v", logResult.Content)

	all := requireContentMirrorsStructured[fetalListOut](t, callTool(t, session, "medical.list_fetal_movements", map[string]any{"userId": "anna", "from": day, "to": day}))
	require.Len(t, all.Entries, 3)
	require.Equal(t, day+" 22:00", all.Entries[0].OccurredAt, "newest first")
	require.Equal(t, day+" 00:30", all.Entries[2].OccurredAt)
	require.False(t, all.Truncated)

	last := requireContentMirrorsStructured[fetalListOut](t, callTool(t, session, "medical.list_fetal_movements", map[string]any{"userId": "anna", "from": day, "to": day, "limit": 1}))
	require.Len(t, last.Entries, 1)
	require.True(t, last.Truncated, "a cut-off page must say so, so it's never mistaken for the whole day")

	missingTo := callTool(t, session, "medical.list_fetal_movements", map[string]any{"userId": "anna", "from": day})
	require.True(t, missingTo.IsError)
}

// TestServer_LogEventWithSubjectIDRequiresWritableWith covers the same
// writable_with gate on the pre-existing self-reported-event tools.
func TestServer_LogEventWithSubjectIDRequiresWritableWith(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), journalUsers())

	denied := callTool(t, session, "medical.log_event", map[string]any{"userId": "grandma", "subjectId": "anna", "text": "болит голова"})
	require.True(t, denied.IsError)
	require.Contains(t, errorText(denied), "USER_NOT_FOUND")

	notWritable := callTool(t, session, "medical.log_event", map[string]any{"userId": "anna", "subjectId": "archer", "text": "болит голова"})
	require.True(t, notWritable.IsError)
}
