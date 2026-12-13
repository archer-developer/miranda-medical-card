package pipeline_test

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
	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

// recordingPublisher is the hand-fake of journalbus.Publisher: it collects
// exactly what publishJournal emits (ID/At are stamped by the real Bus, so
// assertions here are about the signal's content, not its envelope).
type recordingPublisher struct {
	events []journalbus.Event
}

func (r *recordingPublisher) Publish(ev journalbus.Event) {
	r.events = append(r.events, ev)
}

func TestJournalEvents_FeedingLifecycle(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	rec := &recordingPublisher{}
	p.SetJournalEventPublisher(rec)
	start := time.Now().Add(-10 * time.Minute).Truncate(time.Minute)

	logged, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeBreast, StartedAt: tp(start), BreastSide: storage.BreastSideLeft},
	})
	require.NoError(t, err)
	require.Len(t, rec.events, 1)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated,
		EntryID: logged[0].Feeding.ID, LoggedBy: "mom",
	}, rec.events[0])

	// An identical re-send is a Duplicate — the data did not change, so
	// nothing is emitted.
	again, err := p.LogFeedings(ctx, "kid", "dad", []pipeline.FeedingEntry{
		{Type: storage.FeedingTypeBreast, StartedAt: tp(start), BreastSide: storage.BreastSideLeft},
	})
	require.NoError(t, err)
	require.True(t, again[0].Duplicate)
	require.Len(t, rec.events, 1)

	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{})
	require.NoError(t, err)
	require.Len(t, rec.events, 2)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionUpdated,
		EntryID: done.ID, LoggedBy: "mom", // the entry keeps its original loggedBy
	}, rec.events[1])

	ok, err := p.DeleteFeeding(ctx, "kid", done.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, rec.events, 3)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionDeleted, EntryID: done.ID,
	}, rec.events[2])
}

func TestJournalEvents_DiaperLifecycle(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	rec := &recordingPublisher{}
	p.SetJournalEventPublisher(rec)
	at := time.Now().Add(-time.Hour).Truncate(time.Minute)

	logged, err := p.LogDiapers(ctx, "kid", "mom", []pipeline.DiaperEntry{
		{Type: storage.DiaperTypeWet, ChangedAt: tp(at)},
	})
	require.NoError(t, err)
	require.Len(t, rec.events, 1)
	require.Equal(t, journalbus.KindDiaper, rec.events[0].Kind)
	require.Equal(t, journalbus.ActionCreated, rec.events[0].Action)
	require.Equal(t, logged[0].Diaper.ID, rec.events[0].EntryID)

	again, err := p.LogDiapers(ctx, "kid", "mom", []pipeline.DiaperEntry{
		{Type: storage.DiaperTypeWet, ChangedAt: tp(at)},
	})
	require.NoError(t, err)
	require.True(t, again[0].Duplicate)
	require.Len(t, rec.events, 1, "a duplicate emits nothing")

	ok, err := p.DeleteDiaper(ctx, "kid", logged[0].Diaper.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, rec.events, 2)
	require.Equal(t, journalbus.ActionDeleted, rec.events[1].Action)
}

func TestJournalEvents_SleepLogFinishAndEdit(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	rec := &recordingPublisher{}
	p.SetJournalEventPublisher(rec)
	start := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)

	logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(start)},
	})
	require.NoError(t, err)
	require.Len(t, rec.events, 1)
	require.Equal(t, journalbus.ActionCreated, rec.events[0].Action)
	require.Equal(t, journalbus.KindSleep, rec.events[0].Kind)

	// "спал с X до Y" arriving for the open sleep closes it: one updated
	// event, not a second created.
	finished, err := p.LogSleeps(ctx, "kid", "dad", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(start), EndedAt: tp(start.Add(40 * time.Minute))},
	})
	require.NoError(t, err)
	require.True(t, finished[0].Finished)
	require.Len(t, rec.events, 2)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindSleep, Action: journalbus.ActionUpdated,
		EntryID: logged[0].Sleep.ID, LoggedBy: "mom",
	}, rec.events[1])

	note := "в коляске"
	_, after, err := p.EditLastSleep(ctx, "kid", pipeline.SleepEdit{Note: &note})
	require.NoError(t, err)
	require.Len(t, rec.events, 3)
	require.Equal(t, journalbus.ActionUpdated, rec.events[2].Action)
	require.Equal(t, after.ID, rec.events[2].EntryID)

	ok, err := p.DeleteSleep(ctx, "kid", after.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, rec.events, 4)
	require.Equal(t, journalbus.ActionDeleted, rec.events[3].Action)
}

