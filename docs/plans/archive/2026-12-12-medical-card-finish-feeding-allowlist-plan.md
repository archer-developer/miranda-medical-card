> **ARCHIVED (2026-12-12).** Moved from `miranda-baby-terminal/docs/plans/`. Plan D EXECUTED, DEPLOYED and LIVE-CHECKED (master `8d7d52b`). **Pending: Task 8 Step 4 (registering the terminal token, deferred by the owner) and the open questions below.** Decisions extracted to [ADR 014](../../adr/014-finish-feeding-and-per-token-allowlist.md). The execution record below remains authoritative; relative links in the body are historical.

# Medical Card: `finish_feeding` and Per-Token Tool Allowlist Implementation Plan (Plan D)

> **Status: EXECUTED (Tasks 1–7), DEPLOYED and LIVE-CHECKED (Task 8 Steps 1–3).** The patch series (`2026-12-12-plan-d-patches/`) was applied to the real `miranda-medical-card` repository on 2026-12-12: branch `finish-feeding-allowlist` off `8905b20`, `master` fast-forwarded to `8d7d52b` and pushed to origin. The gate and the Task 7 smoke run were re-verified on the real checkout, the code was deployed to the live host the same day (backup first, config unchanged, `callers=[default]`), and the owner's live-model check passed: Miranda logged the start and closed it with `finish_feeding`, no duplicate — see the Execution record at the end. **Pending:** Task 8 Step 4 (registering the terminal's token — deferred by the owner until the terminal is about to be deployed). Plan D has not been through the review swarm; the open questions below remain for the owner.

> **Spec:** docs/plans/2026-12-09-baby-terminal-spec.md (§3.1 trust, §3.4 allowlist, §4.2 `medical.finish_feeding`, §4.3 per-token allowlist, §4.4 open-entity definitions, §5.1 identity, §9 deploy; acceptance items S-15..S-20)
> **PRD:** docs/prd/index.md (P1, P2, C2, C3, C9)
> **For agents:** Use team-dev (parallel) or sdd (sequential) to implement this plan task by task. Steps use checkbox (`- [ ]`) syntax for tracking. Follow the `tdd` skill: red, green, refactor. Every code task has a red step (verified against its parent commit) and a mutation step that proves the new tests can fail for the right reason.

**Goal:** Ship the two `miranda-medical-card` changes the baby terminal depends on: the new MCP tool `medical.finish_feeding` (close a feeding that was started without an end), and `auth.tokens[]`, which gives each caller its own bearer token with an optional tool allowlist, while Miranda's existing `auth_token_env` keeps working with every tool. Docs ship in the same commits as the code, per the repo's convention.

**Architecture:**
- **`medical.finish_feeding`** follows the existing `medical.finish_sleep` stack, one layer per task:
  - `storage.FeedingRepository.Finish`: one `UPDATE … WHERE id = ? AND user_id = ? AND ended_at IS NULL`. The `ended_at IS NULL` guard is the concurrency control.
  - `pipeline.FinishFeeding`: resolves the target, merges the request over the stored row, defaults the breast minutes, re-runs `log_feeding`'s validators (`validateFeedingAmounts`, plus `validateFeedingText`, extracted from `prepareFeeding`) and writes.
  - `mcpserver` handler: `resolveWritableSubject` gives `writable_with` access, then the feeding's local-time output.
- **The allowlist** is split along the existing package boundaries:
  - `config`: `auth.tokens[]` plus `Config.AuthTokens()`, which turns `auth_token_env` into the unrestricted caller `default`.
  - `httpserver`: verifies the bearer through the go-sdk's `auth.RequireBearerToken`, so the caller's **name** reaches every MCP request as `auth.TokenInfo.UserID`. The SDK binds each MCP session to that name. `httpserver` stays free of tool knowledge: it only knows names and whether a caller may use `/files`.
  - `mcpserver.RestrictTools`: a receiving middleware that filters `tools/list` and answers `tools/call` of any other tool with the tool error `FORBIDDEN_TOOL`.
  - `main.buildCallers`: resolves the tokens from the environment and wires the parts together.
- **No schema change and no migration.** `journal_feeding.ended_at` has been nullable since the table was created (`internal/storage/storage.go`), and every existing reader already treats `NULL` as "no end" (see the Data-safety analysis).

**Tech Stack:** Go (module `go 1.25.0`, no `toolchain` line; verified with the local `go1.27.3`). Existing dependencies only: `github.com/modelcontextprotocol/go-sdk` v1.6.1 (the `mcp` and `auth` packages; `auth` is a new import from the module already required), `modernc.org/sqlite`, `testify`. **No `go.mod`/`go.sum` change** in any task. `GOWORK=off go mod tidy -diff` stays empty.

**Out of this plan:**
- Anything in the baby terminal itself: its MCP client and its own client-side allowlist (S-22), the §4.4 open-feeding detection, `extraOpenFeedings`, the UI.
- Editing finished feedings (spec §11). `medical.finish_feeding` only closes open ones.
- An `open` flag on `list_feedings` entries (open question 5).
- Allowlists for Miranda's own token. It stays the unrestricted `default`.
- The deploy itself. Task 8 describes it for the owner with placeholders only. The live host is handled separately.
- Dependency bumps. The pre-existing `govulncheck` findings are untouched (see Verified).

**Repository:** every path below is relative to `<MEDICAL_CARD_REPO>` (the local `miranda-medical-card` checkout; branch off `master`). Every command runs from that root. The checkout needs the gitignored `go.work` (`use .` / `use ../miranda-llm`) with the sibling `miranda-llm` repo next to it, as described in the repo's `CLAUDE.md`.

**Verified:** every task was executed in a scratch clone of `master` at `8905b20` (2026-12-12), with a sibling clone of `miranda-llm` at `5b09833` and the same `go.work`. The seven commits were then **replayed** on a fresh clone, task by task. For each commit:
- **red:** the commit's `*_test.go` files on top of the parent's production code fail (outputs quoted in each task);
- **gate:** the commit passes the gate below (gofmt and goimports clean on the changed files, `go build`, `go vet`, `golangci-lint run --new-from-rev` → `0 issues.`, `go test ./... -race` all `ok`, `GOWORK=off go mod tidy -diff` empty).

The code blocks in this plan are copied from those commits (`4b54f8e`, `bcbffbc`, `b2e6ec4`, `a73b56f`, `4f36c32`, `984de3f`, `61a9ad5`). Pre-existing state of `master`, unchanged by this plan:
- `golangci-lint run ./...` (no `.golangci.yml`, default linters) reports **12** issues in untouched files, at the base and after the last task.
- `gofmt -l .` lists 3 untouched files (`internal/ask/self_reported_event_provider_test.go`, `internal/mcpserver/files.go`, `internal/normalization/normalization.go`). `goimports -l .` listed `internal/config/config.go` too; Task 4 fixes that one because it touches the file.
- `govulncheck ./...` reports **17** reachable vulnerabilities (`golang.org/x/net`, two other modules and the standard library), the same count at the base and after the last task.

Hence the per-task gate checks formatting on changed files only, lint with `--new-from-rev`, and leaves `govulncheck` out (owner decision needed to bump; see open question 6). The repo has no Makefile. Its documented quality gate is `go build ./... && go vet ./... && go test ./...` (`CLAUDE.md`); the gate below is a superset of it.

**The gate (G)**, run before each commit; it covers staged, unstaged and untracked files:

```bash
export PATH="$HOME/go/bin:$PATH"
CHANGED="$(git diff --name-only --diff-filter=AM HEAD -- '*.go'; git ls-files --others --exclude-standard -- '*.go')"
test -z "$(gofmt -l $CHANGED)" && test -z "$(goimports -l $CHANGED)" && echo fmt-clean
go build ./... && go vet ./...
golangci-lint run --new-from-rev=HEAD ./...    # expect: 0 issues.
go test ./... -race                            # expect: every package ok
GOWORK=off go mod tidy -diff                   # expect: no output
```

**Commit trailer:** every commit message ends with:
```
Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
```

---

## Contract (traced to the spec's S-15..S-20)

- **D-1** [DATA] (S-15) `medical.finish_feeding` sets `endedAt` and the merged fields on a feeding with no `endedAt` through `UPDATE … WHERE id = ? AND user_id = ? AND ended_at IS NULL`. Of two concurrent finishes exactly one succeeds; the other gets `INVALID_FEEDING` "already finished". `type`, `startedAt`, `loggedBy` and foods never change.
- **D-2** [DATA] (S-16) Without `feedingId` the target is the most recent **open** feeding started within the last 4 h. "Open" means: no `endedAt`, type `breast`/`expressed_milk`/`formula`, no `leftMinutes`/`rightMinutes`/`eatenMl`, i.e. the spec's §4.4 definition (decision 1). With none, the result is `INVALID_FEEDING` "no open feeding". A feeding started more than 4 h ago can be finished only by `feedingId` with a real `endedAt`.
- **D-3** [DATA] (S-17) The merged row passes `log_feeding`'s rules:
  - `endedAt` is not before `startedAt` (decision 2), at most 4 h after it, and at most 1 h in the future;
  - fields belong to the type, minutes are 1..120 and don't contradict `breastSide`, ml is 0..500 with `eatenMl` ≤ `offeredMl`, `note`/`formulaName` are ≤ 500 characters.

  `water` and `solids` are rejected. For a single breast side with no minutes at all, that side gets `round(elapsed)` clamped to 1..120. `both` requires both minutes. A refusal leaves the feeding open.
- **D-4** [DATA] (S-18) Finishing needs `writable_with`, like `log_feeding`; a read-only viewer or an unknown caller gets `USER_NOT_FOUND`. Another card's or an unknown `feedingId` gives the same error text ("no open feeding with feedingId …"). Covered by `TestServer_FinishFeeding_UserIsolation`.
- **D-5** [DATA] (S-15, C3) No schema change and no migration. Every existing reader of `journal_feeding` is checked against `ended_at IS NULL` (Data-safety analysis). No change to `log_feeding`'s duplicate detection or `medical.ask`'s `FeedingProvider` (spec §4.2 "Unchanged").
- **D-6** [DATA] (S-19) Config `auth.tokens[]: {name, token_env, allowed_tools?}`. `auth_token_env` stays as the implicit unrestricted caller `default` (`Config.AuthTokens()`). It may be set to `""` once `auth.tokens` lists every caller (decision 5).
- **D-7** [DATA] (S-19) For a caller with `allowed_tools`:
  - `tools/list` returns only those tools;
  - `tools/call` of any other tool returns the MCP tool error `FORBIDDEN_TOOL` (`IsError` plus `{"code","message"}` text, the shape of every other tool error) without running the handler, and is logged at `Warn` with caller and tool.

  An empty list means every tool. The legacy token keeps every tool.
- **D-8** [DATA] (S-19) `validate()` rejects: no token at all; an empty or duplicate name (`default` is taken while `auth_token_env` is set); an empty or duplicate `token_env`; an empty or duplicate tool name. An **unknown** tool name stops the service at start-up through `mcpserver.RestrictTools`. `validate()` can't see the tool registry because `internal/mcpserver` imports `internal/config` (decision 3).
- **D-9** [LOGIC] (S-19 hardening, spec §3.1 "a compromised terminal cannot call LLM tools or document tools"):
  - each MCP session is bound to the token that opened it (another token gets `403`);
  - `GET /files/{fileId}` answers `403` to restricted callers (decision 4);
  - a request without a known caller gets no tools;
  - two callers with the same token value stop start-up;
  - token values never appear in errors or logs.
- **D-10** [DATA] (S-20) Docs:
  - `docs/domain/15-feeding.md` §3, §4 ("нет редактирования" → closing through `finish_feeding`), §5;
  - `docs/mcp/11-journals.md` (§1, §6, §8, §11, §16 and a new §21 for the tool);
  - `docs/mcp/01-overview.md` (the tool lists in §7, §11 and §16, a new §5.1 for tokens, §12 `FORBIDDEN_TOOL`);
  - `docs/mcp/02-files.md` §5.1, `config/config.yaml.dist`, `.env.example`, `CLAUDE.md`, `README.md`.
- **D-11** [DATA] (S-20) The `medical.finish_feeding` description steers Miranda's model to it for "закончила кормить" instead of logging the feeding again, and `medical.log_feeding`'s description points a just-started feeding at it (`TestServer_FinishFeeding_DescriptionSteersMiranda`).
- **D-12** [LOGIC] Every task's commit passes the gate (G). No `go.mod`/`go.sum` change.

---

## Behaviour edges

