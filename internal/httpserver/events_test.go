package httpserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/httpserver"
	"github.com/archer-developer/miranda-medical-card/internal/journalbus"
)

func newEventsServer(t *testing.T, bus *journalbus.Bus) *httptest.Server {
	t.Helper()
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	ts := httptest.NewServer(httpserver.New(noop, noop, noop, httpserver.NewEventsHandler(bus), []httpserver.Caller{
		{Name: "default", Token: "miranda-token", Files: true},
		{Name: "baby-terminal", Token: "terminal-token", Events: true},
	}))
	t.Cleanup(ts.Close)
	return ts
}

// openEvents opens the SSE stream as the terminal caller; the returned
// response stays open until the test ends (cancel + close in Cleanup).
func openEvents(t *testing.T, ts *httptest.Server, query, lastEventID string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events"+query, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer terminal-token")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { cancel(); _ = resp.Body.Close() })
	return resp
}

type sseFrame struct{ id, event, data string }

// streamFrames parses SSE frames off the response body in the background;
// the channel closes when the stream ends. Comment/keepalive lines carry
// no fields and are skipped.
func streamFrames(t *testing.T, resp *http.Response) <-chan sseFrame {
	t.Helper()
	ch := make(chan sseFrame, 16)
	go func() {
		defer close(ch)
		br := bufio.NewReader(resp.Body)
		for {
			var fr sseFrame
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimRight(line, "\n")
				if line == "" {
					break
				}
				switch {
				case strings.HasPrefix(line, "id: "):
					fr.id = strings.TrimPrefix(line, "id: ")
				case strings.HasPrefix(line, "event: "):
					fr.event = strings.TrimPrefix(line, "event: ")
				case strings.HasPrefix(line, "data: "):
					fr.data = strings.TrimPrefix(line, "data: ")
				}
			}
			if fr.id != "" || fr.event != "" || fr.data != "" {
				ch <- fr
			}
		}
	}()
	return ch
}

func nextFrame(t *testing.T, ch <-chan sseFrame) sseFrame {
	t.Helper()
	select {
	case fr, ok := <-ch:
		require.True(t, ok, "stream closed unexpectedly")
		return fr
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for an SSE frame")
		return sseFrame{}
	}
}

func TestEvents_AuthGates(t *testing.T) {
	ts := newEventsServer(t, journalbus.New(16, 16))

	code, _ := get(t, ts, "/events", "")
	require.Equal(t, http.StatusUnauthorized, code, "no token")
	code, _ = get(t, ts, "/events", "miranda-token")
	require.Equal(t, http.StatusForbidden, code, "a caller without the Events flag")
	code, _ = get(t, ts, "/events", "wrong-token")
	require.Equal(t, http.StatusUnauthorized, code)

	resp := openEvents(t, ts, "", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
}

func TestEvents_InvalidLastEventID(t *testing.T) {
	ts := newEventsServer(t, journalbus.New(16, 16))
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer terminal-token")
	req.Header.Set("Last-Event-ID", "not-a-number")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

func TestEvents_LiveDeliveryAndUserFilter(t *testing.T) {
	bus := journalbus.New(16, 16)
	ts := newEventsServer(t, bus)
	resp := openEvents(t, ts, "?user=kid", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	frames := streamFrames(t, resp)

	// The handler subscribes asynchronously after the headers are flushed;
	// publish until a frame lands to make the test independent of that race.
	var first sseFrame
	got := false
	for i := 0; i < 50 && !got; i++ {
		bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated, EntryID: "f1", LoggedBy: "mom"})
		select {
		case fr := <-frames:
			first, got = fr, true
		case <-time.After(50 * time.Millisecond):
		}
	}
	require.True(t, got, "never received a live frame")
	require.Equal(t, "journal_changed", first.event)
	require.NotEmpty(t, first.id)

	var ev journalbus.Event
	require.NoError(t, json.Unmarshal([]byte(first.data), &ev))
	require.Equal(t, "kid", ev.UserID)
	require.Equal(t, journalbus.KindFeeding, ev.Kind)
	require.Equal(t, journalbus.ActionCreated, ev.Action)
	require.Equal(t, "f1", ev.EntryID)
	require.Equal(t, "mom", ev.LoggedBy)
	require.False(t, ev.At.IsZero())

	// Another user's event is filtered out; the next kid event arrives.
	bus.Publish(journalbus.Event{UserID: "other", Kind: journalbus.KindDiaper, Action: journalbus.ActionCreated, EntryID: "d1"})
	bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindDiaper, Action: journalbus.ActionCreated, EntryID: "d2"})
	fr := nextFrame(t, frames)
	require.NoError(t, json.Unmarshal([]byte(fr.data), &ev))
	require.Equal(t, "d2", ev.EntryID, "the other user's event must not reach a ?user=kid stream")
}

func TestEvents_ReplayAfterLastEventID(t *testing.T) {
	bus := journalbus.New(16, 16)
	bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated, EntryID: "f1"})
	bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindSleep, Action: journalbus.ActionCreated, EntryID: "s1"})
	ts := newEventsServer(t, bus)

	resp := openEvents(t, ts, "", "1")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	frames := streamFrames(t, resp)

	fr := nextFrame(t, frames)
	require.Equal(t, "2", fr.id, "replay resumes exactly after Last-Event-ID")
	var ev journalbus.Event
	require.NoError(t, json.Unmarshal([]byte(fr.data), &ev))
	require.Equal(t, "s1", ev.EntryID)

	bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindDiaper, Action: journalbus.ActionCreated, EntryID: "d1"})
	fr = nextFrame(t, frames)
	require.Equal(t, "3", fr.id, "live events continue after the replay")
}

func TestEvents_ResyncOnGap(t *testing.T) {
	bus := journalbus.New(2, 16) // ring keeps only the last 2 events
	for i := 0; i < 4; i++ {
		bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated})
	}
	ts := newEventsServer(t, bus)

	resp := openEvents(t, ts, "", "1") // events 2 and 3 were trimmed out of the ring
	require.Equal(t, http.StatusOK, resp.StatusCode)
	frames := streamFrames(t, resp)

	fr := nextFrame(t, frames)
	require.Equal(t, "resync", fr.event)
	require.Equal(t, "{}", fr.data)
	require.Empty(t, fr.id, "resync carries no position")

	// Live events after a resync must flow even though the client's old
	// Last-Event-ID is ahead of nothing — the position was discarded.
	bus.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindDiaper, Action: journalbus.ActionCreated, EntryID: "d1"})
	fr = nextFrame(t, frames)
	require.Equal(t, "journal_changed", fr.event)
	require.Equal(t, "5", fr.id)
}