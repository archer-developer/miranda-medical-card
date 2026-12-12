package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/config"
)

type feedingOut struct {
	FeedingID    string `json:"feedingId"`
	Type         string `json:"type"`
	StartedAt    string `json:"startedAt"`
	EndedAt      string `json:"endedAt"`
	BreastSide   string `json:"breastSide"`
	LeftMinutes  *int   `json:"leftMinutes"`
	RightMinutes *int   `json:"rightMinutes"`
	EatenMl      *int   `json:"eatenMl"`
	OfferedMl    *int   `json:"offeredMl"`
	FormulaName  string `json:"formulaName"`
	Note         string `json:"note"`
	LoggedBy     string `json:"loggedBy"`
	Duplicate    bool   `json:"duplicate"`
	Foods        []struct {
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

func TestServer_FinishFeeding_OtherParentFinishesTheStartedFeeding(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	started := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "breast", "startedAt": day + "T06:00", "breastSide": "left"}},
	}))
	require.Empty(t, started.Entries[0].EndedAt, "started without endedAt: an open feeding")

	result := callTool(t, session, "medical.finish_feeding", map[string]any{
		"userId": "dad", "subjectId": "kid", "feedingId": started.Entries[0].FeedingID, "endedAt": day + "T06:25",
	})
	require.False(t, result.IsError, "%v", result.Content)
	done := requireContentMirrorsStructured[feedingOut](t, result)
	require.Equal(t, started.Entries[0].FeedingID, done.FeedingID)
	require.Equal(t, day+" 06:25", done.EndedAt, "local time echoed back in the baby's timezone")
	require.Equal(t, 25, *done.LeftMinutes, "one side without minutes: the elapsed time")
	require.Equal(t, "mom", done.LoggedBy, "loggedBy stays whoever started it")

	again := callTool(t, session, "medical.finish_feeding", map[string]any{
		"userId": "mom", "subjectId": "kid", "feedingId": started.Entries[0].FeedingID, "endedAt": day + "T06:30",
	})
	require.True(t, again.IsError)
	require.Contains(t, errorText(again), "INVALID_FEEDING")
	require.Contains(t, errorText(again), "already finished")
}

func TestServer_FinishFeeding_DefaultsToTheLatestOpenFeeding(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	start := time.Now().Add(-30 * time.Minute).Format(time.RFC3339)
	started := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "formula", "startedAt": start, "offeredMl": 120, "formulaName": "Nutrilon 1"}},
	}))

	done := requireContentMirrorsStructured[feedingOut](t, callTool(t, session, "medical.finish_feeding", map[string]any{
		"userId": "dad", "subjectId": "kid", "eatenMl": 90,
	}))
	require.Equal(t, started.Entries[0].FeedingID, done.FeedingID)
	require.NotEmpty(t, done.EndedAt, "endedAt defaults to now")
	require.Equal(t, 90, *done.EatenMl)
	require.Equal(t, 120, *done.OfferedMl)

	none := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "dad", "subjectId": "kid"})
	require.True(t, none.IsError)
	require.Contains(t, errorText(none), "INVALID_FEEDING")
	require.Contains(t, errorText(none), "no open feeding")
}

func TestServer_FinishFeeding_RejectsWrongShape(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()
	logged := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "water", "startedAt": day + "T10:00", "eatenMl": 20},
			{"type": "breast", "startedAt": day + "T11:00", "breastSide": "left"},
		},
	}))
	water, breast := logged.Entries[0].FeedingID, logged.Entries[1].FeedingID

	for name, args := range map[string]map[string]any{
		"water":            {"feedingId": water, "endedAt": day + "T10:05"},
		"both, no minutes": {"feedingId": breast, "endedAt": day + "T11:20", "breastSide": "both"},
		"ml on breast":     {"feedingId": breast, "endedAt": day + "T11:20", "eatenMl": 60},
		"unparseable time": {"feedingId": breast, "endedAt": "в 11:20"},
		"end before start": {"feedingId": breast, "endedAt": day + "T10:59"},
	} {
		args["userId"], args["subjectId"] = "mom", "kid"
		result := callTool(t, session, "medical.finish_feeding", args)
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_FEEDING", name)
	}
}

// TestServer_FinishFeeding_UserIsolation is S-18: finishing needs the
// caller in the baby's writable_with, exactly like log_feeding, and a
// feeding from another card is indistinguishable from one that doesn't
// exist — neither the refusal nor the error text reveals it.
func TestServer_FinishFeeding_UserIsolation(t *testing.T) {
	users := append(feedingUsers(), config.UserConfig{ID: "neighbor"},
		config.UserConfig{ID: "neighbor_kid", SharedWith: []string{"neighbor"}, WritableWith: []string{"neighbor"}})
	session := newTestSession(t, llmtest.New("fake"), users)
	day := yesterdayMinsk()
	started := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "breast", "startedAt": day + "T06:00", "breastSide": "right"}},
	}))
	id := started.Entries[0].FeedingID

	readOnly := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "grandma", "subjectId": "kid", "feedingId": id, "endedAt": day + "T06:20"})
	require.True(t, readOnly.IsError, "shared_with alone must not allow finishing")
	require.Contains(t, errorText(readOnly), "USER_NOT_FOUND")

	stranger := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "stranger", "subjectId": "kid", "feedingId": id, "endedAt": day + "T06:20"})
	require.True(t, stranger.IsError)
	require.Contains(t, errorText(stranger), "USER_NOT_FOUND")

	foreign := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "neighbor", "subjectId": "neighbor_kid", "feedingId": id, "endedAt": day + "T06:20"})
	missing := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "neighbor", "subjectId": "neighbor_kid", "feedingId": "feed_missing", "endedAt": day + "T06:20"})
	require.True(t, foreign.IsError)
	require.Contains(t, errorText(foreign), "INVALID_FEEDING")
	require.Equal(t, strings.Replace(errorText(missing), "feed_missing", id, 1), errorText(foreign),
		"another card's feeding must read exactly like an unknown id")

	list := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.list_feedings", map[string]any{
		"userId": "mom", "subjectId": "kid", "from": day, "to": day}))
	require.Empty(t, list.Entries[0].EndedAt, "no refused call closed the feeding")
	require.Nil(t, list.Entries[0].RightMinutes)
}

// TestServer_FinishFeeding_DescriptionSteersMiranda is S-20: Miranda's
// model only knows the tools by their descriptions, so "закончила
// кормить" must lead to finish_feeding, not to a second log_feeding.
func TestServer_FinishFeeding_DescriptionSteersMiranda(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	tools, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	descriptions := map[string]string{}
	for _, tool := range tools.Tools {
		descriptions[tool.Name] = tool.Description
	}
	require.Contains(t, descriptions["medical.finish_feeding"], "закончила кормить")
	require.Contains(t, descriptions["medical.finish_feeding"], "instead of logging it again with medical.log_feeding")
	require.Contains(t, descriptions["medical.log_feeding"], "medical.finish_feeding", "log_feeding points a started feeding at finish_feeding")
}
