package journalbus_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/journalbus"
)

func TestPublish_FanOutAndFilter(t *testing.T) {
	b := journalbus.New(16, 4)
	all, unsubAll := b.Subscribe(nil)
	defer unsubAll()
	kidOnly, unsubKid := b.Subscribe(func(ev journalbus.Event) bool { return ev.UserID == "kid" })
	defer unsubKid()

	b.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated, EntryID: "f1"})
	b.Publish(journalbus.Event{UserID: "other", Kind: journalbus.KindDiaper, Action: journalbus.ActionCreated, EntryID: "d1"})

	ev := <-all
	require.EqualValues(t, 1, ev.ID)
	require.False(t, ev.At.IsZero(), "Publish stamps At")
	require.Equal(t, "f1", ev.EntryID)
	ev = <-all
	require.EqualValues(t, 2, ev.ID)

	ev = <-kidOnly
	require.Equal(t, "f1", ev.EntryID, "filter drops other users")
	select {
	case ev := <-kidOnly:
		t.Fatalf("filtered subscriber got an unexpected event: %+v", ev)
	default:
	}
}

func TestPublish_FullSubscriberIsSkippedNotBlocking(t *testing.T) {
	b := journalbus.New(16, 1)
	slow, unsub := b.Subscribe(nil)
	defer unsub()

	done := make(chan struct{})
	go func() {
		for i := 0; i < 10; i++ {
			b.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindSleep, Action: journalbus.ActionCreated})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a full subscriber channel")
	}
	require.Len(t, slow, 1, "capacity-1 channel keeps exactly the first event")
}

func TestSince_ReplayAndGap(t *testing.T) {
	b := journalbus.New(3, 4) // ring keeps the last 3 events
	for i := 0; i < 5; i++ {
		b.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated})
	}
	// IDs 1..5 published; ring holds 3,4,5.

	evs, ok := b.Since(0, nil)
	require.True(t, ok)
	require.Empty(t, evs, "afterID 0 means no replay wanted")

	evs, ok = b.Since(3, nil)
	require.True(t, ok)
	require.Len(t, evs, 2)
	require.EqualValues(t, 4, evs[0].ID)
	require.EqualValues(t, 5, evs[1].ID)

	evs, ok = b.Since(2, nil)
	require.True(t, ok, "afterID right before the ring's oldest event is still gapless")
	require.Len(t, evs, 3)

	_, ok = b.Since(1, nil)
	require.False(t, ok, "afterID whose successor was trimmed out of the ring is a gap")

	evs, ok = b.Since(5, nil)
	require.True(t, ok, "caught-up consumer replays nothing")
	require.Empty(t, evs)

	_, ok = b.Since(6, nil)
	require.False(t, ok, "afterID ahead of everything published (restart) is a gap")
}

func TestSince_FilterAppliesToReplay(t *testing.T) {
	b := journalbus.New(16, 4)
	b.Publish(journalbus.Event{UserID: "kid", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated})
	b.Publish(journalbus.Event{UserID: "other", Kind: journalbus.KindFeeding, Action: journalbus.ActionCreated})

	evs, ok := b.Since(0, nil)
	require.True(t, ok)
	require.Empty(t, evs)

	evs, ok = b.Since(1, func(ev journalbus.Event) bool { return ev.UserID == "kid" })
	require.True(t, ok)
	require.Empty(t, evs, "the only event after 1 belongs to another user")
}

func TestSubscribe_UnsubscribeClosesChannel(t *testing.T) {
	b := journalbus.New(4, 4)
	ch, unsub := b.Subscribe(nil)
	unsub()
	_, open := <-ch
	require.False(t, open)
	unsub() // idempotent
	b.Publish(journalbus.Event{UserID: "kid"}) // must not panic on the closed channel
}