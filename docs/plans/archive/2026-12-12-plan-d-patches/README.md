> **ARCHIVED (2026-12-12).** Moved from `miranda-baby-terminal/docs/plans/` together with the plan. The series was applied to the real repository (commits `fbc95d9`…`8d7d52b`); the patches are kept as the execution record. The plan link below remains valid.

# Plan D implementation (medical card): patch series

Plan: `../2026-12-12-medical-card-finish-feeding-allowlist-plan.md`.

These seven patches are Tasks 1–7 of Plan D, implemented and replayed in a
scratch clone of `miranda-medical-card` (each task: tests red on the parent,
gate green on the commit: gofmt/goimports, golangci-lint, `go test -race`,
`go mod tidy -diff`). Plan D itself has not been through the review swarm.

**Applied on 2026-12-12:** `git am` of this series onto the real
`miranda-medical-card` repository (branch `finish-feeding-allowlist` off
`8905b20`, commits `fbc95d9`…`8d7d52b`); the gate and the Task 7 smoke run
were re-verified on the real checkout, `master` was fast-forwarded to
`8d7d52b` and pushed to origin. See the plan's Execution record. The code
was deployed to the live host the same day (Task 8 Steps 1–2: backup,
deploy with config unchanged, `callers=[default]`), and the owner's
live-model check (Step 3) passed: one `log_feeding` + one `finish_feeding`
on the same row, no duplicate. Pending: the terminal's token registration
(Step 4, deferred until the terminal is about to be deployed).

Base: `miranda-medical-card` `master` at `8905b20` ("ADR 013: record Miranda's
tool choice on production").

How they were applied (historical):

```bash
cd <path to miranda-medical-card>
git switch -c finish-feeding-allowlist 8905b20
git am <path to this directory>/*.patch
```

Verified: applying them to a fresh clone at `8905b20` produces a tree
identical to the verified scratch branch.

Task 8 of the plan (deploy to the host, register the terminal's token) is a
manual owner/controller step and has no patch.

Open questions for the owner are listed at the end of the plan (default target
of `finish_feeding`, `endedAt == startedAt`, `/files` for restricted tokens,
an ADR 014, an `open` flag on `list_feedings`, a separate dependency bump for
the 17 reachable govulncheck findings on that repository's master).
