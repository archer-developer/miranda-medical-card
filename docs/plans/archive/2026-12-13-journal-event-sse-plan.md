# Realtime baby-terminal updates — journal events + SSE (variant A)

**Status:** EXECUTED — archived 2026-12-13. Approved by owner 2026-12-13;
Part 1 (this repo, commits `1fe5557` + `90940ae`) and Part 2 (terminal,
commits `10b7f49` + `b505140` header StatusPill indicator) implemented,
pushed and deployed the same day with owner confirmation; both quality
gates green; live checks passed (card /events 200/403 by token, public
healthz, /ws/state 401 without cookie, no cardstream warnings) and the
owner confirmed the end-to-end flow works («работает»). Decisions extracted
to ADR 015. Host changes made at deploy: card auth.yaml terminal token
gained `events: true` (backup auth.yaml.bak-20261213-events); nginx-proxy
container's ~/nginx-proxy/conf.d/baby.conf gained the /ws/ Upgrade
location (backup baby.conf.bak-20261213-ws).
**Scope of this document:** Part 1 — miranda-medical-card. Part 2
(miranda-baby-terminal: SSE client + hub + WS + frontend) is executed in that
repo after this part lands. Deploy of either service is a separate,
owner-confirmed action.

## Problem

The baby-terminal home screen only refreshes manually (button,
visibilitychange, after its own writes). A feeding started by voice through
Miranda writes to the card via the same MCP tools, but the terminal never
learns about it. The card has no mechanism to notify other services, and it
must stay LAN-only — only the apps (Miranda, terminal) are public.

## Approved design (variant A)

```
card pipeline (after commit) → journalbus → GET /events (SSE, bearer, LAN)
    → terminal BFF (SSE client) → local hub → GET /ws/state (cookie)
    → PWA (targeted REST refetch)
```

Key decisions (owner-approved):

1. **Events are emitted in the pipeline layer after a successful write**,
   not in MCP handlers — covers writes from Miranda (voice), the terminal,
   and any future client.
2. **Thin invalidation signals, no medical content**:
   `{id, at, user, kind, action, entryId, loggedBy}`. Consumers refetch data
   through the existing read paths; no business logic is duplicated in the
   push channel.
3. **Event scope**: the journals the terminal displays — `feeding`,
   `diaper`, `sleep`, plus `vital_signs` (growth charts on the Med card
   screen). Fetal movements, self-reported events and documents are out of
   scope; the bus is generic so extending is trivial.
4. **Duplicates emit nothing** (`LoggedFeeding.Duplicate` and analogues) —
   the data did not change.
5. SSE over webhook: subscriber-managed reconnect with `Last-Event-ID`
   replay and fan-out to several subscribers; MCP-native notifications
   rejected (SDK support uncertainty, per-caller not per-user sessions).
6. Security: events carry metadata only (ids/kinds/actions), never medical
   values; access to data stays behind the MCP tools' `userGate`. The SSE
   route is bearer-gated with a new per-caller `events` flag (mirrors
   `files`), LAN-only like the rest of the service. Recorded in ADR 015.

## Part 1 tasks (this repo)

### 1.1 `internal/journalbus` (new package)

Name note: `internal/events` is already the LLM self-reported-event
extraction package — hence `journalbus`.

- `Event{ID int64, At time.Time, UserID, Kind, Action, EntryID, LoggedBy}`;
  monotonic per-process ID.
- `Bus`: non-blocking `Publish` (a slow subscriber is skipped, never stalls
  a write — miranda `internal/hub` pattern), `Subscribe(filter)` → channel +
  unsubscribe, bounded replay ring (~256 events) for `Last-Event-ID`.
- Narrow `Publisher` interface for injection into Pipeline; nil = no-op.
- Tests: fan-out, filter, replay, full-channel skip, ring trim.

### 1.2 Emission in `internal/pipeline`

- Optional publisher on Pipeline (nil for `cmd/medical-dev` and tests).
- Publish after successful commit: `LogFeedings` (non-duplicate entries
  only), `FinishFeeding`, `DeleteFeeding`, `LogDiapers`, `DeleteDiaper`,
  `LogSleeps`, `FinishSleep`, `EditLastSleep`, `DeleteSleep`,
  `LogVitalSigns`, `DeleteVitalSign`.
- `user` = journal owner (the child); `loggedBy` = who recorded it.
- Tests: fake publisher — one event per real change, zero on
  duplicate/error.

### 1.3 `GET /events` SSE endpoint in `internal/httpserver`

- New `events.go`: existing `requireCaller` bearer gate + new
  `Caller.Events` flag (mirrors `Caller.Files`); config
  `auth.tokens[].events: true` + `config.yaml.dist`.
- Handler: bus subscription filtered by optional repeatable `?user=`
  params; replay via `Last-Event-ID`; when the requested id has been
  trimmed out of the ring, emit a `resync` event (client does a full
  refetch); keepalive comment every 30 s; exit on `r.Context().Done()`.
- `New(...)` gains the events handler/bus parameter; wiring in
  `cmd/miranda-medical-card/main.go`.
- `httptest` tests: 401 without token, 403 without the Events flag, frame
  format, replay, resync on gap.

### 1.4 Documentation (same change, repo convention)

- ADR `015-journal-event-sse.md`: why SSE (not webhook / MCP notifications),
  thin-signal semantics, security model, restart/gap semantics (IDs reset
  on restart; any disconnect means full refetch for the consumer).
- CLAUDE.md package map + httpserver description; `docs/mcp/01-overview.md`
  transport picture.

## Verification

- Gate (no Makefile in this repo): `go build ./... && go vet ./... &&
  go test ./...`.
- End-to-end smoke happens after Part 2: a write via an MCP client
  (simulating voice) must flip the terminal's home button without refresh.

## Deploy checklist (owner-confirmed, separate)

1. Live card config: terminal token gains `events: true`; redeploy card
   (restarts the service — confirm first).
2. Then deploy the terminal (Part 2 repo); check the `baby.*` nginx vhost
   forwards WebSocket `Upgrade`/`Connection` headers.
3. Prod smoke: voice-start a feeding → terminal updates itself; card down
   → upstream banner, manual refresh still works.