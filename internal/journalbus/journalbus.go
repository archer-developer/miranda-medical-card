// Package journalbus broadcasts thin journal-change signals to in-process
// subscribers (the SSE endpoint in internal/httpserver, primarily) so other
// services — the baby terminal's BFF — learn about a journal write without
// polling. It is deliberately NOT internal/events: that package is the LLM
// extraction of self-reported events from text; this one is a fan-out bus
// with a bounded replay buffer, the same shape as miranda's internal/hub.
//
// Events are invalidation signals, never data carriers: they name the
// journal owner, the kind of entry, what happened and the entry's id —
// never any medical content. A consumer refetches the actual data through
// the regular read paths (MCP tools with their userGate), so no business
// logic is duplicated in the push channel and a lost event can always be
// recovered by a full refetch (docs/adr/015-journal-event-sse.md).
package journalbus

import (
	"sync"
	"time"
)

// Event kinds — the journals the baby terminal displays. The bus itself is
// kind-agnostic; these constants are the vocabulary publishers and
// consumers agree on.
const (
	KindFeeding    = "feeding"
	KindDiaper     = "diaper"
	KindSleep      = "sleep"
	KindVitalSigns = "vital_signs"
)

// Event actions.
const (
	ActionCreated = "created"
	ActionUpdated = "updated"
	ActionDeleted = "deleted"
)

// Event is one journal change. ID and At are stamped by Bus.Publish; a
// publisher fills the rest. UserID is the journal owner (the child for
// baby journals), LoggedBy who recorded the change (empty for deletes —
// the delete tools don't carry an actor).
type Event struct {
	ID       int64     `json:"id"`
	At       time.Time `json:"at"`
	UserID   string    `json:"user"`
	Kind     string    `json:"kind"`
	Action   string    `json:"action"`
	EntryID  string    `json:"entryId"`
	LoggedBy string    `json:"loggedBy,omitempty"`
}

// Publisher is the narrow surface internal/pipeline needs; a nil Publisher
// is a no-op there (cmd/medical-dev and most tests never wire a bus).
type Publisher interface {
	Publish(ev Event)
}

// Bus fans Events out to subscribers and retains the last replayCap of
// them so a reconnecting SSE client can ask for everything after its
// Last-Event-ID. IDs are monotonic per process; a restart resets them,
// which consumers treat as "refetch everything" (any disconnect already
// means a full refetch on their side).
type Bus struct {
	mu     sync.Mutex
	nextID int64
	lastID int64

	ring      []Event
	replayCap int

	bufSize int
	subs    map[chan Event]func(Event) bool
}

// New creates a Bus retaining the last replayCap events for replay and
// giving each subscriber a channel of capacity bufSize. Both are clamped
// to at least 1.
func New(replayCap, bufSize int) *Bus {
	if replayCap < 1 {
		replayCap = 1
	}
	if bufSize < 1 {
		bufSize = 1
	}
	return &Bus{
		replayCap: replayCap,
		bufSize:   bufSize,
		subs:      make(map[chan Event]func(Event) bool),
	}
}

// Publish stamps ev with the next ID and (when zero) the current time,
// appends it to the replay ring and broadcasts it to every subscriber
// whose filter accepts it. A subscriber with a full channel is skipped,
// never blocked on — a stalled SSE connection must not stall a journal
// write; the consumer recovers via Last-Event-ID replay or a full refetch.
func (b *Bus) Publish(ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextID++
	ev.ID = b.nextID
	b.lastID = ev.ID
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}

	b.ring = append(b.ring, ev)
	if len(b.ring) > b.replayCap {
		b.ring = b.ring[len(b.ring)-b.replayCap:]
	}

	for sub, filter := range b.subs {
		if filter != nil && !filter(ev) {
			continue
		}
		select {
		case sub <- ev:
		default:
		}
	}
}

// Subscribe registers a subscriber and returns its channel plus an
// unsubscribe func. filter, when non-nil, is applied to both live events
// and Since replay — pass one whenever the subscriber only cares about a
// slice of the traffic (the SSE handler filters by the ?user= params).
func (b *Bus) Subscribe(filter func(Event) bool) (ch <-chan Event, unsubscribe func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	sub := make(chan Event, b.bufSize)
	b.subs[sub] = filter
	unsubscribe = func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[sub]; ok {
			delete(b.subs, sub)
			close(sub)
		}
	}
	return sub, unsubscribe
}

// Since returns the buffered events with ID > afterID that pass filter,
// in order, and reports whether they form a gapless continuation. ok is
// false when the requested position can no longer be served exactly:
// afterID was trimmed out of the ring (the consumer was away too long),
// or afterID is ahead of everything published (a service restart reset
// the IDs). The caller then tells the consumer to resync instead of
// replaying. afterID == 0 means "no replay wanted" and always succeeds
// with nothing — a fresh subscriber refetches on its own.
//
// Subscribe before calling Since when wiring a live stream: events
// published between the two calls land in the channel, and the consumer
// skips channel events with ID <= the last replayed one.
func (b *Bus) Since(afterID int64, filter func(Event) bool) (events []Event, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if afterID == 0 {
		return nil, true
	}
	if afterID > b.lastID {
		return nil, false
	}
	if len(b.ring) > 0 && afterID < b.ring[0].ID-1 {
		return nil, false
	}
	for _, ev := range b.ring {
		if ev.ID > afterID && (filter == nil || filter(ev)) {
			events = append(events, ev)
		}
	}
	return events, true
}