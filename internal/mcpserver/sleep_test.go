package mcpserver_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"
)

type sleepOut struct {
	SleepID         string `json:"sleepId"`
	Type            string `json:"type"`
	StartedAt       string `json:"startedAt"`
	EndedAt         string `json:"endedAt"`
	Open            bool   `json:"open"`
	DurationMinutes *int   `json:"durationMinutes"`
	Place           string `json:"place"`
	Wakeups         *int   `json:"wakeups"`
	LoggedBy        string `json:"loggedBy"`
	Duplicate       bool   `json:"duplicate"`
	Finished        bool   `json:"finished"`
}

type sleepsOut struct {
	Entries   []sleepOut `json:"entries"`
	Truncated bool       `json:"truncated"`
}

func TestServer_LogSleep_FinishedSleepAndLocalTime(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	out := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.log_sleep", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "nap", "startedAt": day + "T13:00", "endedAt": day + "T14:30", "place": "stroller"},
			{"type": "night", "startedAt": day + "T20:30", "endedAt": day + "T23:50", "wakeups": 0},
		},
	}))
	require.Len(t, out.Entries, 2)
	require.Equal(t, day+" 13:00", out.Entries[0].StartedAt, "local time echoed back in the baby's timezone")
	require.Equal(t, 90, *out.Entries[0].DurationMinutes)
	require.False(t, out.Entries[0].Open)
	require.Equal(t, "mom", out.Entries[0].LoggedBy)
	require.Equal(t, 0, *out.Entries[1].Wakeups, "0 wakeups is an answer, not a missing field")
}

// The flow this journal was shaped around: "уснул" and "проснулся" are two
// messages hours apart.
func TestServer_SleepOpenThenFinish(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	opened := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.log_sleep", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "night", "startedAt": day + "T21:00", "place": "crib"}},
	}))
	require.True(t, opened.Entries[0].Open)
	require.Empty(t, opened.Entries[0].EndedAt)
	require.Nil(t, opened.Entries[0].DurationMinutes, "an open sleep has no length")

	// The other parent notices the waking up, and the next evening's sleep
	// can't be opened until this one is closed.
	blocked := callTool(t, session, "medical.log_sleep", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "nap", "startedAt": day + "T22:00"}},
	})
	require.True(t, blocked.IsError)
	require.Contains(t, errorText(blocked), "INVALID_SLEEP")
	require.Contains(t, errorText(blocked), "medical.finish_sleep")

	done := requireContentMirrorsStructured[sleepOut](t, callTool(t, session, "medical.finish_sleep", map[string]any{
		"userId": "dad", "subjectId": "kid", "endedAt": day + "T23:45", "wakeups": 2,
	}))
	require.Equal(t, opened.Entries[0].SleepID, done.SleepID)
	require.False(t, done.Open)
	require.Equal(t, day+" 23:45", done.EndedAt)
	require.Equal(t, 165, *done.DurationMinutes)
	require.Equal(t, 2, *done.Wakeups)
	require.Equal(t, "mom", done.LoggedBy, "the entry keeps who noted the start")
	require.Equal(t, "crib", done.Place)

	again := callTool(t, session, "medical.finish_sleep", map[string]any{"userId": "dad", "subjectId": "kid", "endedAt": day + "T23:50"})
	require.True(t, again.IsError, "nothing left to finish")
	require.Contains(t, errorText(again), "no open sleep")
}

func TestServer_FinishSleep_AccessAndErrors(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()
	callTool(t, session, "medical.log_sleep", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "nap", "startedAt": day + "T10:00"}}})

	readOnly := callTool(t, session, "medical.finish_sleep", map[string]any{"userId": "grandma", "subjectId": "kid", "endedAt": day + "T11:00"})
	require.True(t, readOnly.IsError, "shared_with alone must not allow finishing a sleep")

	for name, args := range map[string]map[string]any{
		"unparseable time": {"endedAt": "в 11"},
		"before the start": {"endedAt": day + "T09:00"},
		"wakeups on a nap": {"endedAt": day + "T11:00", "wakeups": 1},
	} {
		args["userId"], args["subjectId"] = "mom", "kid"
		result := callTool(t, session, "medical.finish_sleep", args)
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_SLEEP", name)
	}

	list := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.list_sleeps", map[string]any{
		"userId": "grandma", "subjectId": "kid", "from": day, "to": day}))
	require.True(t, list.Entries[0].Open, "every refused finish left the sleep open")
}

func TestServer_LogSleep_RejectsWrongShape(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()
	for name, entry := range map[string]map[string]any{
		"unknown type":     {"type": "doze", "startedAt": day + "T10:00"},
		"unknown place":    {"type": "nap", "startedAt": day + "T10:00", "place": "sofa"},
		"end before start": {"type": "nap", "startedAt": day + "T11:00", "endedAt": day + "T10:00"},
		"wakeups on a nap": {"type": "nap", "startedAt": day + "T10:00", "endedAt": day + "T11:00", "wakeups": 1},
		"unparseable time": {"type": "nap", "startedAt": "в 10"},
	} {
		result := callTool(t, session, "medical.log_sleep", map[string]any{"userId": "mom", "subjectId": "kid", "entries": []map[string]any{entry}})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_SLEEP", name)
	}
}