| # | Situation | Behaviour | Pinned by |
|---|---|---|---|
| E1 | Two devices finish the same feeding at once | Exactly one succeeds; the other gets `INVALID_FEEDING` "already finished", whichever way they interleave (a stale read hits the guarded `UPDATE`'s 0 rows). | `TestFinishFeeding_ConcurrentFinishesOneWins`, `TestFeedingRepository_Finish_GuardedByEndedAtIsNull` |
| E2 | Breast started at 10:00; water logged at 10:10; "закончила" without id | The water entry is skipped: instant entries are never open. The breast feeding is closed. | `TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding` |
| E3 | A voice-logged bottle "смесь 120, съел 90" (no `endedAt`) | Never the default target (it has `eatenMl`). With its `feedingId` it can be finished; the given fields merge over it. | `TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding` |
| E4 | An open feeding started more than 4 h ago | Not a default target ("no open feeding"). With `feedingId`, the default `endedAt` = now fails "more than 4h0m0s after the feeding's start"; a real `endedAt` within start + 4 h works (the terminal's "Указать окончание"). | `TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding`, `TestFinishFeeding_ValidatesTheMergedRow` |
| E5 | Finished within the minute it started (`endedAt` = `startedAt`) | Allowed, as in `log_feeding`; the default breast minutes clamp up to 1. | `TestFinishFeeding_ElapsedMinutesAreClamped` |
| E6 | Elapsed 150 min on one breast side, no minutes given | That side gets 120 (clamped). | `TestFinishFeeding_ElapsedMinutesAreClamped` |
| E7 | Side changed to `both` at finish with one or no minutes | `INVALID_FEEDING` "breastSide both needs leftMinutes and rightMinutes"; the feeding stays open. | `TestFinishFeeding_BothSidesNeedBothMinutes` |
| E8 | A feeding logged with its `endedAt`, or one already finished | `INVALID_FEEDING` "already finished". | `TestFinishFeeding_AlreadyFinished`, `TestServer_FinishFeeding_OtherParentFinishesTheStartedFeeding` |
| E9 | `feedingId` from another card, or one that doesn't exist | The same error text ("no open feeding with feedingId …"); no change to the other card. | `TestFinishFeeding_OtherUsersFeedingLooksMissing`, `TestServer_FinishFeeding_UserIsolation` |
| E10 | A read-only viewer (`shared_with` only) or an unknown user finishes | `USER_NOT_FOUND`, as with `log_feeding`. | `TestServer_FinishFeeding_UserIsolation` |
| E11 | `note` given at finish | Replaces the note given at start ("fields given override", spec §4.2 rule 3). | `TestFinishFeeding_BottleMergesOverStartedFields` |
| E12 | A start re-sent in the same minute (same type and amounts) | Unchanged `log_feeding` behaviour: `duplicate: true`, the same open row. | existing `TestLogFeedings_RepeatedSendIsNotDuplicated` |
| E13 | A restricted token calls a tool outside its list | `FORBIDDEN_TOOL` tool error; the handler never runs; `Warn` log with caller and tool. | `TestRestrictTools_CallOutsideTheListIsForbidden` (every non-listed tool) |
| E14 | A restricted token requests `GET /files/{fileId}` | `403`. That route serves any file by id with no per-user check (ADR 003). | `TestNew_FilesRouteOnlyForUnrestrictedCallers`, `TestBuildCallers_LegacyTokenAndRestrictedCallers` |
| E15 | A session opened with Miranda's token is continued with the terminal's token | `403` from the go-sdk (session bound to `TokenInfo.UserID`). | `TestRestrictTools_SessionIsBoundToItsToken` |
| E16 | A token whose caller has no `ToolAccess` entry, or a request without `TokenInfo` | Sees no tools; every call is `FORBIDDEN_TOOL` (fail closed). `main` always gives every caller an entry. | `TestRestrictTools_ListShowsOnlyTheCallersTools`, `…CallOutsideTheListIsForbidden` |
| E17 | Unknown tool name in `allowed_tools` | The service refuses to start (`main: mcpserver: caller "…": allowed_tools names "…", which is not a registered tool`). | `TestRestrictTools_RejectsUnknownToolNames` |
| E18 | Missing or wrong `Authorization` | `401` as before. The body text is now the SDK's (`no bearer token`, `invalid token`); before it was `missing or malformed Authorization header` and `invalid token`. An empty configured token used to answer `500 server misconfigured`; now `main` refuses to start and `httpserver` never matches an empty token. | `TestNew_MCPRouteNamesTheCaller`, `TestNew_FilesRouteRequiresBearerToken`, `TestBuildCallers_RefusesAMissingOrSharedToken` |
| E19 | Rollback: a config with `auth.tokens` is read by the previous binary | `yaml.v3` `Unmarshal` (no `KnownFields`) ignores the unknown `auth` key: the old binary starts with only the legacy token, and the terminal's calls get `401`. | by construction (`internal/config.Load`) |
| E20 | Two callers configured with the same token value | Start-up error naming both callers, never the value. | `TestBuildCallers_RefusesAMissingOrSharedToken` |

---

## Data-safety analysis: open feedings vs existing readers

**Migration: none needed.**
- Schema: `journal_feeding.ended_at INTEGER` has been nullable since the table was created. `CREATE TABLE IF NOT EXISTS` is unchanged, there is no new column or index, and `schemaMigrations` is untouched.
- `Finish` uses the existing primary key and `user_id`.
- Existing rows are written only when a `finish_feeding` call targets them, and only if their `ended_at` is still `NULL`.
- `log_feeding` has always stored `ended_at = NULL` whenever no end was named. Most voice-logged feedings ("в 9 смесь 120") have no end. So rows with `ended_at IS NULL` already exist in production and every reader already copes with them.
- The allowlist touches no table.

**Every reader of `journal_feeding`** (`grep -rn "journal_feeding\|FeedingRepository\|ListFeedings\|\.feedings\." --include='*.go'`). Only `internal/storage/feeding.go` contains SQL for it. Each reader, and what it does with `ended_at IS NULL`:

| Reader | What it does with an open feeding (`ended_at IS NULL`) | Change? |
|---|---|---|
| `storage.scanFeeding` (`Get`, `ListByUser`) | `sql.NullInt64` → `Feeding.EndedAt == nil` (`timePtr`). | No |
| `pipeline.ListFeedings` → `medical.list_feedings` | Display only; `FeedingOutput.EndedAt` is `omitempty`, so the entry has no `endedAt` key. The terminal derives "open" from §4.4 on its side. | No (an explicit `open` flag is open question 5) |
| `pipeline.findSameFeeding`/`sameFeeding` (`log_feeding` duplicate check) | Ignores `EndedAt`. An identical start re-sent in the same minute returns the open row as `duplicate` (E12). After a finish, a re-log with the same start differs in minutes or ml and is stored, which is why the tool descriptions steer to `finish_feeding` (D-11). | No (spec §4.2 "Unchanged") |
| `pipeline.DeleteFeeding` → `medical.delete_feeding` | Deletes open and closed rows alike. | No |
| `ask.FeedingProvider` (`medical.ask` "feedings"), also built by `cmd/medical-dev` for `medical-dev ask` | Never reads `EndedAt`. An open feeding counts as one feeding of its type; a breast one without minutes shows as "у N без длительности", a bottle without `eatenMl` as "без объёма в сумму не вошли"; intervals and "последнее кормление" use `StartedAt`. That is a correct reading of a feeding in progress, and the existing `TestFeedingProvider_DaySummary` (whose `aDay()` rows all have no `EndedAt`, two of them without amounts) already pins it. | No (spec §4.2 "Unchanged") |
| `internal/backup` | `VACUUM INTO`, schema-agnostic. | No |
| Timeline, profile, FTS, embeddings | Never see journal rows (ADR 011 §1.3; `TestLogFeedings_EveryTypeWritesJournalOnly`). | No |
| Charts | The medical card draws none. The terminal's day charts are computed terminal-side (spec §5.4), out of scope. | n/a |

**Only new behaviour:** `pipeline.FinishFeeding` is the only code that reads `EndedAt` to decide anything (`isOpenFeeding`, the "already finished" check).

**Production rows it can reach:** an existing open-looking voice row (breast without minutes, or a bottle without `eatenMl`, started in the last 4 h) can become the default target of "закончила кормить". That is the intended semantics. Older rows are reachable only by an explicit `feedingId` with a valid `endedAt`.

**Before the deploy:** Task 8 takes a backup.

---

## File Structure

| File | Action | Responsibility |
|------|--------|---------------|
| `internal/storage/feeding.go`, `feeding_test.go` | Modify | T1: `FeedingPatch`, `FeedingRepository.Finish` (guarded `UPDATE`) |
| `internal/pipeline/feedings.go`, `feedings_test.go` | Modify | T2: `FeedingFinish`, `Pipeline.FinishFeeding`, `isOpenFeeding`, `mergeFeedingFinish`, `elapsedBreastMinutes`; `validateFeedingText` extracted from `prepareFeeding` |
| `internal/mcpserver/feedings.go`, `feedings_test.go`, `server_test.go` | Modify | T3: the `medical.finish_feeding` tool and its description; `log_feeding` description pointer |
| `docs/domain/15-feeding.md`, `docs/mcp/11-journals.md`, `docs/mcp/01-overview.md` | Modify | T3: finish_feeding docs (S-20) |
| `internal/config/config.go`, `config_test.go` | Modify | T4: `AuthConfig`, `AuthTokenConfig`, `LegacyAuthTokenName`, `Config.AuthTokens`, `validateAuthTokens`; import grouping fix |
| `internal/httpserver/auth.go` | Rewrite | T5: `Caller`, `requireCaller` (go-sdk `auth.RequireBearerToken`), `requireFiles` |
| `internal/httpserver/server.go`, `server_test.go` | Modify | T5: `New(…, callers []Caller)` |
| `cmd/miranda-medical-card/main.go` | Modify (T5, T7) | T5: one-line adapter (legacy token as `default`); T7: `buildCallers`, `RestrictTools`, `callerNames` |
| `internal/mcpserver/access.go`, `access_test.go` | Create | T6: `ToolAccess`, `RestrictTools`, `toolAllowlist`, `registeredTools`; HTTP end-to-end tests |
| `internal/mcpserver/errors.go` | Modify | T6: `codeForbiddenTool` |
| `internal/mcpserver/server_test.go` | Modify (T3, T6) | T3: tool list; T6: `newTestServer` extracted from `newTestSessionWithStore` |
| `cmd/miranda-medical-card/main_test.go` | Modify | T7: `buildCallers` tests |
| `config/config.yaml.dist`, `.env.example`, `CLAUDE.md`, `README.md`, `docs/mcp/01-overview.md`, `docs/mcp/02-files.md` | Modify | T7: token/allowlist docs (S-19, S-20) |

**Dependencies (blockedBy):**
- T2 needs T1; T3 needs T2 (each uses the layer below).
- T4 needs nothing.
- T5 needs T4: its `main.go` adapter uses `config.LegacyAuthTokenName`.
- T6 needs T3 (its terminal allowlist names `medical.finish_feeding`, which `RestrictTools` checks against the registry; both edit `server_test.go`) and T5 (its tests serve through `httpserver.New` with `Caller`s).
- T7 needs T4, T5 and T6 (`main.go` chain T5 → T7).
- T8 (owner) needs all.

**Parallel-safe:** {T1 → T2 → T3} ∥ {T4 → T5}; then T6, then T7. None edits `go.mod`/`go.sum`; never run `go mod tidy` without `-diff`.

**Test time:** the whole suite takes ~25 s under `-race` on the scratch machine; the new tests add under 2 s.

---

### Task 1: `storage.FeedingRepository.Finish`

**Files:**
- Modify: `internal/storage/feeding.go`
- Test: `internal/storage/feeding_test.go`

**Dependencies:** none

The storage half of D-1: a single `UPDATE` guarded by `ended_at IS NULL`, owner-scoped by `user_id`, which reports `ErrNotFound` on 0 rows, like `sqliteSleepRepository.Finish`. `FeedingPatch` is written as given (nil → `NULL`), because the pipeline has already merged it.

- [ ] **Step 1: Write the failing tests** (append to `internal/storage/feeding_test.go`)

~~~diff
diff --git a/internal/storage/feeding_test.go b/internal/storage/feeding_test.go
--- a/internal/storage/feeding_test.go
+++ b/internal/storage/feeding_test.go
@@ -91,3 +91,51 @@ func TestFeedingRepository_ListByUser_DateRange(t *testing.T) {
 	require.NoError(t, err)
 	require.Len(t, got, 2)
 }
+
+// TestFeedingRepository_Finish_GuardedByEndedAtIsNull is the storage half of
+// medical.finish_feeding's concurrency guard: the UPDATE only matches a row
+// that is still open, so of two finishes of the same feeding exactly one
+// writes and the other gets ErrNotFound — never a silent overwrite of the
+// first one's end and amounts.
+func TestFeedingRepository_Finish_GuardedByEndedAtIsNull(t *testing.T) {
+	ctx := context.Background()
+	repo := storage.NewFeedingRepository(newTestStore(t))
+	start := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
+	open, err := repo.Add(ctx, storage.Feeding{UserID: "kid", LoggedBy: "mom", Type: storage.FeedingTypeFormula, StartedAt: start,
+		OfferedMl: fip(120), FormulaName: "Nutrilon 1"})
+	require.NoError(t, err)
+
+	end := start.Add(20 * time.Minute)
+	done, err := repo.Finish(ctx, open.ID, "kid", storage.FeedingPatch{EndedAt: end, EatenMl: fip(90), OfferedMl: fip(120), FormulaName: "Nutrilon 1", Note: "срыгнул"})
+	require.NoError(t, err)
+	require.True(t, done.EndedAt.Equal(end))
+	require.Equal(t, 90, *done.EatenMl)
+	require.Equal(t, 120, *done.OfferedMl)
+	require.Equal(t, "срыгнул", done.Note)
+	require.Equal(t, "mom", done.LoggedBy, "finishing never changes who logged the start")
+	require.True(t, done.StartedAt.Equal(start), "finishing never moves the start")
+
+	_, err = repo.Finish(ctx, open.ID, "kid", storage.FeedingPatch{EndedAt: end.Add(time.Minute), EatenMl: fip(10)})
+	require.ErrorIs(t, err, storage.ErrNotFound, "a second finish must not match an already finished row")
+	got, err := repo.Get(ctx, open.ID, "kid")
+	require.NoError(t, err)
+	require.True(t, got.EndedAt.Equal(end), "the losing finish must not overwrite the end")
+	require.Equal(t, 90, *got.EatenMl, "the losing finish must not overwrite the amounts")
+}
+
+func TestFeedingRepository_Finish_IsOwnerScoped(t *testing.T) {
+	ctx := context.Background()
+	repo := storage.NewFeedingRepository(newTestStore(t))
+	open, err := repo.Add(ctx, storage.Feeding{UserID: "kid", Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideLeft})
+	require.NoError(t, err)
+
+	_, err = repo.Finish(ctx, open.ID, "someone_else", storage.FeedingPatch{EndedAt: time.Now().UTC(), BreastSide: storage.BreastSideLeft, LeftMinutes: fip(10)})
+	require.ErrorIs(t, err, storage.ErrNotFound)
+	got, err := repo.Get(ctx, open.ID, "kid")
+	require.NoError(t, err)
+	require.Nil(t, got.EndedAt, "a non-owner's Finish must not close the feeding")
+	require.Nil(t, got.LeftMinutes)
+
+	_, err = repo.Finish(ctx, "feed_missing", "kid", storage.FeedingPatch{EndedAt: time.Now().UTC()})
+	require.ErrorIs(t, err, storage.ErrNotFound)
+}
~~~

- [ ] **Step 2: Run them to verify they fail** (verified against the parent commit `8905b20`)

Run: `go test ./internal/storage/ -run TestFeedingRepository_Finish`
Expected: FAIL (build):
```
internal/storage/feeding_test.go:109:20: repo.Finish undefined (type storage.FeedingRepository has no field or method Finish)
internal/storage/feeding_test.go:109:56: undefined: storage.FeedingPatch
```

- [ ] **Step 3: Implement**

~~~diff
diff --git a/internal/storage/feeding.go b/internal/storage/feeding.go
--- a/internal/storage/feeding.go
+++ b/internal/storage/feeding.go
@@ -68,6 +68,22 @@ type FeedingFood struct {
 	FirstTime bool
 }
 
+// FeedingPatch is what Finish writes onto an open feeding: its end and
+// the amount fields after medical.finish_feeding's merge. Every field is
+// written exactly as given — nil stores NULL, "" stores "" — because the
+// caller (internal/pipeline.FinishFeeding) has already merged the request
+// over the stored row and validated the result as a whole.
+type FeedingPatch struct {
+	EndedAt      time.Time
+	BreastSide   string
+	LeftMinutes  *int
+	RightMinutes *int
+	EatenMl      *int
+	OfferedMl    *int
+	FormulaName  string
+	Note         string
+}
+
 // FeedingRepository is journal_feeding's repository. Like
 // FetalMovementRepository it has no aggregate query: totals are computed
 // in Go by internal/ask.FeedingProvider over a ListByUser range.
@@ -75,6 +91,12 @@ type FeedingRepository interface {
 	// Add stores f and its Foods in one transaction.
 	Add(ctx context.Context, f Feeding) (Feeding, error)
 	Get(ctx context.Context, id, userID string) (Feeding, error)
+	// Finish closes the open feeding id (one with no EndedAt) with patch
+	// and returns the stored row. ErrNotFound if id isn't userID's or is
+	// already finished: the UPDATE matches only ended_at IS NULL, so of two
+	// concurrent finishes exactly one writes. Type, StartedAt, LoggedBy and
+	// Foods never change.
+	Finish(ctx context.Context, id, userID string, patch FeedingPatch) (Feeding, error)
 	// Remove deletes the feeding; its foods go with it (ON DELETE CASCADE).
 	Remove(ctx context.Context, id, userID string) error
 	// ListByUser returns userID's feedings with StartedAt inside filter,
@@ -151,6 +173,21 @@ func (r *sqliteFeedingRepository) Get(ctx context.Context, id, userID string) (F
 	return feedings[0], nil
 }
 
+func (r *sqliteFeedingRepository) Finish(ctx context.Context, id, userID string, patch FeedingPatch) (Feeding, error) {
+	res, err := r.db.ExecContext(ctx, `
+		UPDATE journal_feeding SET ended_at = ?, breast_side = ?, left_minutes = ?, right_minutes = ?, eaten_ml = ?, offered_ml = ?, formula_name = ?, note = ?
+		WHERE id = ? AND user_id = ? AND ended_at IS NULL`,
+		patch.EndedAt.Unix(), patch.BreastSide, nullInt(patch.LeftMinutes), nullInt(patch.RightMinutes),
+		nullInt(patch.EatenMl), nullInt(patch.OfferedMl), patch.FormulaName, patch.Note, id, userID)
+	if err != nil {
+		return Feeding{}, fmt.Errorf("storage: finish feeding: %w", err)
+	}
+	if n, _ := res.RowsAffected(); n == 0 {
+		return Feeding{}, ErrNotFound
+	}
+	return r.Get(ctx, id, userID)
+}
+
 func (r *sqliteFeedingRepository) Remove(ctx context.Context, id, userID string) error {
 	if _, err := r.db.ExecContext(ctx, `DELETE FROM journal_feeding WHERE id = ? AND user_id = ?`, id, userID); err != nil {
 		return fmt.Errorf("storage: remove feeding: %w", err)
~~~

- [ ] **Step 4: Run the tests and verify they pass**

Run: `go test ./internal/storage/ -run TestFeedingRepository -race -count=1`
Expected: PASS (the three existing feeding tests too).

- [ ] **Step 5: Prove the tests can fail (mutation check, then revert)**

1. In `Finish`, change `WHERE id = ? AND user_id = ? AND ended_at IS NULL` to `WHERE id = ? AND user_id = ?`. Expected: `TestFeedingRepository_Finish_GuardedByEndedAtIsNull` fails with `Expected error with "storage: not found" in chain but got nil` / "a second finish must not match an already finished row".
2. Drop `AND user_id = ?` (and the `userID` argument). Expected: `TestFeedingRepository_Finish_IsOwnerScoped` fails with "a non-owner's Finish must not close the feeding".

Revert both (`git checkout -- internal/storage/feeding.go` after re-applying Step 3, or undo by hand).

- [ ] **Step 6: Verify**

Run the gate (G). Expected: `fmt-clean`, `0 issues.`, every package `ok`, no tidy diff.

- [ ] **Step 7: Commit**

```bash
git add internal/storage/feeding.go internal/storage/feeding_test.go
git commit -m "storage: FeedingRepository.Finish closes an open feeding" -m "The UPDATE matches only ended_at IS NULL, so of two concurrent finishes
exactly one writes (the medical.finish_feeding concurrency guard)." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 2: `pipeline.FinishFeeding`

**Files:**
- Modify: `internal/pipeline/feedings.go`
- Test: `internal/pipeline/feedings_test.go`

**Dependencies:** Task 1

Implements D-1..D-4 below the MCP layer, following spec §4.2 rules 1–6:
- `feedingToFinish` resolves the target:
  - by id through `Get(id, userID)`, so another card's id is plain "not found";
  - otherwise the latest `isOpenFeeding` row among `ListByUser(from now − 4 h)`.
- The checks: "already finished", type, then the `endedAt` bounds.
- `mergeFeedingFinish` overlays the given fields. One breast side without any minutes gets `elapsedBreastMinutes`; `both` needs both minutes.
- The merged row then goes through the **same** `validateFeedingAmounts` and `validateFeedingText` as `log_feeding`. `validateFeedingText` is extracted from `prepareFeeding` unchanged, so the rule exists once.
- The guarded `Finish` maps `ErrNotFound` to "already finished".
- Every error wraps `ErrInvalidFeeding`, which the MCP layer maps to `INVALID_FEEDING`.

- [ ] **Step 1: Write the failing tests** (in `internal/pipeline/feedings_test.go`)

~~~diff
diff --git a/internal/pipeline/feedings_test.go b/internal/pipeline/feedings_test.go
--- a/internal/pipeline/feedings_test.go
+++ b/internal/pipeline/feedings_test.go
@@ -2,6 +2,8 @@ package pipeline_test
 
 import (
 	"context"
+	"strings"
+	"sync"
 	"testing"
 	"time"
 
@@ -147,3 +149,216 @@ func TestDeleteFeeding_OwnerScopedIdempotent(t *testing.T) {
 	require.NoError(t, err)
 	require.False(t, deleted)
 }
+
+// startFeeding logs one open feeding (no endedAt) for "kid", as both the
+// baby terminal and Miranda do on "начала кормить".
+func startFeeding(t *testing.T, p *pipeline.Pipeline, e pipeline.FeedingEntry) storage.Feeding {
+	t.Helper()
+	logged, err := p.LogFeedings(context.Background(), "kid", "mom", []pipeline.FeedingEntry{e})
+	require.NoError(t, err)
+	require.Nil(t, logged[0].Feeding.EndedAt)
+	return logged[0].Feeding
+}
+
+func TestFinishFeeding_BreastOneSideDefaultsMinutesToElapsed(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)
+	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideLeft})
+
+	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EndedAt: tp(start.Add(25 * time.Minute))})
+	require.NoError(t, err)
+	require.True(t, done.EndedAt.Equal(start.Add(25*time.Minute)))
+	require.Equal(t, 25, *done.LeftMinutes, "one side, no minutes given: that side gets the elapsed time")
+	require.Nil(t, done.RightMinutes)
+	require.Equal(t, "mom", done.LoggedBy, "loggedBy stays whoever noted the start")
+}
+
+func TestFinishFeeding_ElapsedMinutesAreClamped(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)
+	long := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideRight})
+	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: long.ID, EndedAt: tp(start.Add(150 * time.Minute))})
+	require.NoError(t, err)
+	require.Equal(t, 120, *done.RightMinutes, "elapsed 150 min is clamped to the 120 a stated value may have")
+
+	start2 := start.Add(2 * time.Hour)
+	short := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start2, BreastSide: storage.BreastSideLeft})
+	done, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: short.ID, EndedAt: &start2})
+	require.NoError(t, err)
+	require.Equal(t, 1, *done.LeftMinutes, "finished within its first minute: clamped up to 1")
+}
+
+func TestFinishFeeding_BothSidesNeedBothMinutes(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
+	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideLeft})
+
+	_, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, BreastSide: storage.BreastSideBoth, LeftMinutes: ip(10)})
+	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
+	require.ErrorContains(t, err, "breastSide both needs leftMinutes and rightMinutes")
+
+	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, BreastSide: storage.BreastSideBoth, LeftMinutes: ip(10), RightMinutes: ip(12)})
+	require.NoError(t, err, "the refused finish left the feeding open")
+	require.Equal(t, storage.BreastSideBoth, done.BreastSide, "the side given at finish overrides the started one")
+	require.Equal(t, 10, *done.LeftMinutes)
+	require.Equal(t, 12, *done.RightMinutes)
+}
+
+func TestFinishFeeding_BottleMergesOverStartedFields(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
+	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: &start, OfferedMl: ip(120), FormulaName: "Nutrilon 1", Note: "старт"})
+
+	_, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(150)})
+	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
+	require.ErrorContains(t, err, "offeredMl (120) is less than eatenMl (150)", "the stored offeredMl takes part in the merged check")
+
+	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(90), Note: " срыгнул "})
+	require.NoError(t, err)
+	require.Equal(t, 90, *done.EatenMl)
+	require.Equal(t, 120, *done.OfferedMl, "a field not given keeps the started value")
+	require.Equal(t, "Nutrilon 1", done.FormulaName)
+	require.Equal(t, "срыгнул", done.Note, "a field given overrides the stored one")
+}
+
+// TestFinishFeeding_ValidatesTheMergedRow is S-17: the merged row passes
+// log_feeding's rules, and water and solids have no duration to finish.
+func TestFinishFeeding_ValidatesTheMergedRow(t *testing.T) {
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-90 * time.Minute).Truncate(time.Minute)
+	breast := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: &start, BreastSide: storage.BreastSideLeft})
+	bottle := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeExpressedMilk, StartedAt: tp(start.Add(time.Minute))})
+	water := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: tp(start.Add(2 * time.Minute)), EatenMl: ip(20)})
+	solids := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeSolids, StartedAt: tp(start.Add(3 * time.Minute)), Foods: []storage.FeedingFood{{Food: "кабачок"}}})
+	forgotten := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: tp(start.Add(-6 * time.Hour)), BreastSide: storage.BreastSideRight})
+
+	for name, tc := range map[string]struct {
+		fin  pipeline.FeedingFinish
+		want string
+	}{
+		"water has no duration":       {pipeline.FeedingFinish{FeedingID: water.ID}, "water and solids"},
+		"solids have no duration":     {pipeline.FeedingFinish{FeedingID: solids.ID}, "water and solids"},
+		"end before start":            {pipeline.FeedingFinish{FeedingID: breast.ID, EndedAt: tp(start.Add(-time.Minute))}, "endedAt is before the feeding's start"},
+		"now is over 4h after start":  {pipeline.FeedingFinish{FeedingID: forgotten.ID}, "more than 4h0m0s after the feeding's start"},
+		"end in the future":           {pipeline.FeedingFinish{FeedingID: breast.ID, EndedAt: tp(time.Now().Add(3 * time.Hour))}, "endedAt is in the future"},
+		"minutes out of range":        {pipeline.FeedingFinish{FeedingID: breast.ID, LeftMinutes: ip(600)}, "leftMinutes must be 1..120"},
+		"minutes contradict the side": {pipeline.FeedingFinish{FeedingID: breast.ID, RightMinutes: ip(10)}, "rightMinutes is set but breastSide is left"},
+		"unknown side":                {pipeline.FeedingFinish{FeedingID: breast.ID, BreastSide: "middle"}, "breastSide must be left, right or both"},
+		"ml on breast":                {pipeline.FeedingFinish{FeedingID: breast.ID, EatenMl: ip(60)}, "eatenMl is not allowed for type breast"},
+		"minutes on a bottle":         {pipeline.FeedingFinish{FeedingID: bottle.ID, LeftMinutes: ip(10)}, "leftMinutes is not allowed for type expressed_milk"},
+		"formula name on breast milk": {pipeline.FeedingFinish{FeedingID: bottle.ID, FormulaName: "Nan"}, "formulaName is not allowed for type expressed_milk"},
+		"litres passed as ml":         {pipeline.FeedingFinish{FeedingID: bottle.ID, EatenMl: ip(1200)}, "eatenMl must be 0..500"},
+		"note too long":               {pipeline.FeedingFinish{FeedingID: bottle.ID, Note: string(make([]rune, 501))}, "at most 500 characters"},
+		"unknown feedingId":           {pipeline.FeedingFinish{FeedingID: "feed_missing"}, "no open feeding with feedingId"},
+	} {
+		_, err := p.FinishFeeding(context.Background(), "kid", tc.fin)
+		require.ErrorIs(t, err, pipeline.ErrInvalidFeeding, name)
+		require.ErrorContains(t, err, tc.want, name)
+	}
+
+	got, _, err := p.ListFeedings(context.Background(), "kid", start.Add(-time.Hour), time.Now(), storage.FeedingTypeBreast, 0)
+	require.NoError(t, err)
+	require.Nil(t, got[0].EndedAt, "every refused finish left the feeding open")
+}
+
+func TestFinishFeeding_AlreadyFinished(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
+	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: &start})
+	_, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(90)})
+	require.NoError(t, err)
+
+	_, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(10)})
+	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
+	require.ErrorContains(t, err, "already finished")
+
+	logged, err := p.LogFeedings(ctx, "kid", "mom", []pipeline.FeedingEntry{{Type: storage.FeedingTypeFormula, StartedAt: tp(start.Add(time.Minute)), EndedAt: tp(start.Add(20 * time.Minute)), EatenMl: ip(60)}})
+	require.NoError(t, err)
+	_, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: logged[0].Feeding.ID})
+	require.ErrorContains(t, err, "already finished", "a feeding logged with its end is finished from the start")
+}
+
+// TestFinishFeeding_ConcurrentFinishesOneWins is S-15's race: two devices
+// finishing the same feeding at once — exactly one succeeds, the other
+// gets INVALID_FEEDING "already finished" whichever way they interleave.
+func TestFinishFeeding_ConcurrentFinishesOneWins(t *testing.T) {
+	p, _ := newJournalPipeline(t)
+	start := time.Now().Add(-time.Hour).Truncate(time.Minute)
+	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeExpressedMilk, StartedAt: &start})
+
+	var wg sync.WaitGroup
+	errs := make([]error, 8)
+	for i := range errs {
+		wg.Add(1)
+		go func() {
+			defer wg.Done()
+			_, errs[i] = p.FinishFeeding(context.Background(), "kid", pipeline.FeedingFinish{FeedingID: open.ID, EatenMl: ip(10 * (i + 1))})
+		}()
+	}
+	wg.Wait()
+	ok := 0
+	for _, err := range errs {
+		if err == nil {
+			ok++
+			continue
+		}
+		require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
+		require.ErrorContains(t, err, "already finished")
+	}
+	require.Equal(t, 1, ok, "exactly one concurrent finish wins")
+}
+
+// TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding is S-16: without
+// feedingId the target is the most recent open breast/bottle feeding
+// started within 4 h — an instant water/solids entry or a bottle already
+// logged with its amount is never "open", however recent.
+func TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	now := time.Now().Truncate(time.Minute)
+	stale := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: tp(now.Add(-5 * time.Hour)), BreastSide: storage.BreastSideLeft})
+	older := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, StartedAt: tp(now.Add(-3 * time.Hour)), BreastSide: storage.BreastSideRight})
+	latest := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: tp(now.Add(-40 * time.Minute)), OfferedMl: ip(120)})
+	startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeFormula, StartedAt: tp(now.Add(-20 * time.Minute)), EatenMl: ip(60)})
+	startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeWater, StartedAt: tp(now.Add(-10 * time.Minute)), EatenMl: ip(20)})
+
+	done, err := p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{EatenMl: ip(100)})
+	require.NoError(t, err)
+	require.Equal(t, latest.ID, done.ID, "skips the water and the bottle that already has its amount")
+
+	done, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{EndedAt: tp(now.Add(-150 * time.Minute))})
+	require.NoError(t, err)
+	require.Equal(t, older.ID, done.ID, "then the next open one")
+	require.Equal(t, 30, *done.RightMinutes)
+
+	_, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{})
+	require.ErrorIs(t, err, pipeline.ErrInvalidFeeding)
+	require.ErrorContains(t, err, "no open feeding", "a feeding started over 4 h ago is never the default target")
+
+	done, err = p.FinishFeeding(ctx, "kid", pipeline.FeedingFinish{FeedingID: stale.ID, EndedAt: tp(now.Add(-4 * time.Hour))})
+	require.NoError(t, err, "with its feedingId and a real endedAt the stale one can still be finished")
+	require.Equal(t, 60, *done.LeftMinutes)
+}
+
+// TestFinishFeeding_OtherUsersFeedingLooksMissing is the pipeline half of
+// S-18: a feeding of another card is "no open feeding", word for word the
+// same as an id that does not exist.
+func TestFinishFeeding_OtherUsersFeedingLooksMissing(t *testing.T) {
+	ctx := context.Background()
+	p, _ := newJournalPipeline(t)
+	open := startFeeding(t, p, pipeline.FeedingEntry{Type: storage.FeedingTypeBreast, BreastSide: storage.BreastSideLeft})
+
+	_, errOther := p.FinishFeeding(ctx, "other_kid", pipeline.FeedingFinish{FeedingID: open.ID})
+	_, errMissing := p.FinishFeeding(ctx, "other_kid", pipeline.FeedingFinish{FeedingID: "feed_missing"})
+	require.ErrorIs(t, errOther, pipeline.ErrInvalidFeeding)
+	require.Equal(t, strings.Replace(errMissing.Error(), "feed_missing", open.ID, 1), errOther.Error())
+
+	list, _, err := p.ListFeedings(ctx, "kid", time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "", 0)
+	require.NoError(t, err)
+	require.Nil(t, list[0].EndedAt, "the other card's finish must not touch it")
+}
~~~

- [ ] **Step 2: Run them to verify they fail** (verified against the Task 1 commit)

Run: `go test ./internal/pipeline/ -run TestFinishFeeding`
Expected: FAIL (build):
```
internal/pipeline/feedings_test.go:169:17: p.FinishFeeding undefined (type *pipeline.Pipeline has no field or method FinishFeeding)
internal/pipeline/feedings_test.go:169:52: undefined: pipeline.FeedingFinish
```

- [ ] **Step 3: Implement**

~~~diff
diff --git a/internal/pipeline/feedings.go b/internal/pipeline/feedings.go
--- a/internal/pipeline/feedings.go
+++ b/internal/pipeline/feedings.go
@@ -4,6 +4,8 @@ import (
 	"context"
 	"errors"
 	"fmt"
+	"math"
+	"slices"
 	"strings"
 	"time"
 	"unicode/utf8"
@@ -11,8 +13,8 @@ import (
 	"github.com/archer-developer/miranda-medical-card/internal/storage"
 )
 
-// ErrInvalidFeeding wraps every validation failure of LogFeedings — the
-// MCP layer maps it to INVALID_FEEDING.
+// ErrInvalidFeeding wraps every validation failure of LogFeedings and
+// FinishFeeding — the MCP layer maps it to INVALID_FEEDING.
 var ErrInvalidFeeding = errors.New("invalid feeding")
 
 // Bounds from docs/adr/011-journals.md §4: wide enough for any real
@@ -136,12 +138,21 @@ func prepareFeeding(e FeedingEntry, now time.Time) (storage.Feeding, error) {
 	if err := validateFeedingAmounts(f); err != nil {
 		return storage.Feeding{}, err
 	}
-	if utf8.RuneCountInString(f.Note) > maxFeedingTextRunes || utf8.RuneCountInString(f.FormulaName) > maxFeedingTextRunes {
-		return storage.Feeding{}, fmt.Errorf("note and formulaName must be at most %d characters", maxFeedingTextRunes)
+	if err := validateFeedingText(f); err != nil {
+		return storage.Feeding{}, err
 	}
 	return f, nil
 }
 
+// validateFeedingText bounds the free-text fields, shared by LogFeedings
+// and FinishFeeding.
+func validateFeedingText(f storage.Feeding) error {
+	if utf8.RuneCountInString(f.Note) > maxFeedingTextRunes || utf8.RuneCountInString(f.FormulaName) > maxFeedingTextRunes {
+		return fmt.Errorf("note and formulaName must be at most %d characters", maxFeedingTextRunes)
+	}
+	return nil
+}
+
 // validateFeedingAmounts enforces docs/adr/011-journals.md §4's table: the
 // unit is fixed by the field, and each type may only carry its own fields.
 // A field from another type is an error, never silently dropped — eatenG
@@ -289,3 +300,166 @@ func (p *Pipeline) ListFeedings(ctx context.Context, userID string, from, to tim
 	}
 	return filtered, false, nil
 }
+
+// finishableFeedingTypes are the types that have a duration: a feeding of
+// one of them can be started open (log_feeding without endedAt) and closed
+// by FinishFeeding. Water and solids are logged instantly with their amount.
+var finishableFeedingTypes = []string{storage.FeedingTypeBreast, storage.FeedingTypeExpressedMilk, storage.FeedingTypeFormula}
+
+// FeedingFinish is medical.finish_feeding's request
+// (docs/mcp/11-journals.md §21). A nil or empty field keeps the value the
+// feeding was started with; a given one overrides it.
+type FeedingFinish struct {
+	// FeedingID "" means the latest open feeding (see isOpenFeeding)
+	// started within maxFeedingDuration.
+	FeedingID string
+	// EndedAt nil means now.
+	EndedAt      *time.Time
+	BreastSide   string
+	LeftMinutes  *int
+	RightMinutes *int
+	EatenMl      *int
+	OfferedMl    *int
+	FormulaName  string
+	Note         string
+}
+
+// FinishFeeding closes one of userID's open feedings — "закончила кормить"
+// after a log_feeding without endedAt, from Miranda or the baby terminal
+// (docs/domain/15-feeding.md §4). The given fields are merged over the
+// stored row and the result must pass every rule a logged feeding does;
+// for one breast side with no minutes at all, that side gets the elapsed
+// time. No duplicate check, no LLM. The feeding keeps its loggedBy, type
+// and start — like FinishSleep, whoever noted the start logged it.
+//
+// The write is guarded by ended_at IS NULL (storage.FeedingRepository.Finish),
+// so when two devices finish the same feeding at once exactly one
+// succeeds and the other gets "already finished".
+func (p *Pipeline) FinishFeeding(ctx context.Context, userID string, fin FeedingFinish) (storage.Feeding, error) {
+	now := time.Now().UTC()
+	open, err := p.feedingToFinish(ctx, userID, strings.TrimSpace(fin.FeedingID), now)
+	if err != nil {
+		return storage.Feeding{}, err
+	}
+	if open.EndedAt != nil {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: feeding %s is already finished", ErrInvalidFeeding, open.ID)
+	}
+	if !slices.Contains(finishableFeedingTypes, open.Type) {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: only breast, expressed_milk and formula feedings can be finished — water and solids are logged with their amount, not started and finished", ErrInvalidFeeding)
+	}
+
+	end := now
+	if fin.EndedAt != nil {
+		end = fin.EndedAt.UTC()
+	}
+	end = end.Truncate(time.Minute)
+	switch {
+	case end.After(now.Add(maxFeedingFutureSkew)):
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: endedAt is in the future", ErrInvalidFeeding)
+	case end.Before(open.StartedAt):
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: endedAt is before the feeding's start (%s UTC)", ErrInvalidFeeding, open.StartedAt.Format("2006-01-02 15:04"))
+	case end.Sub(open.StartedAt) > maxFeedingDuration:
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: endedAt is more than %s after the feeding's start (%s UTC) — pass the real endedAt, or delete the feeding (medical.delete_feeding) and log it again", ErrInvalidFeeding, maxFeedingDuration, open.StartedAt.Format("2006-01-02 15:04"))
+	}
+
+	merged := mergeFeedingFinish(open, fin)
+	merged.EndedAt = &end
+	if merged.Type == storage.FeedingTypeBreast && merged.LeftMinutes == nil && merged.RightMinutes == nil {
+		switch merged.BreastSide {
+		case storage.BreastSideLeft:
+			merged.LeftMinutes = elapsedBreastMinutes(merged.StartedAt, end)
+		case storage.BreastSideRight:
+			merged.RightMinutes = elapsedBreastMinutes(merged.StartedAt, end)
+		}
+	}
+	if merged.Type == storage.FeedingTypeBreast && merged.BreastSide == storage.BreastSideBoth && (merged.LeftMinutes == nil || merged.RightMinutes == nil) {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: breastSide both needs leftMinutes and rightMinutes — the split between the sides can't be guessed from the elapsed time", ErrInvalidFeeding)
+	}
+	if err := validateFeedingAmounts(merged); err != nil {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: %s", ErrInvalidFeeding, err)
+	}
+	if err := validateFeedingText(merged); err != nil {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: %s", ErrInvalidFeeding, err)
+	}
+
+	done, err := p.feedings.Finish(ctx, open.ID, userID, storage.FeedingPatch{
+		EndedAt: end, BreastSide: merged.BreastSide, LeftMinutes: merged.LeftMinutes, RightMinutes: merged.RightMinutes,
+		EatenMl: merged.EatenMl, OfferedMl: merged.OfferedMl, FormulaName: merged.FormulaName, Note: merged.Note,
+	})
+	if errors.Is(err, storage.ErrNotFound) {
+		// Open when read above, gone or closed now: another device won.
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: feeding %s is already finished", ErrInvalidFeeding, open.ID)
+	}
+	if err != nil {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w", err)
+	}
+	return done, nil
+}
+
+// feedingToFinish resolves FeedingFinish.FeedingID. Someone else's id is
+// reported exactly like an unknown one — the caller can't tell "exists but
+// not yours" from "doesn't exist" (docs/mcp/01-overview.md §11).
+func (p *Pipeline) feedingToFinish(ctx context.Context, userID, id string, now time.Time) (storage.Feeding, error) {
+	if id != "" {
+		f, err := p.feedings.Get(ctx, id, userID)
+		if errors.Is(err, storage.ErrNotFound) {
+			return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: no open feeding with feedingId %q", ErrInvalidFeeding, id)
+		}
+		if err != nil {
+			return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w", err)
+		}
+		return f, nil
+	}
+	since := now.Add(-maxFeedingDuration)
+	recent, err := p.feedings.ListByUser(ctx, userID, storage.DateRange{From: &since})
+	if err != nil {
+		return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w", err)
+	}
+	for i := len(recent) - 1; i >= 0; i-- { // ListByUser is oldest first
+		if isOpenFeeding(recent[i]) {
+			return recent[i], nil
+		}
+	}
+	return storage.Feeding{}, fmt.Errorf("pipeline: finish feeding: %w: no open feeding started in the last %s — if the feeding is over, log it whole with medical.log_feeding (startedAt and endedAt)", ErrInvalidFeeding, maxFeedingDuration)
+}
+
+// isOpenFeeding is the open-feeding definition the default target uses,
+// the same one the baby terminal shows as a running timer: no end, a type
+// with a duration, and none of the amounts a finished feeding gets. A
+// voice-logged "смесь 120, съел 90" has no endedAt either, but it is a
+// complete record, never a feeding still going.
+func isOpenFeeding(f storage.Feeding) bool {
+	return f.EndedAt == nil && slices.Contains(finishableFeedingTypes, f.Type) &&
+		f.LeftMinutes == nil && f.RightMinutes == nil && f.EatenMl == nil
+}
+
+// mergeFeedingFinish overlays the fields fin gives on f.
+func mergeFeedingFinish(f storage.Feeding, fin FeedingFinish) storage.Feeding {
+	if s := strings.TrimSpace(fin.BreastSide); s != "" {
+		f.BreastSide = s
+	}
+	for _, field := range []struct{ dst, src **int }{
+		{&f.LeftMinutes, &fin.LeftMinutes}, {&f.RightMinutes, &fin.RightMinutes},
+		{&f.EatenMl, &fin.EatenMl}, {&f.OfferedMl, &fin.OfferedMl},
+	} {
+		if *field.src != nil {
+			*field.dst = *field.src
+		}
+	}
+	if s := strings.TrimSpace(fin.FormulaName); s != "" {
+		f.FormulaName = s
+	}
+	if s := strings.TrimSpace(fin.Note); s != "" {
+		f.Note = s
+	}
+	return f
+}
+
+// elapsedBreastMinutes is the default for a one-side breast feeding
+// finished without minutes: the whole elapsed time on that side, rounded
+// and clamped into the 1..maxFeedingBreastMinutes a stated value must fit.
+func elapsedBreastMinutes(start, end time.Time) *int {
+	m := int(math.Round(end.Sub(start).Minutes()))
+	m = max(1, min(m, maxFeedingBreastMinutes))
+	return &m
+}
~~~

- [ ] **Step 4: Run the tests and verify they pass**

Run: `go test ./internal/pipeline/ -run 'TestFinishFeeding|TestLogFeedings|TestListFeedings|TestDeleteFeeding' -race -count=3`
Expected: PASS three times. The existing `log_feeding` tests still pass, which proves the `validateFeedingText` extraction didn't change them.

- [ ] **Step 5: Prove the tests can fail (mutation check, then revert)**

1. Make the `both` check unreachable (`if false && merged.BreastSide == storage.BreastSideBoth && …`). Expected: `TestFinishFeeding_BothSidesNeedBothMinutes` fails.
2. In `isOpenFeeding`, drop `&& f.EatenMl == nil`. Expected: `TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding` fails: the bottle already logged with `eatenMl` becomes the target.
3. In `elapsedBreastMinutes`, delete the clamp line `m = max(1, min(m, maxFeedingBreastMinutes))`. Expected: `TestFinishFeeding_ElapsedMinutesAreClamped` fails (150 min is rejected as `rightMinutes must be 1..120`).
4. In `FinishFeeding`, pass `""` instead of `strings.TrimSpace(fin.FeedingID)` to `feedingToFinish`. Expected: `…_ValidatesTheMergedRow`, `…_AlreadyFinished`, `…_ConcurrentFinishesOneWins` and `…_DefaultTargetIsTheLatestOpenFeeding` fail.

Revert each.

- [ ] **Step 6: Verify**

Run the gate (G). Expected: as in Task 1.

- [ ] **Step 7: Commit**

```bash
git add internal/pipeline/feedings.go internal/pipeline/feedings_test.go
git commit -m "pipeline: FinishFeeding merges, validates and closes an open feeding" -m "Without a feedingId it targets the latest open breast/bottle feeding
started within 4 h; one breast side without minutes gets the elapsed
time, both sides need both minutes; the merged row passes log_feeding's
rules. Another card's feeding reads exactly like an unknown id." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 3: The `medical.finish_feeding` tool and its docs

**Files:**
- Modify: `internal/mcpserver/feedings.go`, `docs/domain/15-feeding.md`, `docs/mcp/11-journals.md`, `docs/mcp/01-overview.md`
- Test: `internal/mcpserver/feedings_test.go`, `internal/mcpserver/server_test.go`

**Dependencies:** Task 2

The tool follows `finish_sleep`'s handler shape:
- `resolveWritableSubject` (D-4);
- `parseOptionalJournalTime` in the subject's timezone;
- `INVALID_FEEDING` / `STORAGE_ERROR`;
- `Content` left `nil`, so the SDK mirrors `StructuredContent` (`requireContentMirrorsStructured`).

The description is the S-20 steering text. `log_feeding`'s description gains one sentence that points a just-started feeding at `finish_feeding`. The docs change in the same commit, per `CLAUDE.md` ("Keep docs in the same change").

The test struct `feedingOut` gains `EndedAt` and `RightMinutes`; gofmt realigns its fields, which is the only change to the existing lines.

- [ ] **Step 1: Write the failing tests**

~~~diff
diff --git a/internal/mcpserver/feedings_test.go b/internal/mcpserver/feedings_test.go
--- a/internal/mcpserver/feedings_test.go
+++ b/internal/mcpserver/feedings_test.go
@@ -1,6 +1,8 @@
 package mcpserver_test
 
 import (
+	"context"
+	"strings"
 	"testing"
 	"time"
 
@@ -12,18 +14,20 @@ import (
 )
 
 type feedingOut struct {
-	FeedingID   string `json:"feedingId"`
-	Type        string `json:"type"`
-	StartedAt   string `json:"startedAt"`
-	BreastSide  string `json:"breastSide"`
-	LeftMinutes *int   `json:"leftMinutes"`
-	EatenMl     *int   `json:"eatenMl"`
-	OfferedMl   *int   `json:"offeredMl"`
-	FormulaName string `json:"formulaName"`
-	Note        string `json:"note"`
-	LoggedBy    string `json:"loggedBy"`
-	Duplicate   bool   `json:"duplicate"`
-	Foods       []struct {
+	FeedingID    string `json:"feedingId"`
+	Type         string `json:"type"`
+	StartedAt    string `json:"startedAt"`
+	EndedAt      string `json:"endedAt"`
+	BreastSide   string `json:"breastSide"`
+	LeftMinutes  *int   `json:"leftMinutes"`
+	RightMinutes *int   `json:"rightMinutes"`
+	EatenMl      *int   `json:"eatenMl"`
+	OfferedMl    *int   `json:"offeredMl"`
+	FormulaName  string `json:"formulaName"`
+	Note         string `json:"note"`
+	LoggedBy     string `json:"loggedBy"`
+	Duplicate    bool   `json:"duplicate"`
+	Foods        []struct {
 		Food      string `json:"food"`
 		EatenG    *int   `json:"eatenG"`
 		FirstTime bool   `json:"firstTime"`
@@ -134,3 +138,131 @@ func TestServer_Feedings_AccessRules(t *testing.T) {
 	badType := callTool(t, session, "medical.list_feedings", map[string]any{"userId": "mom", "subjectId": "kid", "from": day, "to": day, "type": "juice"})
 	require.True(t, badType.IsError)
 }
+
+func TestServer_FinishFeeding_OtherParentFinishesTheStartedFeeding(t *testing.T) {
+	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
+	day := yesterdayMinsk()
+
+	started := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
+		"userId": "mom", "subjectId": "kid",
+		"entries": []map[string]any{{"type": "breast", "startedAt": day + "T06:00", "breastSide": "left"}},
+	}))
+	require.Empty(t, started.Entries[0].EndedAt, "started without endedAt: an open feeding")
+
+	result := callTool(t, session, "medical.finish_feeding", map[string]any{
+		"userId": "dad", "subjectId": "kid", "feedingId": started.Entries[0].FeedingID, "endedAt": day + "T06:25",
+	})
+	require.False(t, result.IsError, "%v", result.Content)
+	done := requireContentMirrorsStructured[feedingOut](t, result)
+	require.Equal(t, started.Entries[0].FeedingID, done.FeedingID)
+	require.Equal(t, day+" 06:25", done.EndedAt, "local time echoed back in the baby's timezone")
+	require.Equal(t, 25, *done.LeftMinutes, "one side without minutes: the elapsed time")
+	require.Equal(t, "mom", done.LoggedBy, "loggedBy stays whoever started it")
+
+	again := callTool(t, session, "medical.finish_feeding", map[string]any{
+		"userId": "mom", "subjectId": "kid", "feedingId": started.Entries[0].FeedingID, "endedAt": day + "T06:30",
+	})
+	require.True(t, again.IsError)
+	require.Contains(t, errorText(again), "INVALID_FEEDING")
+	require.Contains(t, errorText(again), "already finished")
+}
+
+func TestServer_FinishFeeding_DefaultsToTheLatestOpenFeeding(t *testing.T) {
+	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
+	start := time.Now().Add(-30 * time.Minute).Format(time.RFC3339)
+	started := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
+		"userId": "mom", "subjectId": "kid",
+		"entries": []map[string]any{{"type": "formula", "startedAt": start, "offeredMl": 120, "formulaName": "Nutrilon 1"}},
+	}))
+
+	done := requireContentMirrorsStructured[feedingOut](t, callTool(t, session, "medical.finish_feeding", map[string]any{
+		"userId": "dad", "subjectId": "kid", "eatenMl": 90,
+	}))
+	require.Equal(t, started.Entries[0].FeedingID, done.FeedingID)
+	require.NotEmpty(t, done.EndedAt, "endedAt defaults to now")
+	require.Equal(t, 90, *done.EatenMl)
+	require.Equal(t, 120, *done.OfferedMl)
+
+	none := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "dad", "subjectId": "kid"})
+	require.True(t, none.IsError)
+	require.Contains(t, errorText(none), "INVALID_FEEDING")
+	require.Contains(t, errorText(none), "no open feeding")
+}
+
+func TestServer_FinishFeeding_RejectsWrongShape(t *testing.T) {
+	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
+	day := yesterdayMinsk()
+	logged := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
+		"userId": "mom", "subjectId": "kid",
+		"entries": []map[string]any{
+			{"type": "water", "startedAt": day + "T10:00", "eatenMl": 20},
+			{"type": "breast", "startedAt": day + "T11:00", "breastSide": "left"},
+		},
+	}))
+	water, breast := logged.Entries[0].FeedingID, logged.Entries[1].FeedingID
+
+	for name, args := range map[string]map[string]any{
+		"water":            {"feedingId": water, "endedAt": day + "T10:05"},
+		"both, no minutes": {"feedingId": breast, "endedAt": day + "T11:20", "breastSide": "both"},
+		"ml on breast":     {"feedingId": breast, "endedAt": day + "T11:20", "eatenMl": 60},
+		"unparseable time": {"feedingId": breast, "endedAt": "в 11:20"},
+		"end before start": {"feedingId": breast, "endedAt": day + "T10:59"},
+	} {
+		args["userId"], args["subjectId"] = "mom", "kid"
+		result := callTool(t, session, "medical.finish_feeding", args)
+		require.True(t, result.IsError, name)
+		require.Contains(t, errorText(result), "INVALID_FEEDING", name)
+	}
+}
+
+// TestServer_FinishFeeding_UserIsolation is S-18: finishing needs the
+// caller in the baby's writable_with, exactly like log_feeding, and a
+// feeding from another card is indistinguishable from one that doesn't
+// exist — neither the refusal nor the error text reveals it.
+func TestServer_FinishFeeding_UserIsolation(t *testing.T) {
+	users := append(feedingUsers(), config.UserConfig{ID: "neighbor"},
+		config.UserConfig{ID: "neighbor_kid", SharedWith: []string{"neighbor"}, WritableWith: []string{"neighbor"}})
+	session := newTestSession(t, llmtest.New("fake"), users)
+	day := yesterdayMinsk()
+	started := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.log_feeding", map[string]any{
+		"userId": "mom", "subjectId": "kid",
+		"entries": []map[string]any{{"type": "breast", "startedAt": day + "T06:00", "breastSide": "right"}},
+	}))
+	id := started.Entries[0].FeedingID
+
+	readOnly := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "grandma", "subjectId": "kid", "feedingId": id, "endedAt": day + "T06:20"})
+	require.True(t, readOnly.IsError, "shared_with alone must not allow finishing")
+	require.Contains(t, errorText(readOnly), "USER_NOT_FOUND")
+
+	stranger := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "stranger", "subjectId": "kid", "feedingId": id, "endedAt": day + "T06:20"})
+	require.True(t, stranger.IsError)
+	require.Contains(t, errorText(stranger), "USER_NOT_FOUND")
+
+	foreign := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "neighbor", "subjectId": "neighbor_kid", "feedingId": id, "endedAt": day + "T06:20"})
+	missing := callTool(t, session, "medical.finish_feeding", map[string]any{"userId": "neighbor", "subjectId": "neighbor_kid", "feedingId": "feed_missing", "endedAt": day + "T06:20"})
+	require.True(t, foreign.IsError)
+	require.Contains(t, errorText(foreign), "INVALID_FEEDING")
+	require.Equal(t, strings.Replace(errorText(missing), "feed_missing", id, 1), errorText(foreign),
+		"another card's feeding must read exactly like an unknown id")
+
+	list := requireContentMirrorsStructured[feedingsOut](t, callTool(t, session, "medical.list_feedings", map[string]any{
+		"userId": "mom", "subjectId": "kid", "from": day, "to": day}))
+	require.Empty(t, list.Entries[0].EndedAt, "no refused call closed the feeding")
+	require.Nil(t, list.Entries[0].RightMinutes)
+}
+
+// TestServer_FinishFeeding_DescriptionSteersMiranda is S-20: Miranda's
+// model only knows the tools by their descriptions, so "закончила
+// кормить" must lead to finish_feeding, not to a second log_feeding.
+func TestServer_FinishFeeding_DescriptionSteersMiranda(t *testing.T) {
+	session := newTestSession(t, llmtest.New("fake"), feedingUsers())
+	tools, err := session.ListTools(context.Background(), nil)
+	require.NoError(t, err)
+	descriptions := map[string]string{}
+	for _, tool := range tools.Tools {
+		descriptions[tool.Name] = tool.Description
+	}
+	require.Contains(t, descriptions["medical.finish_feeding"], "закончила кормить")
+	require.Contains(t, descriptions["medical.finish_feeding"], "instead of logging it again with medical.log_feeding")
+	require.Contains(t, descriptions["medical.log_feeding"], "medical.finish_feeding", "log_feeding points a started feeding at finish_feeding")
+}
diff --git a/internal/mcpserver/server_test.go b/internal/mcpserver/server_test.go
--- a/internal/mcpserver/server_test.go
+++ b/internal/mcpserver/server_test.go
@@ -150,7 +150,7 @@ func TestServer_ListsAllRegisteredTools(t *testing.T) {
 		"medical.log_event", "medical.delete_event", "medical.decline_planned_action", "medical.complete_planned_action", "medical.resolve_diagnosis",
 		"medical.ask", "medical.profile", "medical.timeline", "medical.planned_actions",
 		"medical.log_fetal_movements", "medical.list_fetal_movements", "medical.delete_fetal_movements",
-		"medical.log_feeding", "medical.list_feedings", "medical.delete_feeding",
+		"medical.log_feeding", "medical.finish_feeding", "medical.list_feedings", "medical.delete_feeding",
 		"medical.log_diaper", "medical.list_diapers", "medical.delete_diaper",
 		"medical.log_sleep", "medical.finish_sleep", "medical.edit_last_sleep", "medical.list_sleeps", "medical.delete_sleep",
 		"medical.log_vital_signs", "medical.list_vital_signs", "medical.delete_vital_sign",
~~~

- [ ] **Step 2: Run them to verify they fail** (verified against the Task 2 commit)

Run: `go test ./internal/mcpserver/ -run 'TestServer_FinishFeeding|TestServer_ListsAllRegisteredTools'`
Expected: FAIL. Every `TestServer_FinishFeeding_*` test fails ("transport-level error calling medical.finish_feeding": unknown tool); `…_DescriptionSteersMiranda` fails with `"" does not contain "закончила кормить"`; `TestServer_ListsAllRegisteredTools` fails with "expected tool medical.finish_feeding to be registered".

- [ ] **Step 3: Implement**

~~~diff
diff --git a/internal/mcpserver/feedings.go b/internal/mcpserver/feedings.go
--- a/internal/mcpserver/feedings.go
+++ b/internal/mcpserver/feedings.go
@@ -14,7 +14,8 @@ import (
 )
 
 // Feeding journal tools (docs/adr/011-journals.md §5, docs/mcp/11-journals.md).
-// Same shape and access rules as fetal_movements.go.
+// Same shape and access rules as fetal_movements.go, plus
+// medical.finish_feeding for a feeding started open (docs/mcp/11-journals.md §21).
 
 const (
 	defaultFeedingListLimit = 50
@@ -34,9 +35,25 @@ func registerFeedingTools(server *mcp.Server, pl *pipeline.Pipeline, gate *userG
 			"names: the plain product in the nominative singular (\"кабачок\", not \"пюре из кабачка Gerber\"; the brand goes in " +
 			"note); firstTime=true only if the user says it's the first time. startedAt is the time the user named, not the " +
 			"time of the message. Symptoms or reactions (rash, vomiting, refusing to eat with a fever) are not stored here — " +
-			"log them with medical.log_event. Re-sending an identical entry is safe: it comes back with duplicate=true.",
+			"log them with medical.log_event. Re-sending an identical entry is safe: it comes back with duplicate=true. A " +
+			"breast or bottle feeding that has only just begun (\"начала кормить, левая грудь\", \"дала бутылочку 120\") is " +
+			"logged without endedAt and without the minutes/eatenMl that aren't known yet, and closed later with " +
+			"medical.finish_feeding — never log it a second time when it ends.",
 	}, logFeedingHandler(pl, gate, locations, logger))
 
+	mcp.AddTool(server, &mcp.Tool{
+		Name: "medical.finish_feeding",
+		Description: "Closes a feeding that is still going — a breast, expressed_milk or formula feeding logged with " +
+			"medical.log_feeding without endedAt (by voice or in the baby terminal) — when the user says it is over: " +
+			"\"закончила кормить\", \"покормила, левая 15 минут\", \"допил 90 из 120\". Use this tool for it instead of logging it again " +
+			"with medical.log_feeding, which would store a second feeding. Without feedingId it closes the baby's most recent " +
+			"unfinished feeding started within the last 4 hours. endedAt is the time the user named (omit for right now). Give " +
+			"only what the user said, with log_feeding's units: breastSide if it changed (both), leftMinutes/rightMinutes, " +
+			"eatenMl/offeredMl in ml, formulaName, note. For one breast side without minutes the service records the elapsed " +
+			"time; for both sides it needs both minutes. Fails with INVALID_FEEDING if there is no open feeding (then, if the " +
+			"user gives both times, log the whole feeding with medical.log_feeding) or it is already finished.",
+	}, finishFeedingHandler(pl, gate, locations, logger))
+
 	mcp.AddTool(server, &mcp.Tool{
 		Name: "medical.list_feedings",
 		Description: "Shows feeding journal entries for a period, newest first — for \"покажи кормления за сегодня\" or \"когда он " +
@@ -167,6 +184,51 @@ func logFeedingHandler(pl *pipeline.Pipeline, gate *userGate, locations map[stri
 	}
 }
 
+// --- medical.finish_feeding ---
+
+type FinishFeedingInput struct {
+	UserID       string `json:"userId" jsonschema:"Who is finishing the feeding."`
+	SubjectID    string `json:"subjectId,omitempty" jsonschema:"Whose journal — normally the baby's user_id (e.g. \"kid\"), never a display name. Requires the caller in their writable_with. Omit only for the caller's own journal."`
+	FeedingID    string `json:"feedingId,omitempty" jsonschema:"The feeding to finish, as returned by medical.log_feeding or medical.list_feedings. Omit for the baby's most recent unfinished feeding started within the last 4 hours."`
+	EndedAt      string `json:"endedAt,omitempty" jsonschema:"When the feeding ended: local time YYYY-MM-DDTHH:MM (in the baby's timezone), or RFC 3339 with an offset. The time the user named, not the time of the message. Omit only for right now."`
+	BreastSide   string `json:"breastSide,omitempty" jsonschema:"breast only: left, right or both — only if it differs from the side the feeding was started with."`
+	LeftMinutes  *int   `json:"leftMinutes,omitempty" jsonschema:"breast only: minutes on the left breast, integer, only if stated."`
+	RightMinutes *int   `json:"rightMinutes,omitempty" jsonschema:"breast only: minutes on the right breast, integer, only if stated."`
+	EatenMl      *int   `json:"eatenMl,omitempty" jsonschema:"expressed_milk, formula: ml actually drunk, integer, only if stated in ml. 0 if the baby refused."`
+	OfferedMl    *int   `json:"offeredMl,omitempty" jsonschema:"expressed_milk, formula: ml in the bottle, integer, only if stated."`
+	FormulaName  string `json:"formulaName,omitempty" jsonschema:"formula only: the formula's name/brand, if stated."`
+	Note         string `json:"note,omitempty" jsonschema:"Anything that didn't fit the fields, in the user's own words. Replaces the note the feeding was started with."`
+}
+
+func finishFeedingHandler(pl *pipeline.Pipeline, gate *userGate, locations map[string]*time.Location, logger *slog.Logger) mcp.ToolHandlerFor[FinishFeedingInput, FeedingOutput] {
+	return func(ctx context.Context, _ *mcp.CallToolRequest, in FinishFeedingInput) (*mcp.CallToolResult, FeedingOutput, error) {
+		subjectID, err := gate.resolveWritableSubject(in.UserID, in.SubjectID)
+		if err != nil {
+			return nil, FeedingOutput{}, err
+		}
+		loc := subjectLocation(locations, subjectID)
+		ended, ok := parseOptionalJournalTime(in.EndedAt, loc)
+		if !ok {
+			return nil, FeedingOutput{}, mcpError(codeInvalidFeeding, "endedAt must be YYYY-MM-DDTHH:MM (local time) or RFC 3339 with an offset, got %q", in.EndedAt)
+		}
+		done, err := pl.FinishFeeding(ctx, subjectID, pipeline.FeedingFinish{
+			FeedingID: in.FeedingID, EndedAt: ended, BreastSide: in.BreastSide,
+			LeftMinutes: in.LeftMinutes, RightMinutes: in.RightMinutes, EatenMl: in.EatenMl, OfferedMl: in.OfferedMl,
+			FormulaName: in.FormulaName, Note: in.Note,
+		})
+		if err != nil {
+			if errors.Is(err, pipeline.ErrInvalidFeeding) {
+				return nil, FeedingOutput{}, mcpError(codeInvalidFeeding, "%v", err)
+			}
+			logger.Error("finish_feeding failed", "userId", in.UserID, "subjectId", subjectID, "error", err)
+			return nil, FeedingOutput{}, mcpError(codeStorageError, "%v", err)
+		}
+		logger.Info("finish_feeding", "userId", in.UserID, "subjectId", subjectID, "feedingId", done.ID)
+		// Content deliberately left nil — see events.go's logEventHandler.
+		return nil, feedingOutput(done, loc), nil
+	}
+}
+
 // --- medical.list_feedings ---
 
 type ListFeedingsInput struct {
~~~

- [ ] **Step 4: Run the tests and verify they pass**

Run: `go test ./internal/mcpserver/ -race -count=1`
Expected: PASS (the whole package).

- [ ] **Step 5: Prove the tests can fail (mutation check, then revert)**

1. In `finishFeedingHandler`, replace `gate.resolveWritableSubject` with `gate.resolveSubject`. Expected: `TestServer_FinishFeeding_UserIsolation` fails with "shared_with alone must not allow finishing".
2. Remove `закончила кормить` from the description. Expected: `TestServer_FinishFeeding_DescriptionSteersMiranda` fails.

Revert both.

- [ ] **Step 6: Update the docs**

~~~diff
diff --git a/docs/domain/15-feeding.md b/docs/domain/15-feeding.md
--- a/docs/domain/15-feeding.md
+++ b/docs/domain/15-feeding.md
@@ -50,7 +50,7 @@ Knowledge Provider (`../adr/011-journals.md` §2).
 | `loggedBy` | string | ✅ | Кто записал — например, «кто кормил». |
 | `type` | enum | ✅ | §2. |
 | `startedAt` | timestamp | ✅ | Начало, с точностью до минуты. |
-| `endedAt` | timestamp | ❌ | Конец, не раньше начала и не позже чем через 4 часа. |
+| `endedAt` | timestamp | ❌ | Конец, не раньше начала и не позже чем через 4 часа. Пустой у мгновенной записи (вода, прикорм, бутылочка «съел 90») и у кормления, которое ещё идёт (§4). |
 | `breastSide` | enum | только `breast` | `left` \| `right` \| `both`. Обязателен и без минут: «покормила из правой» — всё равно кормление из правой. |
 | `leftMinutes`, `rightMinutes` | integer | ❌ | Только `breast`, 1–120, и только для стороны из `breastSide`. |
 | `eatenMl` | integer | ❌ | 0–500. `0` — предложили, но не пил; пустое — объём не назван. |
@@ -73,7 +73,17 @@ Knowledge Provider (`../adr/011-journals.md` §2).
 - Объёма грудного молока не существует — для груди только число кормлений и минуты.
 - Кормление, совпадающее с существующим по минуте, типу, количествам и продуктам, повторно не создаётся
   — то же кормление, записанное вторым родителем, остаётся одним.
-- Нет записи в Timeline, FTS, Embeddings; нет LLM-обработки; нет редактирования.
+- Нет записи в Timeline, FTS, Embeddings; нет LLM-обработки. Редактирования нет, кроме закрытия через
+  `medical.finish_feeding` (`../mcp/11-journals.md` §21): кормление грудью, сцеженным молоком или смесью
+  можно начать без `endedAt` и без минут/`eatenMl` («начала кормить») и закрыть позже — тот же
+  родитель или другой, голосом через Miranda или в терминале. Закрытие ставит `endedAt` и дописывает
+  названные поля поверх записанных при старте; результат проходит все проверки новой записи. Тип,
+  начало, продукты и `loggedBy` не меняются. Вода и прикорм не закрываются — у них нет длительности.
+- **Открытое кормление** — без `endedAt`, типа `breast`/`expressed_milk`/`formula`, без `leftMinutes`,
+  `rightMinutes` и `eatenMl`. Без `feedingId` закрывается самое позднее открытое, начатое не раньше
+  чем 4 часа назад; более старое — только по `feedingId` и с настоящим `endedAt`.
+- Закрытие атомарно: `UPDATE … WHERE … AND ended_at IS NULL` — из двух одновременных закрытий одного
+  кормления проходит ровно одно, второе получает `INVALID_FEEDING` «already finished».
 - Реакции (сыпь, рвота) в журнале не хранятся — это `SelfReportedEvent` (`12-self-reported-events.md`).
   `firstTime` позволяет `medical.ask` связать «новый продукт → сыпь на следующий день».
 
@@ -86,6 +96,7 @@ Knowledge Provider (`../adr/011-journals.md` §2).
 ```text
 Add(f Feeding) (Feeding, error)              // кормление и продукты — в одной транзакции
 Get(id, userId string) (Feeding, error)
+Finish(id, userId string, patch FeedingPatch) (Feeding, error)  // только открытое: ... AND ended_at IS NULL
 Remove(id, userId string) error              // продукты удаляются каскадом
 ListByUser(userId string, filter DateRange) ([]Feeding, error)  // старые первыми, с продуктами
 ```
diff --git a/docs/mcp/01-overview.md b/docs/mcp/01-overview.md
--- a/docs/mcp/01-overview.md
+++ b/docs/mcp/01-overview.md
@@ -233,6 +233,8 @@ medical.delete_fetal_movements
 
 medical.log_feeding
 
+medical.finish_feeding
+
 medical.list_feedings
 
 medical.delete_feeding
@@ -402,7 +404,7 @@ string, необязательный, по умолчанию равен userId
 
 Идентификатор пользователя, чьи данные требуется получить, если он отличается от `userId`. Используется, когда один член семьи спрашивает о данных другого — например, родитель спрашивает про здоровье ребёнка.
 
-Поддерживается Tools для чтения агрегированных данных — `medical.ask`, `medical.profile`, `medical.timeline`, `medical.planned_actions`, `medical.list_documents`, `medical.list_fetal_movements`, `medical.list_feedings`, `medical.list_diapers`, `medical.list_sleeps`, `medical.list_vital_signs` — и, отдельно, Tools записи `medical.log_event`, `medical.log_fetal_movements`, `medical.log_feeding`, `medical.log_diaper`, `medical.log_sleep`, `medical.finish_sleep`, `medical.log_vital_signs` (см. ниже «Запись в чужую карту»). Не поддерживается у `medical.upload_document`, `medical.reprocess_document`, `medical.decline_planned_action`, `medical.complete_planned_action`, `medical.resolve_diagnosis`, `medical.start_medication`, `medical.complete_medication`.
+Поддерживается Tools для чтения агрегированных данных — `medical.ask`, `medical.profile`, `medical.timeline`, `medical.planned_actions`, `medical.list_documents`, `medical.list_fetal_movements`, `medical.list_feedings`, `medical.list_diapers`, `medical.list_sleeps`, `medical.list_vital_signs` — и, отдельно, Tools записи `medical.log_event`, `medical.log_fetal_movements`, `medical.log_feeding`, `medical.finish_feeding`, `medical.log_diaper`, `medical.log_sleep`, `medical.finish_sleep`, `medical.log_vital_signs` (см. ниже «Запись в чужую карту»). Не поддерживается у `medical.upload_document`, `medical.reprocess_document`, `medical.decline_planned_action`, `medical.complete_planned_action`, `medical.resolve_diagnosis`, `medical.start_medication`, `medical.complete_medication`.
 
 `shared_with` никогда не даёт права изменять, удалять или добавлять чужие данные — только читать.
 
@@ -412,7 +414,7 @@ string, необязательный, по умолчанию равен userId
 его `shared_with`, см. `../domain/02-user.md` §4, `../adr/011-journals.md` §3) — например, родитель
 записывает симптом ребёнка, партнёр — шевеления. С ним:
 
-- `medical.log_event`, `medical.log_fetal_movements`, `medical.log_feeding`, `medical.log_diaper`, `medical.log_sleep`, `medical.finish_sleep` и `medical.log_vital_signs` принимают `subjectId` и пишут в его карту;
+- `medical.log_event`, `medical.log_fetal_movements`, `medical.log_feeding`, `medical.finish_feeding`, `medical.log_diaper`, `medical.log_sleep`, `medical.finish_sleep` и `medical.log_vital_signs` принимают `subjectId` и пишут в его карту;
 - `medical.delete_event`, `medical.delete_fetal_movements`, `medical.delete_feeding`, `medical.delete_diaper`, `medical.delete_sleep` и `medical.delete_vital_sign` находят запись и в картах, где `userId`
   есть в `writable_with` (владелец определяется по самой записи, как у ресурсных Tools ниже).
 
@@ -519,7 +521,8 @@ string, необязательный, по умолчанию равен userId
 | `medical.log_fetal_movements` | Запись шевелений плода в журнал |
 | `medical.list_fetal_movements` | Показ записей журнала шевелений за период (без итогов) |
 | `medical.delete_fetal_movements` | Удаление записи журнала шевелений |
-| `medical.log_feeding` | Запись кормлений ребёнка в журнал |
+| `medical.log_feeding` | Запись кормлений ребёнка в журнал (в том числе начатого — без времени окончания) |
+| `medical.finish_feeding` | Закрытие начатого кормления — «закончила кормить» |
 | `medical.list_feedings` | Показ записей журнала кормлений за период (без итогов) |
 | `medical.delete_feeding` | Удаление записи журнала кормлений |
 | `medical.log_diaper` | Запись смен подгузника ребёнка в журнал |
diff --git a/docs/mcp/11-journals.md b/docs/mcp/11-journals.md
--- a/docs/mcp/11-journals.md
+++ b/docs/mcp/11-journals.md
@@ -24,7 +24,7 @@
 
 Журналы — высокочастотные однородные записи, которые пользователь вносит сам: десятки в сутки, одна и
 та же форма, числа вместо текста (см. `../adr/011-journals.md` §2). Журналов четыре: шевеления плода
-(`../domain/16-fetal-movement.md`, §2–4), кормления ребёнка (`../domain/15-feeding.md`, §8–11),
+(`../domain/16-fetal-movement.md`, §2–4), кормления ребёнка (`../domain/15-feeding.md`, §8–11, §21),
 подгузники (`../domain/17-diaper.md`, §12–14) и сон (`../domain/18-sleep.md`, §15–20).
 
 В отличие от `medical.log_event` (`07-events.md`):
@@ -151,7 +151,7 @@
 |------|----------|
 | `USER_NOT_FOUND` | Неизвестный пользователь или нет доступа к `subjectId` |
 | `INVALID_FETAL_MOVEMENTS` | Некорректные поля шевелений: время в будущем или в неизвестном формате, `count`/`windowMinutes` вне диапазона, пустой `entries`, нет `from`/`to` |
-| `INVALID_FEEDING` | Некорректные поля кормления: неизвестный `type`, поле не своего типа, нет `breastSide`/`foods`, значение вне диапазона, `offeredMl < eatenMl`, время в будущем |
+| `INVALID_FEEDING` | Некорректные поля кормления: неизвестный `type`, поле не своего типа, нет `breastSide`/`foods`, значение вне диапазона, `offeredMl < eatenMl`, время в будущем; у `finish_feeding` ещё — нет открытого кормления, кормление уже закрыто, вода/прикорм (§21) |
 | `STORAGE_ERROR` | Ошибка хранения |
 
 ---
@@ -203,6 +203,9 @@
 Поле не своего типа — ошибка `INVALID_FEEDING`, не молча отброшенное значение. Дробные числа
 отклоняются схемой. Все записи проверяются до записи первой.
 
+Кормление, которое только началось («начала кормить, левая»), записывается без `endedAt` и без ещё
+неизвестных минут/`eatenMl` и закрывается потом `medical.finish_feeding` (§21) — не второй записью.
+
 ## Ответ
 
 ```json
@@ -241,6 +244,12 @@
   → medical.log_feeding(subjectId: kid, entries: [{type: breast, breastSide: both, leftMinutes: 10, rightMinutes: 10, ...},
                                                    {type: formula, offeredMl: 120, eatenMl: 90, ...}])
 
+"начала кормить, левая"
+  → medical.log_feeding(subjectId: kid, entries: [{type: breast, breastSide: left}])   -- открытое кормление
+
+"закончила кормить"  /  "закончила в 6:40"
+  → medical.finish_feeding(subjectId: kid, endedAt: "…T06:40")   -- левая получает минуты от начала до конца
+
 "дали 3 ложки кабачка, первый раз"
   → medical.log_feeding(entries: [{type: solids, foods: [{food: "кабачок", firstTime: true}], note: "3 ложки"}])
 
@@ -374,8 +383,9 @@
 
 # 16. Tool: medical.finish_sleep
 
-Закрывает открытый сон ребёнка — отметка «проснулся». Одно из двух исключений из правила журналов «без
-редактирования», второе — `medical.edit_last_sleep` (§17; `../adr/013-diaper-and-sleep-journals.md` §4.2).
+Закрывает открытый сон ребёнка — отметка «проснулся». Одно из исключений из правила журналов «без
+редактирования», другие — `medical.edit_last_sleep` (§17; `../adr/013-diaper-and-sleep-journals.md` §4.2) и
+`medical.finish_feeding` (§21).
 
 | Поле | Тип | Обязательно | Описание |
 |------|-----|-------------|----------|
@@ -467,3 +477,42 @@
   → medical.log_event(subjectId: kid) — симптом, не журнал
 ```
 
+---
+
+# 21. Tool: medical.finish_feeding
+
+Закрывает кормление, которое ещё идёт, — «закончила кормить». Кормление начато `medical.log_feeding` без
+`endedAt` (§8) голосом через Miranda или в терминале; закрыть его может любой из `writable_with`, не только
+тот, кто начал. Описание инструмента прямо направляет модель Miranda сюда вместо повторного
+`medical.log_feeding`, который сохранил бы второе кормление.
+
+| Поле | Тип | Обязательно | Описание |
+|------|-----|-------------|----------|
+| `userId` | string | ✅ | Кто закрывает. |
+| `subjectId` | string | ❌ | Чей журнал. Требует `writable_with`. |
+| `feedingId` | string | ❌ | Какое кормление. По умолчанию — самое позднее **открытое** (`../domain/15-feeding.md` §4: без `endedAt`, `breast`/`expressed_milk`/`formula`, без `leftMinutes`/`rightMinutes`/`eatenMl`), начатое не раньше чем 4 часа назад. |
+| `endedAt` | string | ❌ | Когда закончили (местное время или RFC 3339). По умолчанию — сейчас. |
+| `breastSide` | enum | ❌ | Только `breast`: `left` \| `right` \| `both`, если сторона изменилась. |
+| `leftMinutes`, `rightMinutes` | integer | ❌ | Только `breast`, 1–120. |
+| `eatenMl`, `offeredMl` | integer | ❌ | Только `expressed_milk`/`formula`, 0–500, `eatenMl` ≤ `offeredMl`. |
+| `formulaName` | string | ❌ | Только `formula`. |
+| `note` | string | ❌ | Заменяет заметку, записанную при старте. |
+
+Ответ — закрытое кормление в форме одной записи §8 (без `duplicate`).
+
+Правила:
+
+- Названные поля заменяют записанные при старте, остальные остаются; итог проверяется всеми правилами §8
+  (поля по типу, диапазоны, `eatenMl` ≤ `offeredMl`), а `endedAt` — не раньше начала, не позже чем через
+  4 часа после него и не в будущем.
+- Одна сторона груди без минут — этой стороне ставится всё время от начала до `endedAt` (1–120 мин).
+  `both` требует обе минуты: деление между сторонами не угадывается.
+- Проверки на повтор нет; LLM и пересборки профиля нет; `type`, `startedAt`, продукты и `loggedBy` не
+  меняются.
+- Запись — `UPDATE … WHERE id = ? AND user_id = ? AND ended_at IS NULL`: из двух одновременных закрытий
+  одного кормления проходит ровно одно, второе получает «already finished».
+
+Ошибка `INVALID_FEEDING` — нет открытого кормления (если известны оба времени — `medical.log_feeding` с
+`startedAt` и `endedAt`); кормление уже закрыто; вода или прикорм; итог не проходит проверки §8. Чужой или
+несуществующий `feedingId` — одна и та же ошибка «no open feeding», без указания причины. Без права записи
+— `USER_NOT_FOUND`, как у `log_feeding`. Отказ оставляет кормление открытым.
~~~

- [ ] **Step 7: Verify**

Run the gate (G). Then check the doc cross-references: `grep -n "§21" docs/mcp/11-journals.md docs/domain/15-feeding.md`. Expected: the new section and its five references.

- [ ] **Step 8: Commit**

```bash
git add internal/mcpserver/feedings.go internal/mcpserver/feedings_test.go internal/mcpserver/server_test.go docs/domain/15-feeding.md docs/mcp/11-journals.md docs/mcp/01-overview.md
git commit -m "Add medical.finish_feeding: close a feeding started without endedAt" -m "The tool description steers Miranda's model to it for \"закончила
кормить\" instead of a second log_feeding; log_feeding now points a
feeding that has only begun at it. Docs: 15-feeding §3-5, 11-journals
§1/§6/§8/§11/§16 and the new §21, 01-overview tool lists." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 4: `config`: `auth.tokens[]`

**Files:**
- Modify: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Dependencies:** none

D-6 and D-8:
- `AuthTokens()` is the single list the rest of the code uses: `auth_token_env` first as the unrestricted `LegacyAuthTokenName` (`"default"`), then `auth.tokens` in order.
- `Load` trims names, envs and tool names, as it already does for user ids.
- `validateAuthTokens` replaces the old `auth_token_env must not be empty` rule. Its new form, "at least one token", lets `auth_token_env: ""` work once `auth.tokens` covers every caller.
- Unknown tool names are **not** checked here (decision 3): the field's doc comment says so and points at `mcpserver.RestrictTools`.

The import-grouping fix (`claudecode` moved into its own group) makes the file `goimports`-clean, as the gate requires for touched files.

- [ ] **Step 1: Write the failing tests** (append to `internal/config/config_test.go`)

~~~diff
diff --git a/internal/config/config_test.go b/internal/config/config_test.go
--- a/internal/config/config_test.go
+++ b/internal/config/config_test.go
@@ -487,3 +487,100 @@ users:
 	require.Contains(t, err.Error(), "writable_with")
 	require.Contains(t, err.Error(), "shared_with")
 }
+
+// TestLoad_LegacyAuthTokenIsAnUnrestrictedDefaultCaller: a config written
+// before auth.tokens existed keeps working unchanged — auth_token_env is
+// the caller "default" with every tool (docs/mcp/01-overview.md §5).
+func TestLoad_LegacyAuthTokenIsAnUnrestrictedDefaultCaller(t *testing.T) {
+	cfg, err := config.Load(writeYAML(t, `
+users:
+  - id: alex
+`))
+	require.NoError(t, err)
+	require.Equal(t, []config.AuthTokenConfig{{Name: "default", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"}}, cfg.AuthTokens())
+}
+
+func TestLoad_AuthTokensFollowTheLegacyOne(t *testing.T) {
+	cfg, err := config.Load(writeYAML(t, `
+auth:
+  tokens:
+    - name: " baby-terminal "
+      token_env: MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL
+      allowed_tools: [medical.log_feeding, " medical.finish_feeding "]
+    - name: tablet
+      token_env: MEDICAL_CARD_MCP_TOKEN_TABLET
+users:
+  - id: alex
+`))
+	require.NoError(t, err)
+	require.Equal(t, []config.AuthTokenConfig{
+		{Name: "default", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"},
+		{Name: "baby-terminal", TokenEnv: "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL", AllowedTools: []string{"medical.log_feeding", "medical.finish_feeding"}},
+		{Name: "tablet", TokenEnv: "MEDICAL_CARD_MCP_TOKEN_TABLET"},
+	}, cfg.AuthTokens(), "names and tools are trimmed; no allowed_tools means every tool")
+}
+
+func TestLoad_AuthTokensWithoutTheLegacyToken(t *testing.T) {
+	cfg, err := config.Load(writeYAML(t, `
+auth_token_env: ""
+auth:
+  tokens:
+    - name: miranda
+      token_env: MEDICAL_CARD_MCP_TOKEN
+users:
+  - id: alex
+`))
+	require.NoError(t, err)
+	require.Equal(t, []config.AuthTokenConfig{{Name: "miranda", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"}}, cfg.AuthTokens(),
+		"an empty auth_token_env adds no default caller")
+}
+
+func TestLoad_AuthTokenRules(t *testing.T) {
+	for name, tc := range map[string]struct {
+		yaml string
+		want string
+	}{
+		"no token at all": {`
+auth_token_env: ""
+`, "no bearer token configured"},
+		"empty name": {`
+auth:
+  tokens: [{name: " ", token_env: T1}]
+`, "auth.tokens[0].name must not be empty"},
+		"duplicate name": {`
+auth:
+  tokens: [{name: a, token_env: T1}, {name: a, token_env: T2}]
+`, `auth.tokens[1].name "a" is a duplicate`},
+		"name taken by auth_token_env": {`
+auth:
+  tokens: [{name: default, token_env: T1}]
+`, `auth.tokens[0].name "default" is a duplicate`},
+		"empty token_env": {`
+auth:
+  tokens: [{name: a}]
+`, "auth.tokens[0].token_env must not be empty"},
+		"duplicate token_env": {`
+auth:
+  tokens: [{name: a, token_env: T1}, {name: b, token_env: T1}]
+`, `auth.tokens[1].token_env "T1" is already used`},
+		"token_env shared with auth_token_env": {`
+auth:
+  tokens: [{name: a, token_env: MEDICAL_CARD_MCP_TOKEN}]
+`, `auth.tokens[0].token_env "MEDICAL_CARD_MCP_TOKEN" is already used`},
+		"empty tool name": {`
+auth:
+  tokens: [{name: a, token_env: T1, allowed_tools: [medical.list_feedings, " "]}]
+`, "auth.tokens[0].allowed_tools[1] must not be empty"},
+		"duplicate tool name": {`
+auth:
+  tokens: [{name: a, token_env: T1, allowed_tools: [medical.list_feedings, medical.list_feedings]}]
+`, `auth.tokens[0].allowed_tools[1] "medical.list_feedings" is a duplicate`},
+	} {
+		_, err := config.Load(writeYAML(t, tc.yaml+`
+users:
+  - id: alex
+`))
+		require.Error(t, err, name)
+		require.Contains(t, err.Error(), tc.want, name)
+	}
+}
~~~

- [ ] **Step 2: Run them to verify they fail** (verified against the Task 3 commit)

Run: `go test ./internal/config/`
Expected: FAIL (build):
```
internal/config/config_test.go:500:28: undefined: config.AuthTokenConfig
internal/config/config_test.go:500:104: cfg.AuthTokens undefined (type config.Config has no field or method AuthTokens)
```

- [ ] **Step 3: Implement**

~~~diff
diff --git a/internal/config/config.go b/internal/config/config.go
--- a/internal/config/config.go
+++ b/internal/config/config.go
@@ -7,11 +7,12 @@ package config
 
 import (
 	"fmt"
-	"github.com/archer-developer/miranda-llm/claudecode"
 	"os"
 	"strings"
 	"time"
 
+	"github.com/archer-developer/miranda-llm/claudecode"
+
 	"gopkg.in/yaml.v3"
 )
 
@@ -62,8 +63,16 @@ type UserConfig struct {
 
 // Config is the root of the service's configuration tree.
 type Config struct {
-	HTTPAddr     string `yaml:"http_addr"`
+	HTTPAddr string `yaml:"http_addr"`
+	// AuthTokenEnv names the environment variable holding the original,
+	// single shared bearer token (Miranda's). Kept for backward
+	// compatibility: AuthTokens() turns it into the unrestricted caller
+	// LegacyAuthTokenName. May be set to "" once Auth.Tokens lists every
+	// caller.
 	AuthTokenEnv string `yaml:"auth_token_env"`
+	// Auth lists further callers, each with its own token and optional
+	// tool allowlist (docs/mcp/01-overview.md §5).
+	Auth AuthConfig `yaml:"auth"`
 	// PublicBaseURL is the externally reachable http(s) origin (scheme +
 	// host + port, no trailing slash) Miranda uses to reach this service —
 	// e.g. through an SSH tunnel or the local network, whatever the actual
@@ -88,6 +97,47 @@ type Config struct {
 	Backup        BackupConfig    `yaml:"backup"`
 }
 
+// LegacyAuthTokenName is the caller name AuthTokens() gives AuthTokenEnv's
+// token; an auth.tokens entry can't take it while auth_token_env is set.
+const LegacyAuthTokenName = "default"
+
+// AuthConfig lists the bearer tokens the service accepts besides the
+// legacy auth_token_env.
+type AuthConfig struct {
+	Tokens []AuthTokenConfig `yaml:"tokens"`
+}
+
+// AuthTokenConfig is one caller of /mcp: a name, the environment variable
+// holding its token (secrets never go in YAML), and the MCP tools it may
+// use. The baby terminal is the motivating case — its token may only call
+// the deterministic journal and card-reading tools, so a compromised
+// terminal can't reach medical.ask, documents or files.
+type AuthTokenConfig struct {
+	// Name identifies the caller in logs and binds each MCP session to
+	// the token that opened it.
+	Name     string `yaml:"name"`
+	TokenEnv string `yaml:"token_env"`
+	// AllowedTools restricts the token to these tool names: tools/list
+	// shows only them and tools/call of any other tool fails with
+	// FORBIDDEN_TOOL. Empty means every tool, as with auth_token_env. A
+	// restricted token can't use GET /files/{fileId} either. Names are
+	// checked against the registered tools at startup
+	// (mcpserver.RestrictTools) — validate() can't, since the tool list
+	// lives in internal/mcpserver, which imports this package.
+	AllowedTools []string `yaml:"allowed_tools"`
+}
+
+// AuthTokens returns every caller the service accepts: AuthTokenEnv first,
+// as the unrestricted LegacyAuthTokenName (when set), then Auth.Tokens in
+// order.
+func (c Config) AuthTokens() []AuthTokenConfig {
+	var tokens []AuthTokenConfig
+	if c.AuthTokenEnv != "" {
+		tokens = append(tokens, AuthTokenConfig{Name: LegacyAuthTokenName, TokenEnv: c.AuthTokenEnv})
+	}
+	return append(tokens, c.Auth.Tokens...)
+}
+
 // TLSConfig controls whether the HTTP server listens with TLS — same
 // rationale as miranda-diary's TLSConfig (self-signed, loopback-only link
 // that still carries per-user encryption keys).
@@ -498,6 +548,14 @@ func Load(paths ...string) (Config, error) {
 	for i := range cfg.Users {
 		cfg.Users[i].ID = strings.TrimSpace(cfg.Users[i].ID)
 	}
+	cfg.AuthTokenEnv = strings.TrimSpace(cfg.AuthTokenEnv)
+	for i := range cfg.Auth.Tokens {
+		t := &cfg.Auth.Tokens[i]
+		t.Name, t.TokenEnv = strings.TrimSpace(t.Name), strings.TrimSpace(t.TokenEnv)
+		for j := range t.AllowedTools {
+			t.AllowedTools[j] = strings.TrimSpace(t.AllowedTools[j])
+		}
+	}
 
 	if err := cfg.validate(); err != nil {
 		return cfg, err
@@ -510,8 +568,8 @@ func (c Config) validate() error {
 	if c.HTTPAddr == "" {
 		return fmt.Errorf("config: http_addr must not be empty")
 	}
-	if c.AuthTokenEnv == "" {
-		return fmt.Errorf("config: auth_token_env must not be empty")
+	if err := c.validateAuthTokens(); err != nil {
+		return err
 	}
 	if !strings.HasPrefix(c.PublicBaseURL, "http://") && !strings.HasPrefix(c.PublicBaseURL, "https://") {
 		return fmt.Errorf("config: public_base_url must be a non-empty http(s) URL, got %q", c.PublicBaseURL)
@@ -700,6 +758,45 @@ func (c Config) validate() error {
 	return nil
 }
 
+// validateAuthTokens checks auth_token_env and auth.tokens together: at
+// least one token, unique names (auth_token_env's is LegacyAuthTokenName)
+// and unique token_env values — two callers sharing a token couldn't be
+// told apart, so their allowlists couldn't be either.
+func (c Config) validateAuthTokens() error {
+	if len(c.AuthTokens()) == 0 {
+		return fmt.Errorf("config: no bearer token configured — set auth_token_env or auth.tokens")
+	}
+	names := map[string]bool{}
+	envs := map[string]bool{}
+	if c.AuthTokenEnv != "" {
+		names[LegacyAuthTokenName], envs[c.AuthTokenEnv] = true, true
+	}
+	for i, t := range c.Auth.Tokens {
+		switch {
+		case t.Name == "":
+			return fmt.Errorf("config: auth.tokens[%d].name must not be empty", i)
+		case names[t.Name]:
+			return fmt.Errorf("config: auth.tokens[%d].name %q is a duplicate (%q is auth_token_env's while that is set)", i, t.Name, LegacyAuthTokenName)
+		case t.TokenEnv == "":
+			return fmt.Errorf("config: auth.tokens[%d].token_env must not be empty", i)
+		case envs[t.TokenEnv]:
+			return fmt.Errorf("config: auth.tokens[%d].token_env %q is already used by another token", i, t.TokenEnv)
+		}
+		names[t.Name], envs[t.TokenEnv] = true, true
+		tools := map[string]bool{}
+		for j, tool := range t.AllowedTools {
+			if tool == "" {
+				return fmt.Errorf("config: auth.tokens[%d].allowed_tools[%d] must not be empty", i, j)
+			}
+			if tools[tool] {
+				return fmt.Errorf("config: auth.tokens[%d].allowed_tools[%d] %q is a duplicate", i, j, tool)
+			}
+			tools[tool] = true
+		}
+	}
+	return nil
+}
+
 // UserLocations builds a map of user ID → *time.Location from the configured
 // timezone strings. Users with no Timezone (or an unrecognised one, which
 // validate() would have already rejected) are absent from the map; callers
~~~

- [ ] **Step 4: Run the tests and verify they pass**

Run: `go test ./internal/config/ -race -count=1`
Expected: PASS (every existing `TestLoad_*` too: the default `auth_token_env` still satisfies the new rule).

- [ ] **Step 5: Prove the tests can fail (mutation check, then revert)**

1. Make the duplicate-name case unreachable (`case false && names[t.Name]:`). Expected: `TestLoad_AuthTokenRules` fails at "duplicate name".
2. In `AuthTokens`, drop the legacy entry (replace the `append` with `_ = tokens`). Expected: `TestLoad_LegacyAuthTokenIsAnUnrestrictedDefaultCaller` and `TestLoad_AuthTokensFollowTheLegacyOne` fail.

Revert both.

- [ ] **Step 6: Verify**

Run the gate (G).

- [ ] **Step 7: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "config: auth.tokens[] with optional allowed_tools" -m "auth_token_env stays the unrestricted caller \"default\"; validate()
rejects missing, unnamed, duplicate-named and env-sharing tokens and
empty or duplicate tool names. Also fixes this file's import grouping." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 5: `httpserver`: several named callers

**Files:**
- Rewrite: `internal/httpserver/auth.go`
- Modify: `internal/httpserver/server.go`, `cmd/miranda-medical-card/main.go` (one line)
- Test: `internal/httpserver/server_test.go`

**Dependencies:** Task 4

Bearer verification moves to the go-sdk's `auth.RequireBearerToken`. It is the only way to put a value into the context key the SDK reads (`auth.TokenInfoFromContext` is exported; the key isn't). That gives the caller's name to every MCP request as `req.GetExtra().TokenInfo.UserID`, and the SDK's Streamable handler binds each session to it (E15).

Two parts of the change need a word:
- **Expiration.** The verifier stamps an `Expiration` one hour ahead because `RequireBearerToken` rejects a zero one. It is checked immediately and never stored.
- **`/files`.** It goes through `requireFiles` (E14).

`main.go` keeps today's single token by passing it as caller `default`. Task 7 replaces that line.

- [ ] **Step 1: Write the failing tests**

~~~diff
diff --git a/internal/httpserver/server_test.go b/internal/httpserver/server_test.go
--- a/internal/httpserver/server_test.go
+++ b/internal/httpserver/server_test.go
@@ -1,10 +1,12 @@
 package httpserver_test
 
 import (
+	"io"
 	"net/http"
 	"net/http/httptest"
 	"testing"
 
+	"github.com/modelcontextprotocol/go-sdk/auth"
 	"github.com/stretchr/testify/require"
 
 	"github.com/archer-developer/miranda-medical-card/internal/httpserver"
@@ -20,7 +22,7 @@ func TestNew_FilesRouteRequiresBearerToken(t *testing.T) {
 	linkHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
 		w.WriteHeader(http.StatusOK)
 	})
-	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, "secret-token")
+	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, []httpserver.Caller{{Name: "default", Token: "secret-token", Files: true}})
 	ts := httptest.NewServer(handler)
 	t.Cleanup(ts.Close)
 
@@ -61,7 +63,7 @@ func TestNew_LinksRouteDoesNotRequireBearerToken(t *testing.T) {
 	linkHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
 		_, _ = w.Write([]byte("linkId=" + r.PathValue("linkId")))
 	})
-	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, "secret-token")
+	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, []httpserver.Caller{{Name: "default", Token: "secret-token", Files: true}})
 	ts := httptest.NewServer(handler)
 	t.Cleanup(ts.Close)
 
@@ -70,3 +72,70 @@ func TestNew_LinksRouteDoesNotRequireBearerToken(t *testing.T) {
 	defer resp.Body.Close()
 	require.Equal(t, http.StatusOK, resp.StatusCode, "no Authorization header must still reach the link handler")
 }
+
+// get sends GET path with "Authorization: Bearer token" (none when token
+// is empty) and returns the status and body.
+func get(t *testing.T, ts *httptest.Server, path, token string) (int, string) {
+	t.Helper()
+	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
+	require.NoError(t, err)
+	if token != "" {
+		req.Header.Set("Authorization", "Bearer "+token)
+	}
+	resp, err := http.DefaultClient.Do(req)
+	require.NoError(t, err)
+	defer func() { _ = resp.Body.Close() }()
+	body, err := io.ReadAll(resp.Body)
+	require.NoError(t, err)
+	return resp.StatusCode, string(body)
+}
+
+// TestNew_MCPRouteNamesTheCaller: every configured token opens /mcp, and
+// the handler learns which caller it is from auth.TokenInfo.UserID — what
+// mcpserver.RestrictTools reads to apply that caller's tool allowlist, and
+// what the SDK binds each MCP session to.
+func TestNew_MCPRouteNamesTheCaller(t *testing.T) {
+	mcpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
+		_, _ = w.Write([]byte("caller=" + auth.TokenInfoFromContext(r.Context()).UserID))
+	})
+	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
+	ts := httptest.NewServer(httpserver.New(mcpHandler, noop, noop, []httpserver.Caller{
+		{Name: "default", Token: "miranda-token", Files: true},
+		{Name: "baby-terminal", Token: "terminal-token"},
+	}))
+	t.Cleanup(ts.Close)
+
+	code, body := get(t, ts, "/mcp", "miranda-token")
+	require.Equal(t, http.StatusOK, code)
+	require.Equal(t, "caller=default", body)
+	code, body = get(t, ts, "/mcp", "terminal-token")
+	require.Equal(t, http.StatusOK, code)
+	require.Equal(t, "caller=baby-terminal", body)
+
+	code, _ = get(t, ts, "/mcp", "")
+	require.Equal(t, http.StatusUnauthorized, code, "no Authorization header must be rejected")
+	code, _ = get(t, ts, "/mcp", "terminal-token-but-longer")
+	require.Equal(t, http.StatusUnauthorized, code, "an unknown token must be rejected")
+}
+
+// TestNew_FilesRouteOnlyForUnrestrictedCallers: GET /files/{fileId}
+// serves any document's bytes by id with no per-user check
+// (docs/adr/003-ownership-check-for-files-downloading.md), so a caller
+// restricted to a tool allowlist must not reach it at all.
+func TestNew_FilesRouteOnlyForUnrestrictedCallers(t *testing.T) {
+	fileHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
+		_, _ = w.Write([]byte("fileId=" + r.PathValue("fileId")))
+	})
+	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
+	ts := httptest.NewServer(httpserver.New(noop, fileHandler, noop, []httpserver.Caller{
+		{Name: "default", Token: "miranda-token", Files: true},
+		{Name: "baby-terminal", Token: "terminal-token"},
+	}))
+	t.Cleanup(ts.Close)
+
+	code, body := get(t, ts, "/files/file_1", "miranda-token")
+	require.Equal(t, http.StatusOK, code)
+	require.Equal(t, "fileId=file_1", body)
+	code, _ = get(t, ts, "/files/file_1", "terminal-token")
+	require.Equal(t, http.StatusForbidden, code)
+}
~~~

- [ ] **Step 2: Run them to verify they fail** (verified against the Task 4 commit)

Run: `go test ./internal/httpserver/`
Expected: FAIL (build): `undefined: httpserver.Caller` (4×).

- [ ] **Step 3: Implement**

`internal/httpserver/auth.go` (replace the whole file; `requireBearerToken` is gone):

~~~go
package httpserver

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// Caller is one bearer token the service accepts (config.Config.AuthTokens
// resolved against the environment by main).
type Caller struct {
	// Name identifies the caller. It reaches every MCP request as
	// auth.TokenInfo.UserID, which mcpserver.RestrictTools reads for the
	// caller's tool allowlist and the go-sdk binds each MCP session to — a
	// session opened with one token can't be continued with another.
	Name  string
	Token string
	// Files lets the caller use GET /files/{fileId}. That route serves any
	// document by id with no per-user check, so only callers with every
	// tool get it.
	Files bool
}

// tokenInfoTTL is the expiry stamped on every verified request. The tokens
// are static and never expire, but auth.RequireBearerToken refuses a
// TokenInfo with a zero Expiration; it is checked right after verification
// and never stored, so any positive value works.
const tokenInfoTTL = time.Hour

// requireCaller wraps next so only requests carrying "Authorization:
// Bearer <token>" for one of callers get through, with the caller's Name
// in the request context (auth.TokenInfoFromContext). Every token is
// compared in constant time; a caller with an empty Token never matches,
// so an unset environment variable fails closed (main also refuses to
// start without one).
func requireCaller(callers []Caller, next http.Handler) http.Handler {
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		var match *Caller
		for i := range callers {
			c := &callers[i]
			if c.Token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(c.Token)) == 1 {
				match = c
			}
		}
		if match == nil {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: match.Name, Expiration: time.Now().Add(tokenInfoTTL)}, nil
	}
	return auth.RequireBearerToken(verify, nil)(next)
}

// requireFiles lets through only callers whose Files is set; it must sit
// inside requireCaller, which puts the caller's name in the context.
func requireFiles(callers []Caller, next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, c := range callers {
		if c.Files {
			allowed[c.Name] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := auth.TokenInfoFromContext(r.Context())
		if info == nil || !allowed[info.UserID] {
			http.Error(w, "this token may not download files", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
~~~

~~~diff
diff --git a/cmd/miranda-medical-card/main.go b/cmd/miranda-medical-card/main.go
--- a/cmd/miranda-medical-card/main.go
+++ b/cmd/miranda-medical-card/main.go
@@ -365,7 +365,7 @@ func run(cfg config.Config, logger *slog.Logger, configDir string) error {
 	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
 	fileHandler := mcpserver.NewFileDownloadHandler(pl, logger)
 	linkHandler := mcpserver.NewLinkDownloadHandler(links, logger)
-	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, token)
+	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, []httpserver.Caller{{Name: config.LegacyAuthTokenName, Token: token, Files: true}})
 	httpServer := &http.Server{
 		Addr:    cfg.HTTPAddr,
 		Handler: handler,
diff --git a/internal/httpserver/server.go b/internal/httpserver/server.go
--- a/internal/httpserver/server.go
+++ b/internal/httpserver/server.go
@@ -1,6 +1,7 @@
 // Package httpserver wires the MCP Streamable HTTP handler behind a single
 // mux with bearer-token auth and an unauthenticated /healthz endpoint.
-// Ported from miranda-diary's package of the same name.
+// Ported from miranda-diary's package of the same name; unlike it, accepts
+// several callers, each with its own token (see Caller).
 package httpserver
 
 import (
@@ -9,9 +10,12 @@ import (
 
 // New builds the top-level HTTP handler:
 //   - GET /healthz        — unauthenticated liveness check.
-//   - /mcp                — MCP Streamable HTTP endpoint, bearer-auth-gated.
+//   - /mcp                — MCP Streamable HTTP endpoint, bearer-auth-gated;
+//     any caller's token opens it, and the caller's name travels with the
+//     request (see Caller) for the tool allowlist.
 //   - GET /files/{fileId} — raw file download, bearer-auth-gated the same
-//     way as /mcp — the URI medical.get_document embeds in its response
+//     way as /mcp but only for callers with Files set (403 otherwise) —
+//     the URI medical.get_document embeds in its response
 //     (see internal/mcpserver's fileURI/NewFileDownloadHandler) resolves
 //     here, so Miranda fetches the original file with a plain HTTP GET
 //     instead of a dedicated MCP tool. fileHandler must be built with
@@ -24,16 +28,15 @@ import (
 //     only listens on 127.0.0.1, same as /mcp and /files). linkHandler must
 //     be built with mcpserver.NewLinkDownloadHandler.
 //
-// token is the shared secret both mcpHandler and fileHandler's callers must
-// present.
-func New(mcpHandler, fileHandler, linkHandler http.Handler, token string) http.Handler {
+// callers are the accepted bearer tokens — see Caller.
+func New(mcpHandler, fileHandler, linkHandler http.Handler, callers []Caller) http.Handler {
 	mux := http.NewServeMux()
 	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
 		w.WriteHeader(http.StatusOK)
 		_, _ = w.Write([]byte("ok\n"))
 	})
-	mux.Handle("/mcp", requireBearerToken(token, mcpHandler))
-	mux.Handle("GET /files/{fileId}", requireBearerToken(token, fileHandler))
+	mux.Handle("/mcp", requireCaller(callers, mcpHandler))
+	mux.Handle("GET /files/{fileId}", requireCaller(callers, requireFiles(callers, fileHandler)))
 	mux.Handle("GET /links/{linkId}", linkHandler)
 	return mux
 }
~~~

- [ ] **Step 4: Run the tests and verify they pass**

Run: `go test ./internal/httpserver/ -race -count=1 && go build ./...`
Expected: PASS. The two existing tests still pass with only their constructor changed: no-header and wrong-token requests get `401`, and `/links` needs no token.

- [ ] **Step 5: Prove the tests can fail (mutation check, then revert)**

1. In `requireFiles`, allow every caller (`if true || c.Files {`). Expected: `TestNew_FilesRouteOnlyForUnrestrictedCallers` fails.
2. In the verifier, return `UserID: callers[0].Name` instead of `match.Name`. Expected: `TestNew_MCPRouteNamesTheCaller` fails (`caller=default` for the terminal's token).

Revert both.

- [ ] **Step 6: Verify**

Run the gate (G). New test code closes bodies with `defer func() { _ = resp.Body.Close() }()`; `errcheck` flags the bare form that the two older tests in this file still use (pre-existing, excluded by `--new-from-rev`).

- [ ] **Step 7: Commit**

```bash
git add internal/httpserver cmd/miranda-medical-card/main.go
git commit -m "httpserver: accept several named callers, /files only for unrestricted ones" -m "Bearer auth now goes through the go-sdk's auth.RequireBearerToken, so the
caller's name reaches MCP requests as TokenInfo.UserID and the SDK binds
each session to the token that opened it. main still passes the single
legacy token as caller \"default\"." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 6: `mcpserver.RestrictTools`

**Files:**
- Create: `internal/mcpserver/access.go`, `internal/mcpserver/access_test.go`
- Modify: `internal/mcpserver/errors.go`
- Test helper: `internal/mcpserver/server_test.go` (`newTestServer` extracted; no test changes)

**Dependencies:** Task 3, Task 5

D-7, D-8 (unknown names) and D-9 (fail closed).
- **Mechanism.** `RestrictTools` installs a receiving middleware. Other MCP methods pass straight through.
  - `tools/list`: the result is copied and filtered; `Tools` is never `nil`, because the field is required on the wire.
  - `tools/call` of a tool outside the list: returns an `IsError` result carrying `mcpError(FORBIDDEN_TOOL, …)` and never calls `next`.
- **Unknown names.** They are found by listing the server's tools over an in-memory session before the middleware is installed. The go-sdk has no exported registry, and listing is true by construction.
- **Tests.** They run over **real Streamable HTTP** through `httpserver.New`, the way `main` wires it, because `TokenInfo` only exists on that path:
  - the list matches the terminal's §3.4 allowlist exactly;
  - **every** registered tool outside it is `FORBIDDEN_TOOL` (S-19; the server-side counterpart of the terminal's S-22);
  - the legacy token keeps every tool, a caller without an entry gets nothing, and a session can't be continued with another token.

- [ ] **Step 1: Extract the test server constructor** (so the HTTP tests can serve the same server the in-memory tests use; behaviour-neutral)

~~~diff
diff --git a/internal/mcpserver/server_test.go b/internal/mcpserver/server_test.go
--- a/internal/mcpserver/server_test.go
+++ b/internal/mcpserver/server_test.go
@@ -33,27 +33,10 @@ import (
 // fileURI helper).
 const testPublicBaseURL = "https://medical-card.test:8791"
 
-// newTestSession wires a real Pipeline + Asker (both backed by an in-memory
-// SQLite Store and fake LLM/embedder) behind mcpserver.New, connects an
-// in-process MCP client to it via mcp.NewInMemoryTransports, and returns a
-// ready ClientSession — end-to-end through the actual MCP protocol
-// (JSON-RPC over an in-memory pipe), not a direct Go function call, so this
-// exercises the same request/response marshaling a real client would hit.
-func newTestSession(t *testing.T, provider *llmtest.FakeProvider, users []config.UserConfig) *mcp.ClientSession {
+// newTestServer wires a real Pipeline + Asker (both backed by an in-memory
+// SQLite Store and fake LLM/embedder) behind mcpserver.New.
+func newTestServer(t *testing.T, provider *llmtest.FakeProvider, users []config.UserConfig) (*mcp.Server, *storage.Store) {
 	t.Helper()
-	session, _ := newTestSessionWithStore(t, provider, users)
-	return session
-}
-
-// newTestSessionWithStore is newTestSession plus the underlying Store, for
-// the rare test that needs to read something no MCP tool surfaces (e.g.
-// resolve_diagnosis_test.go's real, storage-assigned Diagnosis.ID — storage
-// mints that id itself now rather than trusting normalization's
-// deterministic one, see internal/storage/diagnosis.go's ReplaceForDocument).
-func newTestSessionWithStore(t *testing.T, provider *llmtest.FakeProvider, users []config.UserConfig) (*mcp.ClientSession, *storage.Store) {
-	t.Helper()
-	ctx := context.Background()
-
 	s, err := storage.Open(":memory:")
 	require.NoError(t, err)
 	t.Cleanup(func() { _ = s.Close() })
@@ -71,7 +54,29 @@ func newTestSessionWithStore(t *testing.T, provider *llmtest.FakeProvider, users
 	asker := ask.NewAsker(askRouter, registry, ask.NewSessionStore(storage.NewAskSessionRepository(s)), 5*time.Second, 20, 8, nil)
 
 	links := linkstore.New(storage.NewEphemeralLinkRepository(s))
-	server := mcpserver.New(pl, asker, users, 50*1024*1024, testPublicBaseURL, links, nil)
+	return mcpserver.New(pl, asker, users, 50*1024*1024, testPublicBaseURL, links, nil), s
+}
+
+// newTestSession connects an in-process MCP client to
+// newTestServer's server via mcp.NewInMemoryTransports and returns a ready
+// ClientSession — end-to-end through the actual MCP protocol (JSON-RPC over
+// an in-memory pipe), not a direct Go function call, so this exercises the
+// same request/response marshaling a real client would hit.
+func newTestSession(t *testing.T, provider *llmtest.FakeProvider, users []config.UserConfig) *mcp.ClientSession {
+	t.Helper()
+	session, _ := newTestSessionWithStore(t, provider, users)
+	return session
+}
+
+// newTestSessionWithStore is newTestSession plus the underlying Store, for
+// the rare test that needs to read something no MCP tool surfaces (e.g.
+// resolve_diagnosis_test.go's real, storage-assigned Diagnosis.ID — storage
+// mints that id itself now rather than trusting normalization's
+// deterministic one, see internal/storage/diagnosis.go's ReplaceForDocument).
+func newTestSessionWithStore(t *testing.T, provider *llmtest.FakeProvider, users []config.UserConfig) (*mcp.ClientSession, *storage.Store) {
+	t.Helper()
+	ctx := context.Background()
+	server, s := newTestServer(t, provider, users)
 
 	serverTransport, clientTransport := mcp.NewInMemoryTransports()
 	serverSession, err := server.Connect(ctx, serverTransport, nil)
~~~

Run: `go test ./internal/mcpserver/ -count=1`. Expected: PASS (refactor only).

- [ ] **Step 2: Write the failing tests**

`internal/mcpserver/access_test.go`:

~~~go
package mcpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/httpserver"
	"github.com/archer-developer/miranda-medical-card/internal/mcpserver"
)

// terminalTools is the baby terminal's allowlist (its spec §3.4): the
// deterministic journal and card-reading tools, nothing that calls an LLM
// or touches documents.
var terminalTools = []string{
	"medical.log_feeding", "medical.finish_feeding", "medical.list_feedings", "medical.delete_feeding",
	"medical.log_diaper", "medical.list_diapers", "medical.delete_diaper",
	"medical.log_sleep", "medical.finish_sleep", "medical.list_sleeps", "medical.delete_sleep",
	"medical.profile", "medical.planned_actions", "medical.list_vital_signs",
}

// bearer adds one caller's token to every request, as a real MCP client
// configured with that token would.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// newRestrictedHTTPServer serves a real server over Streamable HTTP behind
// httpserver.New, the way main wires it: Miranda's legacy token
// ("default", every tool), the terminal's token (terminalTools), and a
// token whose caller is missing from the ToolAccess on purpose.
func newRestrictedHTTPServer(t *testing.T) *httptest.Server {
	t.Helper()
	server, _ := newTestServer(t, llmtest.New("fake"), feedingUsers())
	require.NoError(t, mcpserver.RestrictTools(server, mcpserver.ToolAccess{
		"default":       nil,
		"baby-terminal": terminalTools,
	}, nil))
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	ts := httptest.NewServer(httpserver.New(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil), noop, noop,
		[]httpserver.Caller{
			{Name: "default", Token: "miranda-token", Files: true},
			{Name: "baby-terminal", Token: "terminal-token"},
			{Name: "orphan", Token: "orphan-token"},
		}))
	t.Cleanup(ts.Close)
	return ts
}

func connectAs(t *testing.T, ts *httptest.Server, token string) *mcp.ClientSession {
	t.Helper()
	transport := &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "access-test"}, nil).Connect(context.Background(), transport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	result, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// TestRestrictTools_ListShowsOnlyTheCallersTools is S-19's tools/list half,
// plus backward compatibility: the legacy token still sees every tool.
func TestRestrictTools_ListShowsOnlyTheCallersTools(t *testing.T) {
	ts := newRestrictedHTTPServer(t)

	require.ElementsMatch(t, terminalTools, toolNames(t, connectAs(t, ts, "terminal-token")))

	all := toolNames(t, connectAs(t, ts, "miranda-token"))
	require.Contains(t, all, "medical.ask")
	require.Contains(t, all, "medical.upload_document")
	require.Greater(t, len(all), len(terminalTools))

	require.Empty(t, toolNames(t, connectAs(t, ts, "orphan-token")), "a caller missing from the ToolAccess gets nothing")
}

// TestRestrictTools_CallOutsideTheListIsForbidden is S-19's tools/call
// half: every registered tool outside the terminal's list — the LLM tools,
// documents, files, events — fails with FORBIDDEN_TOOL before its handler
// runs, while the listed ones and the legacy token work as before.
func TestRestrictTools_CallOutsideTheListIsForbidden(t *testing.T) {
	ts := newRestrictedHTTPServer(t)
	terminal := connectAs(t, ts, "terminal-token")
	miranda := connectAs(t, ts, "miranda-token")

	forbidden := 0
	for _, name := range toolNames(t, miranda) {
		if slices.Contains(terminalTools, name) {
			continue
		}
		result := callTool(t, terminal, name, map[string]any{"userId": "mom"})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "FORBIDDEN_TOOL", name)
		forbidden++
	}
	require.Greater(t, forbidden, 10, "the check above must actually have covered the non-terminal tools")

	day := yesterdayMinsk()
	logged := callTool(t, terminal, "medical.log_feeding", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "breast", "startedAt": day + "T06:00", "breastSide": "left"}}})
	require.False(t, logged.IsError, "%v", logged.Content)

	timeline := callTool(t, miranda, "medical.timeline", map[string]any{"userId": "mom"})
	require.False(t, strings.Contains(errorText(timeline), "FORBIDDEN_TOOL"), "the legacy token keeps every tool")
	orphan := callTool(t, connectAs(t, ts, "orphan-token"), "medical.list_feedings", map[string]any{"userId": "mom"})
	require.True(t, orphan.IsError)
	require.Contains(t, errorText(orphan), "FORBIDDEN_TOOL")
}

// TestRestrictTools_SessionIsBoundToItsToken: the allowlist would mean
// nothing if a restricted token could continue an MCP session another,
// unrestricted token opened. The go-sdk refuses that because every
// session remembers the caller name (auth.TokenInfo.UserID) it was opened
// with.
func TestRestrictTools_SessionIsBoundToItsToken(t *testing.T) {
	ts := newRestrictedHTTPServer(t)
	miranda := connectAs(t, ts, "miranda-token")

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"medical.timeline","arguments":{"userId":"mom"}}}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer terminal-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", miranda.ID())
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestRestrictTools_RejectsUnknownToolNames(t *testing.T) {
	server, _ := newTestServer(t, llmtest.New("fake"), feedingUsers())
	err := mcpserver.RestrictTools(server, mcpserver.ToolAccess{"baby-terminal": {"medical.list_feedings", "medical.list_feeding"}}, nil)
	require.ErrorContains(t, err, `"medical.list_feeding"`)
	require.ErrorContains(t, err, `"baby-terminal"`)
}
~~~

- [ ] **Step 3: Run them to verify they fail** (verified against the Task 5 commit)

Run: `go test ./internal/mcpserver/ -run TestRestrictTools`
Expected: FAIL (build):
```
internal/mcpserver/access_test.go:47:31: undefined: mcpserver.RestrictTools
internal/mcpserver/access_test.go:47:63: undefined: mcpserver.ToolAccess
```

- [ ] **Step 4: Implement**

`internal/mcpserver/access.go`:

~~~go
package mcpserver

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolAccess is the per-caller tool allowlist (config auth.tokens[]
// allowed_tools, docs/mcp/01-overview.md §5): caller name — the
// httpserver.Caller name that reaches every request as
// auth.TokenInfo.UserID — to the tools it may use. A nil or empty list
// allows every tool (Miranda's legacy token). A caller missing from the
// map may use none: anything that reaches the server without a known
// caller is refused rather than trusted.
type ToolAccess map[string][]string

// The MCP methods RestrictTools filters; the go-sdk keeps its own
// constants for them unexported.
const (
	methodListTools = "tools/list"
	methodCallTool  = "tools/call"
)

// RestrictTools enforces access on every request server receives:
// tools/list shows a caller only its tools, and tools/call of any other
// tool returns the tool error FORBIDDEN_TOOL without running it. Call it
// once, after New registered every tool. It installs nothing and returns
// an error if access names a tool server doesn't register — a typo in
// allowed_tools must stop the service at startup, not silently hide a
// tool from the caller that needs it. A nil logger falls back to
// slog.Default().
func RestrictTools(server *mcp.Server, access ToolAccess, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	registered, err := registeredTools(server)
	if err != nil {
		return err
	}
	// allowed[caller] == nil means every tool; a caller absent from it,
	// none.
	allowed := make(map[string]map[string]bool, len(access))
	for caller, tools := range access {
		if len(tools) == 0 {
			allowed[caller] = nil
			continue
		}
		set := make(map[string]bool, len(tools))
		for _, tool := range tools {
			if !registered[tool] {
				return fmt.Errorf("mcpserver: caller %q: allowed_tools names %q, which is not a registered tool", caller, tool)
			}
			set[tool] = true
		}
		allowed[caller] = set
	}
	server.AddReceivingMiddleware(toolAllowlist(allowed, logger))
	return nil
}

func toolAllowlist(allowed map[string]map[string]bool, logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != methodListTools && method != methodCallTool {
				return next(ctx, method, req)
			}
			caller := ""
			if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
				caller = extra.TokenInfo.UserID
			}
			tools, known := allowed[caller]
			if known && tools == nil {
				return next(ctx, method, req)
			}

			if method == methodListTools {
				res, err := next(ctx, method, req)
				if err != nil {
					return res, err
				}
				list, ok := res.(*mcp.ListToolsResult)
				if !ok {
					return nil, fmt.Errorf("mcpserver: tools/list returned %T", res)
				}
				filtered := *list
				filtered.Tools = nil
				for _, tool := range list.Tools {
					if tools[tool.Name] {
						filtered.Tools = append(filtered.Tools, tool)
					}
				}
				if filtered.Tools == nil {
					filtered.Tools = []*mcp.Tool{} // "tools" is required on the wire, never null
				}
				return &filtered, nil
			}

			call, ok := req.(*mcp.CallToolRequest)
			if !ok {
				return nil, fmt.Errorf("mcpserver: tools/call request is %T", req)
			}
			if tools[call.Params.Name] {
				return next(ctx, method, req)
			}
			logger.Warn("tool call refused by the caller's allowlist", "caller", caller, "tool", call.Params.Name)
			// The same shape as every other tool error (see mcpError):
			// IsError plus the JSON {code, message} as text.
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: mcpError(codeForbiddenTool, "tool %q is not allowed for this token", call.Params.Name).Error()}},
			}, nil
		}
	}
}

