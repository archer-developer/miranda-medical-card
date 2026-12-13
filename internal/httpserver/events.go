package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/archer-developer/miranda-medical-card/internal/journalbus"
)

// sseKeepaliveInterval is how often an idle /events stream emits a comment
// frame so proxies and NAT tables don't reap a quiet connection.
const sseKeepaliveInterval = 30 * time.Second

// NewEventsHandler serves GET /events as a Server-Sent Events stream of
// journal-change signals (docs/adr/015-journal-event-sse.md): one
// `journal_changed` frame per successful journal write, metadata only —
// consumers refetch the actual data through the regular MCP read paths.
//
// The stream is bearer-gated and requires the caller's Events flag (see
// requireEvents); mount it behind both. Optional repeatable ?user= params
// filter the stream to those journal owners. A reconnecting client sends
// Last-Event-ID and gets the gapless replay of everything after it; when
// that position can no longer be served (trimmed out of the bus's replay
// ring, or ahead of a restart's reset IDs) the stream opens with a single
// `resync` frame instead — the client must then refetch everything, which
// is exactly what it does after any disconnect anyway.
//
// One blocked handler goroutine per subscriber is the whole session
// machinery: net/http already runs each connection in its own goroutine,
// and the bus skips a subscriber whose channel is full rather than
// stalling a journal write.
func NewEventsHandler(bus *journalbus.Bus) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var filter func(journalbus.Event) bool
		if users := r.URL.Query()["user"]; len(users) > 0 {
			set := make(map[string]bool, len(users))
			for _, u := range users {
				set[u] = true
			}
			filter = func(ev journalbus.Event) bool { return set[ev.UserID] }
		}

		var afterID int64
		if v := r.Header.Get("Last-Event-ID"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				http.Error(w, "invalid Last-Event-ID", http.StatusBadRequest)
				return
			}
			afterID = n
		}

		rc := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if err := rc.Flush(); err != nil {
			return
		}

		// Subscribe before reading the replay so an event published
		// between the two lands in the channel; the loop below skips
		// channel events already covered by the replay.
		ch, unsubscribe := bus.Subscribe(filter)
		defer unsubscribe()

		lastSent := int64(0)
		replay, ok := bus.Since(afterID, filter)
		if ok {
			lastSent = afterID
			for _, ev := range replay {
				if err := writeSSEEvent(w, rc, ev); err != nil {
					return
				}
				lastSent = ev.ID
			}
		} else if err := writeSSEFrame(w, rc, "resync", 0, []byte("{}")); err != nil {
			return
		}

		keepalive := time.NewTicker(sseKeepaliveInterval)
		defer keepalive.Stop()
		for {
			select {
			case ev, open := <-ch:
				if !open {
					return
				}
				if ev.ID <= lastSent {
					continue // already replayed
				}
				if err := writeSSEEvent(w, rc, ev); err != nil {
					return
				}
				lastSent = ev.ID
			case <-keepalive.C:
				if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
					return
				}
				if err := rc.Flush(); err != nil {
					return
				}
			case <-r.Context().Done():
				return
			}
		}
	})
}

func writeSSEEvent(w http.ResponseWriter, rc *http.ResponseController, ev journalbus.Event) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return writeSSEFrame(w, rc, "journal_changed", ev.ID, data)
}

// writeSSEFrame writes one SSE frame; id 0 omits the id line (the resync
// frame carries no position — it means "your position is gone").
func writeSSEFrame(w http.ResponseWriter, rc *http.ResponseController, event string, id int64, data []byte) error {
	if id > 0 {
		if _, err := fmt.Fprintf(w, "id: %d\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	return rc.Flush()
}