func TestJournalEvents_FinishSleep(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	rec := &recordingPublisher{}
	p.SetJournalEventPublisher(rec)

	logged, err := p.LogSleeps(ctx, "kid", "mom", []pipeline.SleepEntry{
		{Type: storage.SleepTypeNap, StartedAt: tp(time.Now().Add(-30 * time.Minute).Truncate(time.Minute))},
	})
	require.NoError(t, err)
	require.Len(t, rec.events, 1)

	done, err := p.FinishSleep(ctx, "kid", nil, nil)
	require.NoError(t, err)
	require.Len(t, rec.events, 2)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindSleep, Action: journalbus.ActionUpdated,
		EntryID: done.ID, LoggedBy: "mom",
	}, rec.events[1])
	require.Equal(t, logged[0].Sleep.ID, done.ID)
}

func TestJournalEvents_VitalSigns(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	rec := &recordingPublisher{}
	p.SetJournalEventPublisher(rec)
	kg := 4.2

	logged, err := p.LogVitalSigns(ctx, "kid", "mom", []pipeline.VitalSignEntry{
		{Type: "weight", WeightKg: &kg},
	})
	require.NoError(t, err)
	require.Len(t, rec.events, 1)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindVitalSigns, Action: journalbus.ActionCreated,
		EntryID: logged[0].VitalSign.ID, LoggedBy: "mom",
	}, rec.events[0])

	again, err := p.LogVitalSigns(ctx, "kid", "mom", []pipeline.VitalSignEntry{
		{Type: "weight", WeightKg: &kg},
	})
	require.NoError(t, err)
	require.True(t, again[0].Duplicate)
	require.Len(t, rec.events, 1, "a duplicate emits nothing")

	ok, err := p.DeleteVitalSign(ctx, "kid", logged[0].VitalSign.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, rec.events, 2)
	require.Equal(t, journalbus.Event{
		UserID: "kid", Kind: journalbus.KindVitalSigns, Action: journalbus.ActionDeleted,
		EntryID: logged[0].VitalSign.ID,
	}, rec.events[1])
}

// TestJournalEvents_SSEEndToEnd wires the production composition — a real
// Pipeline publishing into a real journalbus, streamed by the real SSE
// handler — and checks a journal write arrives as a journal_changed frame.
// The bearer gate around the handler is covered by httpserver's own tests.
func TestJournalEvents_SSEEndToEnd(t *testing.T) {
	ctx := context.Background()
	p, _ := newJournalPipeline(t)
	bus := journalbus.New(16, 16)
	p.SetJournalEventPublisher(bus)
	ts := httptest.NewServer(httpserver.NewEventsHandler(bus))
	t.Cleanup(ts.Close)

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ts.URL, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)

	type frame struct{ event, data string }
	frames := make(chan frame, 8)
	go func() {
		br := bufio.NewReader(resp.Body)
		for {
			var f frame
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					close(frames)
					return
				}
				line = strings.TrimRight(line, "\n")
				if line == "" {
					break
				}
				if strings.HasPrefix(line, "event: ") {
					f.event = strings.TrimPrefix(line, "event: ")
				}
				if strings.HasPrefix(line, "data: ") {
					f.data = strings.TrimPrefix(line, "data: ")
				}
			}
			if f.event != "" {
				frames <- f
			}
		}
	}()

	// The handler subscribes asynchronously after flushing the headers;
	// write until a frame lands to stay independent of that race.
	var got frame
	var logged []pipeline.LoggedDiaper
	for i := 0; i < 50; i++ {
		logged, err = p.LogDiapers(ctx, "kid", "mom", []pipeline.DiaperEntry{{Type: storage.DiaperTypeWet}})
		require.NoError(t, err)
		select {
		case got = <-frames:
		case <-time.After(50 * time.Millisecond):
			continue
		}
		break
	}
	require.Equal(t, "journal_changed", got.event, "a journal write must reach the SSE stream")
	var ev journalbus.Event
	require.NoError(t, json.Unmarshal([]byte(got.data), &ev))
	require.Equal(t, "kid", ev.UserID)
	require.Equal(t, journalbus.KindDiaper, ev.Kind)
	require.Equal(t, journalbus.ActionCreated, ev.Action)
	require.Equal(t, logged[0].Diaper.ID, ev.EntryID)
}

func TestJournalEvents_FailedWriteEmitsNothing(t *testing.T) {
	p, _ := newJournalPipeline(t)
	rec := &recordingPublisher{}
	p.SetJournalEventPublisher(rec)

	_, err := p.LogFeedings(context.Background(), "kid", "mom", []pipeline.FeedingEntry{
		{Type: "juice"},
	})
	require.Error(t, err)
	require.Empty(t, rec.events)

	// A delete of a missing id is (false, nil) — no change, no event.
	ok, err := p.DeleteDiaper(context.Background(), "kid", "missing")
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, rec.events)
}