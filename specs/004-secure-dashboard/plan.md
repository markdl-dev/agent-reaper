# Implementation Plan: Secure Read-Only Dashboard

**Branch**: `004-secure-dashboard` | **Date**: 2026-12-04 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/004-secure-dashboard/spec.md`

## Summary

Add `agent-reaper serve`: a foreground, server-rendered dashboard on loopback (or an exact
local tailnet address) that shows the process inventory, explanations, host resources with
history, and the audit ledger, read-only. Every request passes a Host check; every page needs
a session obtained by exchanging a one-time token (owner-only file) through a login form that
passes Origin and CSRF checks. Pages reuse the CLI's redacted report documents, so the
dashboard and the CLI show the same data. Design decisions are in [research.md](research.md);
entities in [data-model.md](data-model.md); the command and HTTP contract in
[contracts/serve.md](contracts/serve.md); validation in [quickstart.md](quickstart.md).

## Technical Context

**Language/Version**: Go (pinned in `go.mod`; `GOTOOLCHAIN=local`)

**Primary Dependencies**: standard library only (`net/http`, `html/template`, `embed`,
`crypto/rand`, `crypto/subtle`, `net/netip`); existing `golang.org/x/sys` and
`BurntSushi/toml`. No new dependency.

**Storage**: one owner-only file, `<state>/dashboard-token`, written once per start under the
state lock; everything else in memory. Reads
of the existing history and audit ledger, read-only and without the state lock.

**Testing**: `go test -race`; unit tests with injected clocks, interface lists and
collectors; e2e tests that build the binary, start `serve` on `127.0.0.1:0`-style ephemeral
ports and send real HTTP requests (AP-5); `test/lint` guards; a local browser visual check.

**Target Platform**: macOS (darwin/arm64, darwin/amd64) full; Linux loopback (tailnet
detection may be partial and fails closed).

**Project Type**: CLI with an embedded server-rendered dashboard.

**Performance Goals**: every page within 10 s on a host with ≥ 700 processes; 50 concurrent
page loads run at most one collection per data kind (SC-007).

**Constraints**: no outbound connections (except the already-configured loopback probe of
`status`); no file changes except the start-up token write (and creating the state
directory and lock when absent); no signals except existing read-only helper
time limits; no JavaScript; bounded request sizes and times (research R8).

**Scale/Scope**: one operator per host; ≤ 16 sessions; four page kinds plus login.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | How the design complies | Status |
| --- | --- | --- |
| I Observe first | Uses the v1.4.0 dashboard-authentication exception (DR-019, merged in PR #34): private state directory and lock created when absent; one atomic `dashboard-token` write per start through `dashboard-token.tmp` under the non-blocking state lock; hostile links, types, owners and hard links refused; each server accepts only its own token. No other file or workload mutation. Proven by T006 and e2e tree snapshots (FR-020…FR-023, FR-055). | pass (design); tests pending (T006, T021) |
| II Preview equals execution | The token write is the third non-plan write under v1.4.0; no plan execution and no workload action. | pass |
| III Revalidate, fail closed | Unknown tailnet interfaces → refuse non-loopback; unknown process reference → 404; unavailable data shown as such. | pass |
| IV Protect live services | Read-only; no signals. | pass |
| V Explicit, bounded side effects | Listening only when `serve` is run; no outbound client (lint); request size/time limits; single-flight collections. | pass |
| VI Secrets never leak | Pages use the CLI's redacted documents; token never rendered or printed; error pages carry no request data; SC-005 grep. | pass |
| VII Auditable actions | No actions; audit ledger shown read-only. The only write (start-up token) serializes on the state lock; page and authentication requests never take it (R9), so CLI `plan`/`apply` are not blocked. | pass |
| VIII Secure remote surface | Every request is authenticated except the minimum needed to authenticate: `GET`/`POST /login` and `/static/style.css`, which carry no host data, pass the Host check first, and change no state except the token-for-session exchange (POST also needs Origin and login CSRF). Loopback default; wildcard/LAN/public refused; tailnet only as exact local address; one-time token → HttpOnly SameSite=Strict session; Host allowlist first; Origin + CSRF on every POST; no actions and no `--allow-actions`. | pass |
| IX Test-first safety | Each control gets failing tests before implementation (tasks phase), including AP-5 against the built binary. | pass (planned) |
| X Simplicity | Standard library; server-rendered; no JavaScript; one new package. | pass |

Post-design re-check: the first plan's unconditional pass was incorrect under constitution
v1.3.0. The v1.4.0 amendment (DR-019) merged in PR #34 (`d768e95`) after independent review
and exact-head CI; all principles were re-checked against it (table above). The token-file
safety requirements are still to be proven by tests; this plan is not evidence that the
implementation is verified. One recorded limitation: the
`100.64.0.0/10` range is shared with other CGNAT/VPN uses (research R2); the address must still
be assigned locally, and every authentication check applies.

## Project Structure

### Documentation (this feature)

```text
specs/004-secure-dashboard/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/serve.md
├── checklists/requirements.md
└── tasks.md            # /speckit-tasks
```

### Source Code (repository root)

```text
cmd/agent-reaper/                 # unchanged entry point
internal/dashboard/               # new
├── listen.go                     # listen validation, interface lookup seam (net, net/netip)
├── server.go                     # http.Server, limits, route table (net/http)
├── guard.go                      # headers, Host, method, Origin, CSRF, session middleware
├── auth.go                       # token file, login nonces, sessions, limiter
├── data.go                       # single-flight page-data cache over existing collectors
├── pages.go                      # handlers rendering templates
├── templates/*.html, static/style.css   # embedded
└── *_test.go
internal/report/audit.go          # export an audit document builder (CLI output unchanged)
internal/audit/                   # ledger read without the lock probe (helper)
internal/cli/cli.go               # `serve` command, flags, exit codes; doctor wiring
internal/doctor/doctor.go         # `dashboard` row
test/e2e/dashboard_test.go        # AP-5 and read-only proofs against the built binary
test/lint/nosignal_test.go        # netAllowed: dashboard listen/server files only; no client
docs/dashboard.md                 # serve, token, tailscale serve route, unsupported exposure
.agents/skills/verify-agent-reaper/  # feature map entry for the dashboard (post-merge check)
```

**Structure Decision**: one new package `internal/dashboard` owns the HTTP surface; it depends
on existing `report`, `monitor`, `proc`/`classify`, `audit`, `state` and `redact` code and adds
no new collectors.

## Delivery Breakdown

Two independently safe PRs on `main`, each with exact-head CI and an independent full
review. Every security control lands in increment A, before or with the first page; increment
B only adds read-only pages and documentation behind the same envelope.

### Increment A — `serve` with the full security envelope, inventory and explanation pages

- **Tasks:** T001–T031 (`tasks.md` Phases 1–4).
- **Requirements:** FR-001…FR-023, FR-030…FR-033, FR-040, FR-041, FR-044, FR-045, FR-047,
  FR-050…FR-055; SC-001…SC-005, SC-006 (inventory, explanation), SC-007, SC-008 (those pages),
  SC-009.
- **Seams:** `internal/dashboard` (all files), `internal/cli` (`serve`), `internal/report`
  (export the explain document builder; CLI output unchanged), `test/lint` (`netAllowed` for
  `listen.go`, `server.go`, `guard.go` and `pages.go`; no outbound client), `test/e2e`.
- **Base and dependencies:** `main` with constitution v1.4.0 (`d768e95` or later). No dependency on B.
- **Tests:** unit (listen validation, token, sessions, limiter, CSRF, headers, single flight),
  e2e AP-5 against the built binary, read-only tree snapshots, fixture signal logs, redaction
  grep, scan/explain equivalence.
- **Independent acceptance:** a user can start `serve`, log in once with the token, see the
  inventory and explanations, log out; every AP-5 probe and bind refusal gives the required
  result; nothing else changes on disk apart from the token file (and the state directory and
  lock file when they did not exist); no fixture is signalled.
- **Safe alone:** yes. If B never lands, the dashboard has the complete envelope and two
  read-only pages; nothing is exposed beyond `scan`/`explain` data.
- **Rollback:** revert the PR. The only artifact left on hosts is a stale `dashboard-token`
  file, which is useless (consumed, expired or replaced) and owner-only.

### Increment B — resources, history and audit pages; doctor; documentation; visual check

- **Tasks:** T032–T046 (`tasks.md` Phases 5–8).
- **Requirements:** FR-042, FR-043, FR-046, FR-060, FR-061; SC-006 (status, audit), SC-008
  (those pages), SC-010; re-runs SC-001, SC-004, SC-005 and SC-009 over the new routes.
- **Seams:** `internal/dashboard` (pages, data kinds), `internal/report` (audit document
  builder export), `internal/audit` (read without lock probe), `internal/doctor`,
  `docs/dashboard.md`, `test/e2e`, verifier feature map (post-merge).
- **Base and dependencies:** `main` after increment A.
- **Tests:** status and audit equivalence with the CLI; damaged and in-progress ledger; no
  lock probe (lint or test seam); doctor row; e2e AP-5 and headers over the new routes;
  browser visual check with screenshots.
- **Independent acceptance:** all four page kinds match the CLI for the same fixtures; the
  state directory is unchanged except the token file (and the state directory and lock file
  when they did not exist); documentation describes the tailnet route and refused exposures.
- **Rollback:** revert the PR; increment A keeps working.

### Aggregate whole-feature acceptance

After A and B are merged: on a clean checkout of `main`, full CI on the merge commit, the
quickstart table on macOS, SC-001…SC-010 together (including a live-host run with at least
700 processes for SC-007 and the browser visual check), recorded in
`specs/004-secure-dashboard/verification.md` (task T047). Only then close issue #4.

## Complexity Tracking

The token-file design conflicted with v1.3.0 Principles I and II and was resolved by the
reviewed v1.4.0 amendment (DR-019, PR #34), not an implicit waiver. No remaining violation.
All other controls and the whole-feature acceptance remain required.
