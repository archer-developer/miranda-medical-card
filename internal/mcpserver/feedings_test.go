package mcpserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/config"
)

type feedingOut struct {
	FeedingID   string `json:"feedingId"`
	Type        string `json:"type"`
	StartedAt   string `json:"startedAt"`
	BreastSide  string `json:"breastSide"`
	LeftMinutes *int   `json:"leftMinutes"`
	EatenMl     *int   `json:"eatenMl"`
	OfferedMl   *int   `json:"offeredMl"`
	FormulaName string `json:"formulaName"`
	Note        string `json:"note"`
	LoggedBy    string `json:"loggedBy"`
	Duplicate   bool   `json:"duplicate"`
	Foods       []struct {
		Food      string `json:"food"`
		EatenG    *int   `json:"eatenG"`
		FirstTime bool   `json:"firstTime"`
	} `json:"foods"`
}

type feedingsOut struct {
	Entries   []feedingOut `json:"entries"`
	Truncated bool         `json:"truncated"`
}

// feedingUsers: mom and dad may write the kid's journal, grandma may only
// read it.
func feedingUsers() []config.UserConfig {
	return []config.UserConfig{
		{ID: "mom"}, {ID: "dad"}, {ID: "grandma"},
		{ID: "kid", Timezone: "Europe/Minsk", SharedWith: []string{"mom", "dad", "grandma"}, WritableWith: []string{"mom", "dad"}},
	}
}

func TestServer_LogFeeding_ParentWritesBabysJournal(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	result := callTool(t, session, "medical.log_feeding", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "breast", "startedAt": day + "T06:00", "breastSide": "both", "leftMinutes": 10, "rightMinutes": 12},
			{"type": "formula", "startedAt": day + "T09:00", "eatenMl": 90, "offeredMl": 120, "formulaName": "Nutrilon 1"},
			{"type": "solids", "startedAt": day + "T12:00", "foods": []map[string]any{{"food": "кабачок", "eatenG": 40, "firstTime": true}}},
			{"type": "formula", "startedAt": day + "T15:00", "note": "3 унции"},
		},
	})
	require.False(t, result.IsError, "%v", result.Content)
	out := requireContentMirrorsStructured[feedingsOut](t, result)
	require.Len(t, out.Entries, 4)
	require.Equal(t, day+" 06:00", out.Entries[0].StartedAt, "local time echoed back in the baby's timezone")
	require.Equal(t, "mom", out.Entries[0].LoggedBy)
	require.Equal(t, 120, *out.Entries[1].OfferedMl)
	require.True(t, out.Entries[2].Foods[0].FirstTime)
	require.Nil(t, out.Entries[3].EatenMl, "an amount in another unit stays empty, the words go in note")
	require.Equal(t, "3 унции", out.Entries[3].Note)

	again := callTool(t, session, "medical.log_feeding", map[string]any{
		"userId": "dad", "subjectId": "kid",
		"entries": []map[string]any{{"type": "formula", "startedAt": day + "T09:00", "eatenMl": 90, "offeredMl": 120, "formulaName": "Nutrilon 1"}},
	})
	againOut := requireContentMirrorsStructured[feedingsOut](t, again)
	require.True(t, againOut.Entries[0].Duplicate, "the same bottle logged by the other parent is not stored twice")
	require.Equal(t, out.Entries[1].FeedingID, againOut.Entries[0].FeedingID)
}

func TestServer_LogFeeding_RejectsWrongShape(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()
	for name, entry := range map[string]map[string]any{
		"grams on formula": {"type": "formula", "startedAt": day + "T09:00", "foods": []map[string]any{{"food": "смесь", "eatenG": 100}}},
		"ml on breast":     {"type": "breast", "startedAt": day + "T09:00", "breastSide": "left", "eatenMl": 60},
		"no side":          {"type": "breast", "startedAt": day + "T09:00"},
		"offered < eaten":  {"type": "formula", "startedAt": day + "T09:00", "eatenMl": 120, "offeredMl": 90},
		"unknown type":     {"type": "juice", "startedAt": day + "T09:00"},
		"solids, no foods": {"type": "solids", "startedAt": day + "T09:00"},
		"future":           {"type": "water", "startedAt": time.Now().Add(72 * time.Hour).Format(time.RFC3339)},
		"unparseable time": {"type": "water", "startedAt": "в 9 утра"},
	} {
		result := callTool(t, session, "medical.log_feeding", map[string]any{"userId": "mom", "subjectId": "kid", "entries": []map[string]any{entry}})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_FEEDING", name)
	}

	fractional := callTool(t, session, "medical.log_feeding", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "formula", "eatenMl": 0.09}}})
	require.True(t, fractional.IsError, "litres passed as a fraction must be refused by the integer schema")
}

func TestServer_Feedings_AccessRules(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	readOnly := callTool(t, session, "medical.log_feeding", map[string]any{"userId": "grandma", "subjectId": "kid",
		"entries": []map[string]any{{"type": "water", "startedAt": day + "T10:00", "eatenMl": 20}}})
	require.True(t, readOnly.IsError, "shared_with alone must not allow writing")
	require.Contains(t, errorText(readOnly), "USER_NOT_FOUND")

	logged := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{"userId": "dad", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "water", "startedAt": day + "T10:00", "eatenMl": 20},
			{"type": "formula", "startedAt": day + "T13:00", "eatenMl": 100},
			{"type": "formula", "startedAt": day + "T16:00", "eatenMl": 110},
		}}))

	list := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.list_feedings", map[string]any{
		"userId": "grandma", "subjectId": "kid", "from": day, "to": day, "type": "formula", "limit": 1}))
	require.Len(t, list.Entries, 1)
	require.True(t, list.Truncated)
	require.Equal(t, day+" 16:00", list.Entries[0].StartedAt, "newest first")

	denied := requireContentMirrorsStructured[struct {
		Deleted bool `json:"deleted"`
	}](t, callTool(t, session, "medical.delete_feeding", map[string]any{"userId": "grandma", "feedingId": logged.Entries[0].FeedingID}))
	require.False(t, denied.Deleted, "a read-only viewer can't delete")

	deleted := requireContentMirrorsStructured[struct {
		Deleted bool `json:"deleted"`
	}](t, callTool(t, session, "medical.delete_feeding", map[string]any{"userId": "mom", "feedingId": logged.Entries[0].FeedingID}))
	require.True(t, deleted.Deleted, "either writer can delete an entry the other made")

	badType := callTool(t, session, "medical.list_feedings", map[string]any{"userId": "mom", "subjectId": "kid", "from": day, "to": day, "type": "juice"})
	require.True(t, badType.IsError)
}