// registeredTools lists server's tools the way a client sees them, over an
// in-memory session — the go-sdk has no exported registry to read. Called
// before the allowlist middleware is installed, so it sees every tool.
func registeredTools(server *mcp.Server) (map[string]bool, error) {
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: list registered tools: %w", err)
	}
	defer func() { _ = serverSession.Close() }()
	clientSession, err := mcp.NewClient(&mcp.Implementation{Name: serverName + "-tool-registry"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: list registered tools: %w", err)
	}
	defer func() { _ = clientSession.Close() }()

	names := map[string]bool{}
	for tool, err := range clientSession.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("mcpserver: list registered tools: %w", err)
		}
		names[tool.Name] = true
	}
	return names, nil
}
~~~

~~~diff
diff --git a/internal/mcpserver/errors.go b/internal/mcpserver/errors.go
--- a/internal/mcpserver/errors.go
+++ b/internal/mcpserver/errors.go
@@ -38,4 +38,7 @@ const (
 	codeInvalidDiaper           = "INVALID_DIAPER"
 	codeInvalidSleep            = "INVALID_SLEEP"
 	codeInvalidVitalSign        = "INVALID_VITAL_SIGN"
+	// codeForbiddenTool: the caller's token may not use this tool
+	// (RestrictTools).
+	codeForbiddenTool = "FORBIDDEN_TOOL"
 )
