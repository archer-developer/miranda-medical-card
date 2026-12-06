package mcpserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"
)

type diaperOut struct {
	DiaperID         string `json:"diaperId"`
	Type             string `json:"type"`
	ChangedAt        string `json:"changedAt"`
	StoolColor       string `json:"stoolColor"`
	StoolConsistency string `json:"stoolConsistency"`
	Note             string `json:"note"`
	LoggedBy         string `json:"loggedBy"`
	Duplicate        bool   `json:"duplicate"`
}

type diapersOut struct {
	Entries   []diaperOut `json:"entries"`
	Truncated bool        `json:"truncated"`
}

func TestServer_LogDiaper_ParentWritesBabysJournal(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	out := requireContentMirrorsStructured[diapersOut](t, callTool(t, session, "medical.log_diaper", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "wet", "changedAt": day + "T07:00"},
			{"type": "dirty", "changedAt": day + "T09:30", "stoolColor": "yellow", "stoolConsistency": "soft", "note": "много"},
			{"type": "mixed", "changedAt": day + "T13:00"},
		},
	}))
	require.Len(t, out.Entries, 3)
	require.Equal(t, day+" 09:30", out.Entries[1].ChangedAt, "local time echoed back in the baby's timezone")
	require.Equal(t, "mom", out.Entries[1].LoggedBy)
	require.Equal(t, "yellow", out.Entries[1].StoolColor)
	require.Empty(t, out.Entries[2].StoolColor, "a colour nobody named stays empty")

	again := requireContentMirrorsStructured[diapersOut](t, callTool(t, session, "medical.log_diaper", map[string]any{
		"userId": "dad", "subjectId": "kid",
		"entries": []map[string]any{{"type": "dirty", "changedAt": day + "T09:30", "stoolColor": "yellow", "stoolConsistency": "soft"}},
	}))
	require.True(t, again.Entries[0].Duplicate, "the same change logged by the other parent is not stored twice")
	require.Equal(t, out.Entries[1].DiaperID, again.Entries[0].DiaperID)
}

func TestServer_LogDiaper_RejectsWrongShape(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()
	for name, entry := range map[string]map[string]any{
		"colour on wet":    {"type": "wet", "changedAt": day + "T09:00", "stoolColor": "green"},
		"unknown colour":   {"type": "dirty", "changedAt": day + "T09:00", "stoolColor": "purple"},
		"unknown type":     {"type": "soaked", "changedAt": day + "T09:00"},
		"future":           {"type": "wet", "changedAt": time.Now().Add(72 * time.Hour).Format(time.RFC3339)},
		"unparseable time": {"type": "wet", "changedAt": "в 9 утра"},
	} {
		result := callTool(t, session, "medical.log_diaper", map[string]any{"userId": "mom", "subjectId": "kid", "entries": []map[string]any{entry}})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_DIAPER", name)
	}
}

func TestServer_Diapers_AccessRules(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	readOnly := callTool(t, session, "medical.log_diaper", map[string]any{"userId": "grandma", "subjectId": "kid",
		"entries": []map[string]any{{"type": "wet", "changedAt": day + "T10:00"}}})
	require.True(t, readOnly.IsError, "shared_with alone must not allow writing")

	logged := requireContentMirrorsStructured[diapersOut](t, callTool(t, session, "medical.log_diaper", map[string]any{"userId": "dad", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "wet", "changedAt": day + "T10:00"},
			{"type": "wet", "changedAt": day + "T13:00"},
			{"type": "dirty", "changedAt": day + "T16:00"},
		}}))

	list := requireContentMirrorsStructured[diapersOut](t, callTool(t, session, "medical.list_diapers", map[string]any{
		"userId": "grandma", "subjectId": "kid", "from": day, "to": day, "type": "wet", "limit": 1}))
	require.Len(t, list.Entries, 1)
	require.True(t, list.Truncated)
	require.Equal(t, day+" 13:00", list.Entries[0].ChangedAt, "newest first")

	type deleted struct {
		Deleted bool `json:"deleted"`
	}
	denied := requireContentMirrorsStructured[deleted](t, callTool(t, session, "medical.delete_diaper", map[string]any{"userId": "grandma", "diaperId": logged.Entries[0].DiaperID}))
	require.False(t, denied.Deleted, "a read-only viewer can't delete")
	ok := requireContentMirrorsStructured[deleted](t, callTool(t, session, "medical.delete_diaper", map[string]any{"userId": "mom", "diaperId": logged.Entries[0].DiaperID}))
	require.True(t, ok.Deleted, "either writer can delete an entry the other made")

	badType := callTool(t, session, "medical.list_diapers", map[string]any{"userId": "mom", "subjectId": "kid", "from": day, "to": day, "type": "soaked"})
	require.True(t, badType.IsError)
	badRange := callTool(t, session, "medical.list_diapers", map[string]any{"userId": "mom", "subjectId": "kid", "from": day, "to": "2000-01-01"})
	require.True(t, badRange.IsError)
}