func TestServer_Sleep_AccessRulesDuplicatesAndOverlap(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	readOnly := callTool(t, session, "medical.log_sleep", map[string]any{"userId": "grandma", "subjectId": "kid",
		"entries": []map[string]any{{"type": "nap", "startedAt": day + "T10:00", "endedAt": day + "T11:00"}}})
	require.True(t, readOnly.IsError, "shared_with alone must not allow writing")

	nap := map[string]any{"type": "nap", "startedAt": day + "T10:00", "endedAt": day + "T11:00"}
	first := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.log_sleep", map[string]any{"userId": "dad", "subjectId": "kid", "entries": []map[string]any{nap}}))
	second := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.log_sleep", map[string]any{"userId": "mom", "subjectId": "kid", "entries": []map[string]any{nap}}))
	require.True(t, second.Entries[0].Duplicate)
	require.Equal(t, first.Entries[0].SleepID, second.Entries[0].SleepID)

	overlap := callTool(t, session, "medical.log_sleep", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "nap", "startedAt": day + "T10:30", "endedAt": day + "T11:30"}}})
	require.True(t, overlap.IsError)
	require.Contains(t, errorText(overlap), "overlaps")

	list := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.list_sleeps", map[string]any{
		"userId": "grandma", "subjectId": "kid", "from": day, "to": day, "type": "nap"}))
	require.Len(t, list.Entries, 1)
	require.Equal(t, 60, *list.Entries[0].DurationMinutes)

	type deleted struct {
		Deleted bool `json:"deleted"`
	}
	denied := requireContentMirrorsStructured[deleted](t, callTool(t, session, "medical.delete_sleep", map[string]any{"userId": "grandma", "sleepId": first.Entries[0].SleepID}))
	require.False(t, denied.Deleted, "a read-only viewer can't delete")
	ok := requireContentMirrorsStructured[deleted](t, callTool(t, session, "medical.delete_sleep", map[string]any{"userId": "mom", "sleepId": first.Entries[0].SleepID}))
	require.True(t, ok.Deleted)

	badType := callTool(t, session, "medical.list_sleeps", map[string]any{"userId": "mom", "subjectId": "kid", "from": day, "to": day, "type": "doze"})
	require.True(t, badType.IsError)
}

// type=auto is resolved from the local start time in the baby's timezone
// (night is [23:00, 07:00)) and is stored as nap or night.
func TestServer_LogSleep_AutoType(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()

	cases := []struct{ start, end, want string }{
		{day + "T06:20", day + "T06:59", "night"},
		{day + "T07:00", day + "T07:45", "nap"}, // boundary: 07:00 is already day
		{day + "T13:00", day + "T14:00", "nap"},
		{day + "T22:30", day + "T23:00", "nap"},
		{day + "T23:00", day + "T23:30", "night"}, // touching the previous sleep is fine
	}
	for _, c := range cases {
		out := requireContentMirrorsStructured[sleepsOut](t, callTool(t, session, "medical.log_sleep", map[string]any{
			"userId": "mom", "subjectId": "kid",
			"entries": []map[string]any{{"type": "auto", "startedAt": c.start, "endedAt": c.end}},
		}))
		require.Equal(t, c.want, out.Entries[0].Type, c.start)
	}

	// wakeups follows the resolved type: auto → nap rejects it.
	bad := callTool(t, session, "medical.log_sleep", map[string]any{
		"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "auto", "startedAt": day + "T15:00", "endedAt": day + "T16:00", "wakeups": 1}},
	})
	require.True(t, bad.IsError)
	require.Contains(t, errorText(bad), "INVALID_SLEEP")
}

type editSleepOut struct {
	Before sleepOut `json:"before"`
	After  sleepOut `json:"after"`
}

func TestServer_EditLastSleep(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
	day := yesterdayMinsk()
	callTool(t, session, "medical.log_sleep", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{
			{"type": "nap", "startedAt": day + "T10:00", "endedAt": day + "T11:00"},
			{"type": "nap", "startedAt": day + "T14:00", "endedAt": day + "T15:00"},
		}})

	// A correction through log_sleep is refused and points here.
	refused := callTool(t, session, "medical.log_sleep", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "nap", "startedAt": day + "T14:00", "endedAt": day + "T15:20"}}})
	require.True(t, refused.IsError)
	require.Contains(t, errorText(refused), "medical.edit_last_sleep")

	out := requireContentMirrorsStructured[editSleepOut](t, callTool(t, session, "medical.edit_last_sleep", map[string]any{
		"userId": "dad", "subjectId": "kid", "endedAt": day + "T15:20", "place": "stroller",
	}))
	require.Equal(t, day+" 15:00", out.Before.EndedAt)
	require.Equal(t, day+" 15:20", out.After.EndedAt, "local time in, local time out")
	require.Equal(t, 80, *out.After.DurationMinutes)
	require.Equal(t, "stroller", out.After.Place)
	require.Equal(t, day+" 14:00", out.After.StartedAt, "only the latest sleep is edited")

	readOnly := callTool(t, session, "medical.edit_last_sleep", map[string]any{"userId": "grandma", "subjectId": "kid", "note": "x"})
	require.True(t, readOnly.IsError, "read-only sharing can't edit")

	overlap := callTool(t, session, "medical.edit_last_sleep", map[string]any{"userId": "mom", "subjectId": "kid", "startedAt": day + "T10:30"})
	require.True(t, overlap.IsError)
	require.Contains(t, errorText(overlap), "INVALID_SLEEP")
}