~~~

- [ ] **Step 5: Run the tests and verify they pass**

Run: `go test ./internal/mcpserver/ -run TestRestrictTools -race -count=2 -v`
Expected: the four tests `PASS` twice.

- [ ] **Step 6: Prove the tests can fail (mutation check, then revert)**

1. In `toolAllowlist`, let everything through (`if true || (known && tools == nil) {`). Expected: `…_ListShowsOnlyTheCallersTools` and `…_CallOutsideTheListIsForbidden` fail (the latter at `medical.ask`).
2. Treat unknown callers as unrestricted (`if !known || tools == nil {`). Expected: both fail with "a caller missing from the ToolAccess gets nothing" / the orphan assertion.
3. Skip the registry check (`if false && !registered[tool] {`). Expected: `…_RejectsUnknownToolNames` fails.
4. In `internal/httpserver/auth.go`, drop `UserID: match.Name` from the returned `TokenInfo`. Expected: `…_SessionIsBoundToItsToken` fails (`200` instead of `403`). This proves the binding comes from the SDK using the name, not from somewhere else.

Revert each.

- [ ] **Step 7: Verify**

Run the gate (G).

- [ ] **Step 8: Commit**

```bash
git add internal/mcpserver
git commit -m "mcpserver: RestrictTools enforces a per-caller tool allowlist" -m "tools/list shows a caller only its tools; tools/call of any other tool
returns FORBIDDEN_TOOL without running it; a caller missing from the
ToolAccess gets nothing; an unknown tool name is a startup error." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 7: Wire `auth.tokens` into `main`; token and allowlist docs

**Files:**
- Modify: `cmd/miranda-medical-card/main.go`, `config/config.yaml.dist`, `.env.example`, `CLAUDE.md`, `README.md`, `docs/mcp/01-overview.md`, `docs/mcp/02-files.md`
- Test: `cmd/miranda-medical-card/main_test.go`

**Dependencies:** Task 4, Task 5, Task 6

`buildCallers` turns `cfg.AuthTokens()` into `[]httpserver.Caller` plus `mcpserver.ToolAccess`:
- it refuses an unset token (as before, now for every caller, naming the variable and the caller) and a token shared by two callers (E20);
- `Files` is set only for callers without an allowlist;
- error texts never contain a token value.

`run()` applies `RestrictTools` right after `mcpserver.New`, so an unknown tool name fails start-up before the listener opens (E17). The "medical-card ready" log line gains `callers` (names only).

- [ ] **Step 1: Write the failing tests** (append to `cmd/miranda-medical-card/main_test.go`)

~~~diff
diff --git a/cmd/miranda-medical-card/main_test.go b/cmd/miranda-medical-card/main_test.go
--- a/cmd/miranda-medical-card/main_test.go
+++ b/cmd/miranda-medical-card/main_test.go
@@ -7,6 +7,10 @@ import (
 	"testing"
 
 	"github.com/stretchr/testify/require"
+
+	"github.com/archer-developer/miranda-medical-card/internal/config"
+	"github.com/archer-developer/miranda-medical-card/internal/httpserver"
+	"github.com/archer-developer/miranda-medical-card/internal/mcpserver"
 )
 
 // TestTeeHandler_WarnReachesBothStdoutAndFile reproduces a production bug
@@ -55,3 +59,34 @@ func TestTeeHandler_WithAttrsPropagatesToBothDestinations(t *testing.T) {
 	require.True(t, strings.Contains(fileBuf.String(), "documentId=doc_42"))
 	require.True(t, strings.Contains(stdoutBuf.String(), "documentId=doc_42"))
 }
+
+func TestBuildCallers_LegacyTokenAndRestrictedCallers(t *testing.T) {
+	env := map[string]string{"MEDICAL_CARD_MCP_TOKEN": "miranda-secret", "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL": "terminal-secret"}
+	callers, access, err := buildCallers([]config.AuthTokenConfig{
+		{Name: "default", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"},
+		{Name: "baby-terminal", TokenEnv: "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL", AllowedTools: []string{"medical.list_feedings"}},
+	}, func(k string) string { return env[k] })
+	require.NoError(t, err)
+	require.Equal(t, []httpserver.Caller{
+		{Name: "default", Token: "miranda-secret", Files: true},
+		{Name: "baby-terminal", Token: "terminal-secret"},
+	}, callers, "only a caller with every tool may use GET /files")
+	require.Equal(t, mcpserver.ToolAccess{"default": nil, "baby-terminal": {"medical.list_feedings"}}, access)
+}
+
+func TestBuildCallers_RefusesAMissingOrSharedToken(t *testing.T) {
+	tokens := []config.AuthTokenConfig{
+		{Name: "default", TokenEnv: "MEDICAL_CARD_MCP_TOKEN"},
+		{Name: "baby-terminal", TokenEnv: "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL", AllowedTools: []string{"medical.list_feedings"}},
+	}
+
+	_, _, err := buildCallers(tokens, func(k string) string {
+		return map[string]string{"MEDICAL_CARD_MCP_TOKEN": "miranda-secret"}[k]
+	})
+	require.ErrorContains(t, err, "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL")
+	require.ErrorContains(t, err, `"baby-terminal"`)
+
+	_, _, err = buildCallers(tokens, func(string) string { return "same-secret" })
+	require.ErrorContains(t, err, "same token")
+	require.NotContains(t, err.Error(), "same-secret", "a token value never goes into an error or a log")
+}
~~~

- [ ] **Step 2: Run them to verify they fail** (verified against the Task 6 commit)

Run: `go test ./cmd/miranda-medical-card/`
Expected: FAIL (build): `undefined: buildCallers`.

- [ ] **Step 3: Implement**

~~~diff
diff --git a/cmd/miranda-medical-card/main.go b/cmd/miranda-medical-card/main.go
--- a/cmd/miranda-medical-card/main.go
+++ b/cmd/miranda-medical-card/main.go
@@ -9,8 +9,9 @@
 // Bootstrap: envfile.Load(.env) -> list config/*.yaml (configFilePaths) ->
 // config.Load(paths...) -> build the real logger -> check required secrets
 // are set -> open SQLite + filestore -> construct Gemini providers/embedder
-// -> build Pipeline + Asker -> build the MCP server -> wrap it in a
-// Streamable HTTP handler -> mount it behind bearer auth and /healthz ->
+// -> build Pipeline + Asker -> build the MCP server and apply each caller's
+// tool allowlist -> wrap it in a Streamable HTTP handler -> mount it behind
+// bearer auth and /healthz ->
 // serve until SIGINT/SIGTERM, then shut down gracefully.
 package main
 
@@ -221,9 +222,9 @@ func seedIndicatorAliases(ctx context.Context, store *storage.Store) error {
 // config.yaml's *.yaml files live is main's own resolution of it, used both
 // to load cfg and, later, by sweepBackups to back the same directory up.
 func run(cfg config.Config, logger *slog.Logger, configDir string) error {
-	token := os.Getenv(cfg.AuthTokenEnv)
-	if token == "" {
-		return fmt.Errorf("main: environment variable %s (named by auth_token_env) is not set — refusing to start with no auth token", cfg.AuthTokenEnv)
+	callers, access, err := buildCallers(cfg.AuthTokens(), os.Getenv)
+	if err != nil {
+		return err
 	}
 
 	if err := os.MkdirAll(filepath.Dir(cfg.Database.Path), 0o755); err != nil {
@@ -362,10 +363,13 @@ func run(cfg config.Config, logger *slog.Logger, configDir string) error {
 	go sweepBackups(ctx, cfg.Backup, cfg.Database.Path, cfg.Files.Dir, configDir, dotEnvPath, logger)
 
 	server := mcpserver.New(pl, asker, cfg.Users, cfg.Files.MaxSizeBytes, cfg.PublicBaseURL, links, logger)
+	if err := mcpserver.RestrictTools(server, access, logger); err != nil {
+		return fmt.Errorf("main: %w", err)
+	}
 	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
 	fileHandler := mcpserver.NewFileDownloadHandler(pl, logger)
 	linkHandler := mcpserver.NewLinkDownloadHandler(links, logger)
-	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, []httpserver.Caller{{Name: config.LegacyAuthTokenName, Token: token, Files: true}})
+	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, callers)
 	httpServer := &http.Server{
 		Addr:    cfg.HTTPAddr,
 		Handler: handler,
@@ -399,12 +403,48 @@ func run(cfg config.Config, logger *slog.Logger, configDir string) error {
 		"addr", cfg.HTTPAddr,
 		"tls", cfg.TLS.Enabled,
 		"users", len(cfg.Users),
+		"callers", callerNames(callers),
 		"llmLogEnabled", llmLogWriter != nil,
 	)
 
 	return serveUntilInterrupted(ctx, httpServer, cfg.TLS, logger)
 }
 
+// buildCallers resolves every caller config.Config.AuthTokens lists —
+// auth_token_env as the unrestricted "default", then auth.tokens[] — into
+// the bearer tokens httpserver accepts and the per-caller tool allowlist
+// mcpserver.RestrictTools enforces. Refuses to start on an unset token
+// (an empty one would fail every request anyway) and on two callers
+// sharing a token (a request couldn't be told apart, so neither could
+// their allowlists). Errors name the variable and the caller, never a
+// token value.
+func buildCallers(tokens []config.AuthTokenConfig, getenv func(string) string) ([]httpserver.Caller, mcpserver.ToolAccess, error) {
+	callers := make([]httpserver.Caller, 0, len(tokens))
+	access := make(mcpserver.ToolAccess, len(tokens))
+	owner := make(map[string]string, len(tokens)) // token value -> caller name
+	for _, t := range tokens {
+		value := getenv(t.TokenEnv)
+		if value == "" {
+			return nil, nil, fmt.Errorf("main: environment variable %s (the token of caller %q) is not set — refusing to start with no auth token", t.TokenEnv, t.Name)
+		}
+		if other, taken := owner[value]; taken {
+			return nil, nil, fmt.Errorf("main: callers %q and %q have the same token — give each its own", other, t.Name)
+		}
+		owner[value] = t.Name
+		callers = append(callers, httpserver.Caller{Name: t.Name, Token: value, Files: len(t.AllowedTools) == 0})
+		access[t.Name] = t.AllowedTools
+	}
+	return callers, access, nil
+}
+
+func callerNames(callers []httpserver.Caller) []string {
+	names := make([]string, len(callers))
+	for i, c := range callers {
+		names[i] = c.Name
+	}
+	return names
+}
+
 // buildProviders constructs every configured LLM backend once, keyed by
 // its ProviderConfig.Name, so ocr_provider/extraction_provider/agent_provider
 // (and any provider's escalation.target_provider) can all resolve by name against
~~~

- [ ] **Step 4: Run the tests and verify they pass**

Run: `go test ./cmd/miranda-medical-card/ -race -count=1`
Expected: PASS (the two existing `teeHandler` tests too).

- [ ] **Step 5: Prove the tests can fail (mutation check, then revert)**

1. Give every caller files access (`Files: true}`). Expected: `TestBuildCallers_LegacyTokenAndRestrictedCallers` fails with "only a caller with every tool may use GET /files".
2. Make the shared-token check unreachable (`if other, taken := owner[value]; false && taken {`). Expected: `TestBuildCallers_RefusesAMissingOrSharedToken` fails.

Revert both.

- [ ] **Step 6: Update the docs**

~~~diff
diff --git a/.env.example b/.env.example
--- a/.env.example
+++ b/.env.example
@@ -5,6 +5,10 @@
 # Generate with: openssl rand -hex 32
 MEDICAL_CARD_MCP_TOKEN=
 
+# One variable per auth.tokens[] entry in config (token_env), each with its
+# own value — e.g. the baby terminal's restricted token:
+# MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL=
+
 # Google AI (Gemini) API keys — used for OCR, Structured Extraction,
 # Planner, Answer Generator, and Embeddings. Multiple keys enable automatic
 # rotation on rate limits (see internal/config.LLMConfig.APIKeyEnvs); a
diff --git a/CLAUDE.md b/CLAUDE.md
--- a/CLAUDE.md
+++ b/CLAUDE.md
@@ -19,7 +19,7 @@ conventions; it doesn't duplicate that material.
 ## Architecture at a glance
 
 ```
-Miranda <--Streamable HTTP (bearer token)--> httpserver
+Miranda <--Streamable HTTP (bearer token)--> httpserver <-- other callers (own token + tool allowlist)
                                                   |
                                              mcpserver
                                           /   |   |    \
@@ -117,7 +117,8 @@ as.
   that `Default()` never would. `config/config.yaml.dist` is the single checked-in, documented template —
   never loaded by the running service; a real deployment's own `config/*.yaml` files are gitignored.
   Secrets are never in YAML: config stores only an environment variable *name*
-  (`auth_token_env`, `api_key_envs`, ...), the value is read from the process environment at startup.
+  (`auth_token_env`, `auth.tokens[].token_env`, `api_key_envs`, ...), the value is read from the process
+  environment at startup.
 - **`internal/mcpserver`** — MCP tool registration/handlers on `github.com/modelcontextprotocol/go-sdk/mcp`.
   Each tool: typed `XxxInput`/`XxxOutput` structs with `json`+`jsonschema:"..."` tags, a handler
   registered via `mcp.AddTool`. `userGate` (users.go) is the single source of truth for `userId`/
@@ -157,7 +158,13 @@ as.
   unauthenticated `GET /links/{linkId}` route, deliberately separate from `/files/{fileId}` (see that
   ADR's "Почему это НЕ то же самое" section for why).
 - **`internal/httpserver`** — bearer-auth gate in front of the MCP handler and `/files/{fileId}`; kept
-  free of any MCP-specific knowledge. `/links/{linkId}` (`internal/linkstore`) is the one route mounted
+  free of any MCP-specific knowledge. Accepts several callers (`Caller`: the legacy `auth_token_env` as
+  `default` plus `auth.tokens[]`), each verified through the go-sdk's `auth.RequireBearerToken` so the
+  caller's name reaches every MCP request as `auth.TokenInfo.UserID` (and the SDK binds each session to
+  it); `/files` only for callers without a tool allowlist. The allowlist itself is
+  `mcpserver.RestrictTools` (internal/mcpserver/access.go): a receiving middleware that filters
+  `tools/list` and answers `tools/call` of any other tool with `FORBIDDEN_TOOL`
+  (docs/mcp/01-overview.md §5.1). `/links/{linkId}` (`internal/linkstore`) is the one route mounted
   here without that gate — its random id + TTL is the access control, not the shared token.
 - **`internal/backup`** — periodic snapshotting of everything under `data/` that holds irreplaceable
   state: `database.path` (via SQLite's `VACUUM INTO`, safe against a live connection — see `Run`'s doc
diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md
@@ -80,7 +80,7 @@ Every answer like this comes with links to the documents it was built from — s
 
 ## How it works under the hood (short version)
 
-- Runs as a separate service that Miranda talks to over the MCP protocol — so the module itself knows nothing about Telegram, the web UI, or smart speakers, only about medical data.
+- Runs as a separate service that Miranda talks to over the MCP protocol — so the module itself knows nothing about Telegram, the web UI, or smart speakers, only about medical data. Other trusted clients (such as a baby-journal terminal) can get their own token, limited to a list of tools.
 - Documents are processed once, at upload time: text recognition → structured data extraction → the timeline and health card get updated.
 - Questions are handled by an LLM agent that decides for itself which data sources it needs to answer (history, medications, lab results, documents) — no hardcoded scripts.
 - A single static binary, no Docker, self-hosted on your own server — medical data never leaves to someone else's cloud.
diff --git a/config/config.yaml.dist b/config/config.yaml.dist
--- a/config/config.yaml.dist
+++ b/config/config.yaml.dist
@@ -14,8 +14,41 @@
 # ending in _env/_envs). See .env.example.
 
 # http_addr: ":8791"
+
+# auth_token_env: the environment variable holding Miranda's bearer token
+# for /mcp and GET /files/{fileId}. It is the caller named "default" and may
+# use every tool. Set it to "" only if auth.tokens lists every caller.
 # auth_token_env: "MEDICAL_CARD_MCP_TOKEN"
 
+# auth.tokens: further callers, each with its own token (read from the
+# environment variable token_env, never written here) and an optional
+# allowed_tools list (docs/mcp/01-overview.md §5.1). With allowed_tools set,
+# tools/list shows only those tools, a call to any other tool fails with
+# FORBIDDEN_TOOL, and GET /files/{fileId} answers 403. Empty or absent
+# allowed_tools means every tool. Names must be unique ("default" is
+# auth_token_env's), so must token_env; an unknown tool name stops the
+# service at startup. Example: the baby terminal, limited to the journal
+# and card-reading tools, none of which calls an LLM:
+# auth:
+#   tokens:
+#     - name: baby-terminal
+#       token_env: MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL
+#       allowed_tools:
+#         - medical.log_feeding
+#         - medical.finish_feeding
+#         - medical.list_feedings
+#         - medical.delete_feeding
+#         - medical.log_diaper
+#         - medical.list_diapers
+#         - medical.delete_diaper
+#         - medical.log_sleep
+#         - medical.finish_sleep
+#         - medical.list_sleeps
+#         - medical.delete_sleep
+#         - medical.profile
+#         - medical.planned_actions
+#         - medical.list_vital_signs
+
 # public_base_url: the externally reachable http(s) origin (scheme + host +
 # port, no trailing slash) Miranda uses to reach this service — e.g. an SSH
 # tunnel endpoint or a local network address, whatever the real deployment
diff --git a/docs/mcp/01-overview.md b/docs/mcp/01-overview.md
--- a/docs/mcp/01-overview.md
+++ b/docs/mcp/01-overview.md
@@ -133,6 +133,23 @@ Medical Service обязан только:
 
 Авторизация, аутентификация и разграничение доступа являются ответственностью Miranda.
 
+## 5.1. Токены и списки разрешённых Tools
+
+Вызов `/mcp` несёт `Authorization: Bearer <token>`. Токенов может быть несколько — по одному на
+вызывающую сторону (`auth.tokens[]` в конфигурации: `name`, `token_env`, `allowed_tools`):
+
+- `auth_token_env` — исходный общий токен Miranda — остаётся и работает как неявная запись
+  `{name: default}` без ограничений;
+- запись с непустым `allowed_tools` (например, детский терминал) видит в `tools/list` только эти Tools,
+  а вызов любого другого Tool возвращает ошибку Tool `FORBIDDEN_TOOL` (§12) — обработчик не выполняется;
+- пустой `allowed_tools` — все Tools;
+- MCP-сессия привязана к токену, который её открыл: продолжить её с другим токеном нельзя (`403`);
+- `GET /files/{fileId}` (§16) доступен только токенам без ограничений — он отдаёт файл по `fileId` без
+  проверки пользователя.
+
+Неизвестное имя Tool в `allowed_tools` — ошибка при старте сервиса. Внутри разрешённых Tools модель
+доверия прежняя: `userId` передаёт вызывающая сторона, сервис проверяет `shared_with`/`writable_with`.
+
 ---
 
 # 6. Пользователи
@@ -446,6 +463,9 @@ string, необязательный, по умолчанию равен userId
 
 Сообщения предназначены для разработчиков.
 
+`FORBIDDEN_TOOL` — общий код для любого Tool: токен вызывающей стороны не включает этот Tool в свой
+`allowed_tools` (§5.1).
+
 Формирование пользовательских сообщений выполняет Miranda.
 
 ---
@@ -548,7 +568,7 @@ string, необязательный, по умолчанию равен userId
 
 Все остальные возможности сервиса являются внутренними компонентами и недоступны через MCP.
 
-Кроме MCP Tools, сервис отдаёт один HTTP-эндпойнт вне протокола MCP — `GET /files/{fileId}` (см. `02-files.md` §5.1), на том же сервере и с той же bearer-авторизацией, что и `/mcp`. Он не является MCP Tool и не перечислен в таблице выше; на него ссылается `fileUri` в ответе `medical.get_document`.
+Кроме MCP Tools, сервис отдаёт один HTTP-эндпойнт вне протокола MCP — `GET /files/{fileId}` (см. `02-files.md` §5.1), на том же сервере и с той же bearer-авторизацией, что и `/mcp` (только для токенов без `allowed_tools`, §5.1). Он не является MCP Tool и не перечислен в таблице выше; на него ссылается `fileUri` в ответе `medical.get_document`.
 
 ---
 
diff --git a/docs/mcp/02-files.md b/docs/mcp/02-files.md
--- a/docs/mcp/02-files.md
+++ b/docs/mcp/02-files.md
@@ -105,7 +105,7 @@ medical.get_document(documentId) → { ..., "fileUri": "https://<host>/files/<fi
 |------|----------|
 | Метод | `GET` |
 | Путь | `/files/{fileId}` |
-| Авторизация | `Authorization: Bearer <token>` — тот же токен, что и у `/mcp` |
+| Авторизация | `Authorization: Bearer <token>` — токен `/mcp` без ограничения `allowed_tools` (`01-overview.md` §5.1) |
 | Тело ответа | Байты файла как есть |
 | `Content-Type` | MIME-тип файла |
 | `Content-Disposition` | `attachment; filename="<ASCII-fallback>"; filename*=UTF-8''<percent-encoded>` (RFC 6266/5987 — имена файлов здесь регулярно кириллические) |
@@ -117,6 +117,7 @@ medical.get_document(documentId) → { ..., "fileUri": "https://<host>/files/<fi
 | HTTP-статус | Описание |
 |------|----------|
 | `401 Unauthorized` | Отсутствует либо неверен `Authorization: Bearer` |
+| `403 Forbidden` | Токен ограничен списком `allowed_tools` — файлы ему не отдаются |
 | `404 Not Found` | Файл с таким `fileId` не найден |
 | `500 Internal Server Error` | Ошибка файлового хранилища |
 
~~~

- [ ] **Step 7: Smoke-run the real binary locally** (loopback only; throwaway tokens; no real config, `.env` or data)

```bash
mkdir -p /tmp/mc-smoke/config && go build -o /tmp/mc-smoke/mc ./cmd/miranda-medical-card
cat > /tmp/mc-smoke/config/config.yaml <<'EOF'
http_addr: "127.0.0.1:18791"
public_base_url: "http://127.0.0.1:18791"
tls: {enabled: false}
database: {path: "data/smoke.db"}
files: {dir: "data/files"}
auth:
  tokens:
    - name: baby-terminal
      token_env: SMOKE_TERMINAL_TOKEN
      allowed_tools: [medical.log_feeding, medical.finish_feeding, medical.list_feedings]
users:
  - id: mom
  - id: kid
    timezone: Europe/Minsk
    shared_with: [mom]
    writable_with: [mom]
EOF
cd /tmp/mc-smoke && env -i HOME="$HOME" PATH="$PATH" MEDICAL_CARD_CONFIG_DIR=config \
  MEDICAL_CARD_MCP_TOKEN=smoke-miranda SMOKE_TERMINAL_TOKEN=smoke-terminal GEMINI_API_KEY_1=dummy ./mc &
```

Then, with `curl` against `http://127.0.0.1:18791/mcp` (`initialize` → `Mcp-Session-Id`, `notifications/initialized`, then calls with that session id and `Authorization: Bearer smoke-terminal`), check each of these:

| Check | Expected |
|---|---|
| start-up log | `medical-card ready … callers="[default baby-terminal]"` |
| `tools/list` as the terminal | exactly `medical.finish_feeding`, `medical.list_feedings`, `medical.log_feeding` |
| `tools/call medical.ask` as the terminal | `{"code":"FORBIDDEN_TOOL","message":"tool \"medical.ask\" is not allowed for this token"}`, and the log line `WARN … caller=baby-terminal tool=medical.ask` |
| `log_feeding` (breast left, 20 min ago), then `finish_feeding {userId: mom, subjectId: kid}` | `leftMinutes: 20` and `endedAt` set |
| a second `finish_feeding` | `INVALID_FEEDING … no open feeding started in the last 4h0m0s …` |
| `GET /files/x` with the terminal's token | `403` |
| `GET /files/x` with Miranda's token | `404` |
| the terminal's session id sent with Miranda's token | `403` |
| no token | `401` |
| the log, grepped for `smoke-` | no match |

Stop the process and `rm -rf /tmp/mc-smoke`. (Done on 2026-12-12 in the scratch run; every check matched.)

- [ ] **Step 8: Verify, including the final whole-repo gate**

Run the gate (G). Then the final checks against the base:

```bash
golangci-lint run ./... | tail -1            # expect: "12 issues:" (= the base; all pre-existing, none in a touched file)
gofmt -l . ; goimports -l .                  # expect: the 3 pre-existing files only
GOWORK=off go build ./... && GOWORK=off go test ./...   # the module builds without the workspace too
govulncheck ./...                            # pre-existing: "affected by 17 vulnerabilities", same as at 8905b20
git diff --stat 8905b20 -- go.mod go.sum     # expect: empty
```

- [ ] **Step 9: Commit**

```bash
git add cmd/miranda-medical-card config/config.yaml.dist .env.example CLAUDE.md README.md docs/mcp/01-overview.md docs/mcp/02-files.md
git commit -m "Wire auth.tokens into main; document per-caller tokens and allowlists" -m "main resolves every caller's token (refusing an unset or shared one),
applies mcpserver.RestrictTools and hands the callers to httpserver.
Docs: 01-overview §5.1/§12/§16, 02-files §5.1, config.yaml.dist,
.env.example, CLAUDE.md, README." -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 8 (owner / controller): Deploy to the host and register the terminal's token

**Not executed by this plan.** It restarts the live service and changes the host's config, so it is done by the owner or the controller who handles the host. It uses placeholders only:
- `<SSH_LOGIN>@<MIRANDA_HOST>`: the server;
- `<MEDICAL_CARD_DIR>`: the service directory under the service user's home;
- `<CONFIG_FILE>`: one of its `config/*.yaml`;
- `<BABY_TERMINAL_HOST_DIR>`: the terminal's directory, when it exists.

`scripts/deploy.sh` has its target host built in; confirm it is `<SSH_LOGIN>@<MIRANDA_HOST>` before running it.

**Dependencies:** Tasks 1–7 merged to `master`.

- [ ] **Step 1: Back up the live data first**

```bash
ssh <SSH_LOGIN>@<MIRANDA_HOST> 'cd <MEDICAL_CARD_DIR> && ./miranda-medical-card backup'
```
Expected: a new timestamped archive under the configured `backup.dir`. This is the one-shot backup mode, which runs whatever `backup.enabled` says.

- [ ] **Step 2: Deploy the code with the config unchanged**

```bash
./scripts/deploy.sh     # restarts the service: say so first; Miranda's MCP session reconnects on its own
ssh <SSH_LOGIN>@<MIRANDA_HOST> 'journalctl --user -u miranda-medical-card -n 50 --no-pager | grep "medical-card ready"'
```
Expected: `callers="[default]"`, `/healthz` passes (the script checks it). No schema step runs: the `CREATE TABLE IF NOT EXISTS` bootstrap is unchanged.

- [ ] **Step 3: Check Miranda end to end (legacy token, every tool)**

Ask Miranda something that uses a medical tool, e.g. "покажи кормления за сегодня". Then say "начала кормить, левая", wait a minute, and say "закончила кормить". Miranda lists tools on every turn, so `medical.finish_feeding` is available without a Miranda change.

Expected:
- the journal shows `log_feeding` then `finish_feeding` for the same `feedingId`;
- no second `log_feeding` (S-20 on the live model);
- `list_feedings` shows one entry with `endedAt` and `leftMinutes`.

If the model logs a second feeding instead, record it (as ADR 013 recorded the live model's tool choice for sleep), delete the duplicate with `medical.delete_feeding`, and tighten the description in a follow-up.

- [ ] **Step 4: Register the baby terminal's token** (when the terminal is about to be deployed)

1. Generate the token on the host and append it to the service's `.env`. It is never printed, copied into chat or committed:
   ```bash
   ssh <SSH_LOGIN>@<MIRANDA_HOST> 'cd <MEDICAL_CARD_DIR> && printf "MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL=%s\n" "$(openssl rand -hex 32)" >> .env && chmod 600 .env'
   ```
2. Add to `<MEDICAL_CARD_DIR>/config/<CONFIG_FILE>` the `auth.tokens` block from `config/config.yaml.dist`: name `baby-terminal`, `token_env: MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL`, and the 14 tools of spec §3.4.
3. Restart and check:
   ```bash
   ssh <SSH_LOGIN>@<MIRANDA_HOST> 'systemctl --user restart miranda-medical-card && sleep 2 && journalctl --user -u miranda-medical-card -n 20 --no-pager | grep -E "medical-card ready|refusing|allowed_tools"'
   ```
   Expected: `callers="[default baby-terminal]"`, and no start-up error (a typo in a tool name would stop the service with `allowed_tools names "…", which is not a registered tool`).
4. Give the same token value to the terminal's own `.env` (`<BABY_TERMINAL_HOST_DIR>/.env`, variable `MEDICAL_CARD_MCP_TOKEN_BABY_TERMINAL` per spec §9). Copy it host-side, never through a local file or a chat. Miranda's token stays separate (spec §3.1).
5. Spec §5.1 deploy-time checks (owner):
   - every parent's `miranda-auth` username equals a medical-card `users[].id`;
   - each terminal child's `timezone` equals the card's `users[].timezone` for that child;
   - the parents are in the child's `writable_with`.

- [ ] **Step 5: Rollback (only if needed)**

Check out the previous `master` commit locally and run `./scripts/deploy.sh` again. The previous binary ignores the `auth` key (E19), so the terminal's calls get `401` until the code is redeployed; Miranda is unaffected. Restore from Step 1's backup only if data was damaged; nothing in this plan rewrites existing rows.

---

## Decisions taken in this plan (each is also an open question below where the spec was silent or literal)

1. **Default target = §4.4's open feeding** (D-2). Spec §4.2 literally says "the most recent feeding with no `endedAt`". But water and solids are always logged instantly without an end, and so are most voice-logged bottles. Taken literally, "закончила кормить" after a quick water log would target the water entry and fail. Using the terminal's own open-feeding definition keeps the card and the terminal in agreement (S-25, S-26).
2. **`endedAt` may equal `startedAt`**, as in `log_feeding` (`prepareFeeding` rejects only "before"). Spec §4.2 rule 3 says "later than" but also "the same rules as `log_feeding`"; this takes the latter. A finish within the first minute then records 1 breast minute instead of failing.
3. **Unknown tool names are checked at start-up by `mcpserver.RestrictTools`, not in `config.validate()`** (spec §4.3 says `validate()`). `validate()` can't see the registry: `internal/mcpserver` imports `internal/config`, and duplicating the tool list in `config` would let it drift. The effect is the same: the service refuses to start. `validate()` still rejects duplicates, empty names and envs, and empty or duplicate tool names.
4. **`GET /files/{fileId}` is denied (`403`) to any caller with an allowlist.** The spec is silent. That route serves any stored document by id with no user check (ADR 003), which a compromised terminal must not reach (spec §3.1).
5. **`auth_token_env: ""` is allowed when `auth.tokens` is non-empty**, and the name `default` is reserved while it is set. The spec is silent.
6. **Hardening beyond the spec** (D-9), each cheap and tested:
   - sessions are bound to their token (go-sdk `TokenInfo.UserID`);
   - a caller without an entry is refused;
   - a token value shared by two callers stops start-up;
   - token values never reach errors or logs.
7. **`FORBIDDEN_TOOL` is a tool error** (`IsError` plus the usual `{"code","message"}` text) returned by middleware before the handler, not a JSON-RPC error, as spec §4.3 says ("an MCP tool error"). It is logged at `Warn`.
8. **A finish that loses the race to a concurrent delete** also reads "already finished" (0 rows from the guarded `UPDATE`), as spec §4.2 rule 5 says.
9. **Docs ship with the code** (T3, T7) per the repo's `CLAUDE.md`, not as a separate task.

## Open questions for the owner (none is decided silently here)

1. **Confirm decision 1** (default target = §4.4 open feeding, not "any feeding without `endedAt`"). If the literal reading is wanted, drop the three amount conditions from `isOpenFeeding` (T2 mutation 2 shows which test then changes).
2. **Confirm decision 2** (`endedAt` = `startedAt` allowed, 1 minute recorded) versus a strict "later than".
3. **Confirm decision 4** (restricted tokens get no `/files` at all). The terminal never needs it today. If a future restricted caller needs files, the rule could become "allowed iff `medical.get_document` is in its list".
4. **An ADR for these two changes?** ADR 011/013 recorded the journals and the sleep exceptions to "no editing". This plan updates the domain and MCP docs but adds no ADR 014. Say if one is wanted; it would mostly restate the decisions above.
5. **`open: true` on `list_feedings` entries**, like `list_sleeps`? Today an entry without `endedAt` may be an instant log or a feeding in progress, and the terminal applies §4.4 itself. A card-side flag would make the definition single-sourced, but it changes the output shape Miranda sees.
6. **`govulncheck`:** 17 reachable findings exist on `master` today (`golang.org/x/net` v0.41.0 and others, plus the standard library for the local toolchain). This plan doesn't bump dependencies. Schedule a separate dependency bump?

---

## Self-review

**Contract coverage:**

| Contract | Tasks / tests |
|---|---|
| D-1 | T1 (`TestFeedingRepository_Finish_GuardedByEndedAtIsNull`), T2 (`TestFinishFeeding_ConcurrentFinishesOneWins`, `…_AlreadyFinished`, `…_BreastOneSideDefaultsMinutesToElapsed` keeps `loggedBy`), T3 (`TestServer_FinishFeeding_OtherParentFinishesTheStartedFeeding`) |
| D-2 | T2 (`TestFinishFeeding_DefaultTargetIsTheLatestOpenFeeding`), T3 (`TestServer_FinishFeeding_DefaultsToTheLatestOpenFeeding`) |
| D-3 | T2 (`…_ValidatesTheMergedRow` with 14 cases, `…_ElapsedMinutesAreClamped`, `…_BothSidesNeedBothMinutes`, `…_BottleMergesOverStartedFields`), T3 (`TestServer_FinishFeeding_RejectsWrongShape`) |
| D-4 | T1 (`TestFeedingRepository_Finish_IsOwnerScoped`), T2 (`TestFinishFeeding_OtherUsersFeedingLooksMissing`), T3 (`TestServer_FinishFeeding_UserIsolation`) |
| D-5 | Data-safety analysis; no schema diff in any task; the existing `TestFeedingProvider_DaySummary` and `TestLogFeedings_*` pass unchanged |
| D-6 | T4 (`TestLoad_LegacyAuthTokenIsAnUnrestrictedDefaultCaller`, `…_AuthTokensFollowTheLegacyOne`, `…_AuthTokensWithoutTheLegacyToken`), T7 (`TestBuildCallers_LegacyTokenAndRestrictedCallers`) |
| D-7 | T6 (`TestRestrictTools_ListShowsOnlyTheCallersTools`, `…_CallOutsideTheListIsForbidden`), T7 smoke step |
| D-8 | T4 (`TestLoad_AuthTokenRules`, 9 cases), T6 (`TestRestrictTools_RejectsUnknownToolNames`) |
| D-9 | T5 (`TestNew_FilesRouteOnlyForUnrestrictedCallers`, `TestNew_MCPRouteNamesTheCaller`), T6 (`…_SessionIsBoundToItsToken`, the orphan caller), T7 (`TestBuildCallers_RefusesAMissingOrSharedToken`, smoke grep for token values) |
| D-10 | T3 Step 6, T7 Step 6 |
| D-11 | T3 (`TestServer_FinishFeeding_DescriptionSteersMiranda`); T8 Step 3 on the live model |
| D-12 | the gate step of every task; T7 Step 8 (`go.mod`/`go.sum` diff empty) |

**Placeholders:** none in the code. Every new file is given whole; every modified file is given as an exact diff taken from the verified commits. The host appears only as `<SSH_LOGIN>@<MIRANDA_HOST>`, `<MEDICAL_CARD_DIR>`, `<CONFIG_FILE>` and `<BABY_TERMINAL_HOST_DIR>`.

**Flake check:**
- Pipeline tests pass explicit `endedAt` values on minute boundaries. The two that rely on "now" (`…_DefaultTargetIsTheLatestOpenFeeding`, `TestServer_FinishFeeding_DefaultsToTheLatestOpenFeeding`) only compare ids, plus minutes computed from explicit times.
- `…_ConcurrentFinishesOneWins` asserts the outcome (one success, the rest "already finished"), which holds for every interleaving. The single-connection SQLite pool serialises the statements, and the guarded `UPDATE` handles a stale read.
- `-count=3` for the pipeline and `-count=2` for the HTTP tests passed.
- `TestServer_FinishFeeding_*` use `yesterdayMinsk()` like the existing journal tests, so they never trip the future-time check.

**Type consistency, checked across tasks:**
- `storage.{FeedingPatch, FeedingRepository.Finish}`;
- `pipeline.{FeedingFinish, Pipeline.FinishFeeding}` and unexported `finishableFeedingTypes`, `feedingToFinish`, `isOpenFeeding`, `mergeFeedingFinish`, `elapsedBreastMinutes`, `validateFeedingText`;
- `mcpserver.{FinishFeedingInput, finishFeedingHandler, ToolAccess, RestrictTools}` and unexported `toolAllowlist`, `registeredTools`, `methodListTools`, `methodCallTool`, `codeForbiddenTool`;
- `config.{AuthConfig, AuthTokenConfig, LegacyAuthTokenName, Config.Auth, Config.AuthTokens}` and unexported `validateAuthTokens`;
- `httpserver.{Caller, New(mcp, files, links, []Caller)}` and unexported `requireCaller`, `requireFiles`, `tokenInfoTTL`;
- `main.{buildCallers, callerNames}`;
- test-only: `startFeeding`, `newTestServer`, `terminalTools`, `bearer`, `newRestrictedHTTPServer`, `connectAs`, `toolNames`, `get`.

**Ordering:**
- Storage → pipeline → tool, each layer tested before the next uses it.
- Config before the HTTP layer that names its constant.
- The middleware after both the tool (its allowlist names it) and the HTTP layer (its tests need `TokenInfo`).
- Wiring last, so every intermediate commit runs with Miranda's single token exactly as today: T5's adapter keeps `default` with files access, and no `RestrictTools` runs before T7.
- Deploy only by the owner.

---

## Execution record

Executed on 2026-12-12 in the **real** `miranda-medical-card` checkout (not a scratch clone): `git am` of the seven patches from `2026-12-12-plan-d-patches/` onto a new branch `finish-feeding-allowlist` off `master` `8905b20`. All seven applied cleanly; the commit messages and trailers are the patches'. The task-to-commit mapping (scratch commits are the ones the plan's code blocks were copied from):

| Task | Scratch commit | Real commit |
|---|---|---|
| T1 storage.Finish | `4b54f8e` | `fbc95d9` |
| T2 pipeline.FinishFeeding | `bcbffbc` | `96d47e8` |
| T3 medical.finish_feeding | `b2e6ec4` | `cb08913` |
| T4 config auth.tokens | `a73b56f` | `f0cf0df` |
| T5 httpserver callers | `4f36c32` | `f2f60c5` |
| T6 mcpserver.RestrictTools | `984de3f` | `17df9e0` |
| T7 main wiring + docs | `61a9ad5` | `8d7d52b` |

**Verification on the real checkout** (sibling `miranda-llm` at `5b09833`, the same gitignored `go.work`, local go1.27.3):
- **Gate (G) at the tip `8d7d52b`**, changed files measured against `8905b20` (17 Go files): gofmt and goimports clean; `go build ./...` and `go vet ./...` pass; `golangci-lint run --new-from-rev=8905b20 ./...` → `0 issues.`; `go test ./... -race` → every package `ok`; `GOWORK=off go mod tidy -diff` empty.
- **Task 7 Step 8 final checks:** whole-repo `golangci-lint run ./...` → `12 issues:` (all pre-existing, as at the base); `gofmt -l .` and `goimports -l .` list only the 3 pre-existing files (T4 fixed `internal/config/config.go` as planned); `GOWORK=off go build ./... && GOWORK=off go test ./...` clean; `govulncheck ./...` → "affected by 17 vulnerabilities", the same as at `8905b20`; `git diff --stat 8905b20 -- go.mod go.sum` empty.
- **Task 7 Step 7 smoke run re-executed on this checkout** (loopback `127.0.0.1:18791`, throwaway tokens, throwaway `/tmp/mc-smoke`, removed afterwards). Every check in the step's table matched: start-up `callers="[default baby-terminal]"`; the terminal's `tools/list` is exactly `medical.finish_feeding`, `medical.list_feedings`, `medical.log_feeding`; `medical.ask` as the terminal → `IsError` with `{"code":"FORBIDDEN_TOOL","message":"tool \"medical.ask\" is not allowed for this token"}` and the log line `WARN … caller=baby-terminal tool=medical.ask`; `log_feeding` (breast left, started 20 min ago) then `finish_feeding {userId: mom, subjectId: kid}` → `leftMinutes: 20`, `endedAt` set, same `feedingId`; a second `finish_feeding` → `INVALID_FEEDING … no open feeding started in the last 4h0m0s …`; `GET /files/x` → `403` with the terminal's token, `404` with Miranda's; the terminal's session id with Miranda's token → `403`; no token → `401`; no `smoke-` token value anywhere in the log.
- The per-task **red and mutation steps were not re-run** on the real checkout: they were verified in the scratch execution and replay that the patch series records (see the patches' README and each task's Step 2/5).

**Merge:** `master` fast-forwarded `8905b20..8d7d52b` and pushed to origin (owner-approved, 2026-12-12). The branch `finish-feeding-allowlist` is kept at the same tip.

**Task 8, Steps 1–2 executed on 2026-12-12** against `archer@miranda` (`~/miranda-medical-card`, the host built into `scripts/deploy.sh`):
- **Step 1 (backup):** `./miranda-medical-card backup` → `backup ok`, archive `/home/archer/.backups/miranda-medical-card/backups/medical-card-20261212-175028.tar.gz` (2,327,901 bytes; database=true, config=true, env=true; sha256 `026709c4bbec27403d63a036f51cbc580f815de92b225b5e6f1b80208b224c13`).
- **Step 2 (deploy):** `./scripts/deploy.sh` with the host config and `.env` unchanged. Service restarted and `active`, healthz `ok`; start-up log `medical-card ready … callers=[default]`, no start-up error. No schema step ran (bootstrap unchanged).
- **Server-side MCP check:** an `initialize` → `tools/list` round trip on the host as the default token (read from the host's `.env` host-side, never printed) lists all 34 tools including `medical.finish_feeding`.
- **Step 3 (live-model check) passed on 2026-12-12.** The owner said "начала кормить, левая" and then "закончила кормить" through Miranda. The service journal shows exactly one `log_feeding` (17:54:29Z, `userId=archer subjectId=eugene entries=1 duplicates=0`) and one `finish_feeding` (17:54:51Z, `feedingId=feed_d7eaecb7-a781-46aa-8e9e-aea7094c2048`), no second `log_feeding`, no `WARN`/`ERROR`. `list_feedings` shows the one new entry with `endedAt` set: `startedAt 20:49`, `endedAt 20:54` (Europe/Minsk), `breastSide left`, `leftMinutes 5` (the elapsed-time default), `loggedBy archer` — the model named the start time, and the finish merged over that same row. The live model chose `finish_feeding` on its own (D-11/S-20): no description tightening and no ADR 013-style follow-up needed.
- **Step 4 (register the terminal's token)** is deferred by owner decision (2026-12-12) until the terminal is about to be deployed; the host keeps only the unrestricted `default` caller until then. Step 5 (rollback) was not needed.

The open questions above (decisions 1/2/4, an ADR 014, an `open` flag on `list_feedings`, the dependency bump for the 17 govulncheck findings) are still the owner's to answer; the shipped code implements the decisions as written in this plan.
