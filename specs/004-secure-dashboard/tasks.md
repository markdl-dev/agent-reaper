---

description: "Task list for F04 — Secure read-only dashboard"
---

# Tasks: Secure Read-Only Dashboard

**Input**: Design documents from `/specs/004-secure-dashboard/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/serve.md, quickstart.md

**Tests**: Required. Constitution Principle IX (test-first safety) applies: every security
control's failing behavioural test is written and seen failing before its implementation.
No page or route is implemented before the middleware and tests that guard it.

**Organization**: Grouped by delivery increment (plan.md "Delivery Breakdown"), then by user
story. Increment A = Phases 1–4; increment B = Phases 5–8; Phase 9 = aggregate acceptance.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on an incomplete task)
- **[Story]**: user story from spec.md (US1…US5)

## Path conventions

Go module at the repository root: `internal/dashboard/` (new), `internal/cli/`,
`internal/report/`, `internal/audit/`, `internal/doctor/`, `test/e2e/`, `test/lint/`, `docs/`.

---

# Increment A — `serve` with the full security envelope, inventory and explanation pages

## Phase 1: Setup

- [x] T001 Create package `internal/dashboard` with `doc.go` describing its read-only contract (FR-020…FR-022) and empty embedded `templates/` and `static/` directories wired through `embed` in `internal/dashboard/assets.go`
- [x] T002 [P] Extend `test/lint/nosignal_test.go` `netAllowed` to allow `net`/`net/netip` only in `internal/dashboard/listen.go` and `net/http` only in `internal/dashboard/server.go`, `internal/dashboard/guard.go` and `internal/dashboard/pages.go`; keep the planted-violation self-test covering a disallowed dashboard file (research R11)
- [x] T003 [P] Add lint test `TestDashboardHasNoOutboundClient` in `test/lint/nosignal_test.go`: no `http.Client`, `http.Get`/`Post`/`Head`/`NewRequest`, `net.Dial*` or `http.DefaultClient` in any non-test file under `internal/dashboard/` (FR-006; test files may use a client to probe the server); write it failing against a planted file first

## Phase 2: Foundational — security envelope (blocks every route)

### Tests first (write, run, see them fail)

- [x] T004 [P] Write table tests in `internal/dashboard/listen_test.go` for listen validation with an injected interface list: loopback v4/v6 accepted; `0.0.0.0`, `::`, RFC 1918, link-local, public, hostnames and malformed values refused; a tailnet-range address accepted only when assigned locally; interface lookup error refuses every non-loopback address (data-model.md `ListenAddress.IP`, `ListenAddress.Port`; FR-002…FR-004)
- [x] T005 [P] Write tests in `internal/dashboard/hosts_test.go` for allowed-host derivation and `--allow-host` validation (data-model.md `AllowedHosts.Hosts`, `AllowedHosts.AllowHost`): wildcard, IP literal, no-dot, upper-case normalisation, over-long names
- [x] T006 [P] Write tests in `internal/dashboard/auth_test.go` for the login token: 32 random bytes, file mode 0600, no-follow (a planted symlink at `dashboard-token` or `dashboard-token.tmp` is refused), a hard-linked, foreign-owned or non-regular token file refused, non-private state directory refused, a state directory that is itself a symbolic link refused before writing (nothing created at the link target; existing state-directory rules, which do not refuse symlinked parent directories), file replaced atomically at start through `dashboard-token.tmp` with the state lock held (a held lock makes start fail with `state.ErrBusy` after the bounded retry; nothing written), a valid leftover temporary removed, no temporary left after success or failure, neighbouring files unchanged, a value written by another server rejected, digest-only in memory, single use, 10-minute expiry with an injected clock, failed attempts do not consume (data-model.md `LoginToken.Secret`, `LoginToken.Digest`, `LoginToken.ExpiresAt`, `LoginToken.Used`, `LoginToken.File`; FR-007…FR-009, FR-055)
- [x] T007 [P] Write tests in `internal/dashboard/auth_test.go` for login nonces and sessions: nonce expiry and 64-entry bound (data-model.md `LoginNonce.Value`, `LoginNonce.ExpiresAt`); session ID stored hashed, CSRF per session, idle 30 min and total 12 h expiry, 16-session bound, logout ends it (data-model.md `Session.ID`, `Session.CSRF`, `Session.CreatedAt`, `Session.LastSeen`; FR-010…FR-012); comparisons use constant time (FR-014)
- [x] T008 [P] Write tests in `internal/dashboard/auth_test.go` for the login limiter: 5 failures within a minute block logins for 60 s with 429; successful login unaffected outside the block (data-model.md `LoginLimiter.Failures`, `LoginLimiter.BlockedUntil`; FR-013)
- [x] T009 [P] Write middleware tests in `internal/dashboard/guard_test.go` with `httptest`: security headers on every response including errors (FR-051); Host check first, 421 for a foreign Host on every route with no body data (FR-015); 405 for wrong methods and no state change on GET (FR-019); POST without or with a foreign Origin → 403 (FR-017); POST without or with a wrong CSRF field → 403 (FR-018); protected route without session → 401 with the login page and no host data (FR-016); check order Host → method → Origin/CSRF → session
- [x] T010 [P] Write tests in `internal/dashboard/server_test.go` for request limits: header over 16 KiB → 431, body over 4 KiB → 413, absolute-form target → 400, and the configured server timeouts (FR-052)
- [x] T011 [P] Write tests in `internal/dashboard/data_test.go` for the shared page-data cache with a counting fake collector: 50 concurrent requests run one collection; results reused for 5 s; one in-flight collection per kind; collection errors are shown, not cached as success (FR-053, FR-054)

### Implementation (only after the tests above fail)

- [x] T012 Implement listen validation and the interface lookup seam in `internal/dashboard/listen.go` (research R2; data-model.md `ListenAddress.IP`, `ListenAddress.Port`, `ListenAddress.Kind`) until T004 passes
- [x] T013 Implement allowed-host derivation and `--allow-host` validation in `internal/dashboard/hosts.go` (research R5a; data-model.md `AllowedHosts.Hosts`, `AllowedHosts.AllowHost`) until T005 passes
- [x] T014 Implement token file, login nonces, sessions and the limiter in `internal/dashboard/auth.go`, reusing `internal/state` private-directory checks and `state.Dir.Lock` for the token write; write the token through the fixed temporary `dashboard-token.tmp` in `auth.go` as research R3 describes, not through `state.ReplaceFileAtomic`, whose random temporary names the constitution's fixed-name rule does not allow (research R3, R4, R5b, R7; data-model.md `LoginToken.Secret`, `LoginToken.Digest`, `LoginToken.IssuedAt`, `LoginToken.ExpiresAt`, `LoginToken.Used`, `LoginToken.File`, `LoginNonce.Value`, `LoginNonce.ExpiresAt`, `Session.ID`, `Session.CSRF`, `Session.CreatedAt`, `Session.LastSeen`, `LoginLimiter.Failures`, `LoginLimiter.BlockedUntil`) until T006–T008 pass
- [x] T015 Implement the middleware chain (headers, limits, Host, method, Origin, CSRF, session) in `internal/dashboard/guard.go` (research R5, R6) until T009 passes
- [x] T016 Implement the `http.Server` with limits and the route table (login, logout, static only at this point) in `internal/dashboard/server.go` (research R8) until T010 passes
- [x] T017 Implement the single-flight page-data cache in `internal/dashboard/data.go` (research R8, data-model.md `PageData`) until T011 passes

**Checkpoint**: the envelope is complete and tested; no data page exists yet.

## Phase 3: User Story 1 — Log in to a dashboard that refuses everyone else (P1)

**Goal**: `serve` starts on an allowed address, prints URL and token path, accepts one login,
refuses everything else.

**Independent test**: AP-5 probes and bind refusals against the built binary.

### Tests first

- [x] T018 [P] [US1] Write e2e `TestServeRefusesListenAddresses` in `test/e2e/dashboard_test.go`: `serve --listen` with `0.0.0.0:0`, `[::]:0`, a LAN address, a public address, a hostname → exit 5 (or 2 for malformed), nothing listening afterwards; a port already in use → exit 1; the state lock held by a test helper before start → exit 6 after the bounded retry, with no `dashboard-token` or `dashboard-token.tmp` written and the helper's lock untouched; `--allow-actions` or any flag disabling a check → usage error, exit 2 (SC-002, FR-005)
- [x] T019 [P] [US1] Write e2e `TestServeAP5` in `test/e2e/dashboard_test.go` against the built binary on an ephemeral loopback port with a temporary state dir and HOME: no session → 401; bad Host → 421; cross-origin login and logout → 403; missing/wrong CSRF → 403; no refused body contains host data (SC-001)
- [x] T020 [P] [US1] Write e2e `TestServeTokenOnce` in `test/e2e/dashboard_test.go`: stdout prints URL and token path but not the token; the token file is 0600; one successful login sets `agent_reaper_session` with `HttpOnly` and `SameSite=Strict`; reuse of the token fails; a restart replaces the token and the old one fails; logout ends the session (SC-003, FR-008, FR-010, FR-012)
- [x] T021 [P] [US1] Write e2e `TestServeReadOnly` in `test/e2e/dashboard_test.go`: tree snapshots of the state dir and HOME before/after a full session show only `dashboard-token` (and the state directory and `lock`, when they did not exist) added and no `dashboard-token.tmp`; after `serve` has started, a test-owned helper holds the state lock exclusively for the whole session, and login, `/`, `/process/<ref>` and logout still succeed while the helper's lock stays held (page and authentication requests never take or wait for the lock; constitution v1.4.0 §I); disposable fixtures report no signals; interrupt exits 0 and deletes nothing (SC-004, FR-021…FR-023)

### Implementation

- [x] T022 [US1] Add login and logout pages (`templates/login.html`, `templates/layout.html`, `static/style.css`) and handlers in `internal/dashboard/pages.go`, behind the T015 middleware
- [x] T023 [US1] Add the `serve` command to `internal/cli/cli.go` (flags `--listen`, `--allow-host`, `--state-dir`, `--policy`; exit codes per contracts/serve.md; interrupt handling) and its usage text; until T018–T021 pass

**Checkpoint**: Increment A envelope works end to end with login only.

## Phase 4: User Story 2 — See the process inventory and explanations (P1)

**Goal**: inventory and explanation pages matching `scan` and `explain`.

**Independent test**: fixtures compared with `scan --json`/`explain --json`; planted secret absent.

### Tests first

- [x] T024 [P] [US2] Write e2e `TestDashboardInventoryMatchesScan` in `test/e2e/dashboard_test.go`: orphan, mux and secret-argv fixtures; logged-in `/` shows the same classification and reasons as `scan --json` for those pids and the collection time (SC-006, SC-008, FR-040, FR-044)
- [x] T025 [P] [US2] Write e2e `TestDashboardExplain` in `test/e2e/dashboard_test.go`: `/process/<pid>-<start>` matches `explain --json`; an unknown reference → 404; a gone process → "gone" (data-model.md `ProcessRef`; FR-041, FR-045)
- [x] T026 [P] [US2] Write e2e `TestDashboardRedaction` in `test/e2e/dashboard_test.go`: planted secrets in argv, executable path, a credential URL and a fixture environment value, and the login token, absent from every page body, response header and process output; 4xx/5xx bodies and stderr carry no request data or host data (SC-005, FR-030…FR-033)
- [x] T027 [P] [US2] Write unit tests in `internal/dashboard/pages_test.go` that templates escape markup in process names and arguments (FR-033) and that no page references another origin (SC-009)

### Implementation

- [x] T028 [US2] Export `report.BuildExplainDocument` from `report.WriteExplainJSON` with a test in `internal/report/` that `explain --json` output is unchanged, then implement the inventory and explanation data kinds in `internal/dashboard/data.go` using `report.BuildDocument` and `report.BuildExplainDocument` (research R10; data-model.md `ProcessRef`)
- [x] T029 [US2] Implement `templates/inventory.html`, `templates/process.html` and their handlers in `internal/dashboard/pages.go`, with availability states shown as text (FR-044, FR-047), until T024–T027 pass
- [x] T030 [US2] Write e2e `TestDashboardConcurrentLoads` in `test/e2e/dashboard_test.go` (50 concurrent `/` loads, one collection, each within 10 s); run it and see it fail against a build without the shared cache (for example with the T017 cache bypassed) before relying on it, then make it pass (SC-007; Principle IX)
- [x] T031 Increment A gate: `gofmt -l .`, `go vet ./...` (darwin and `GOOS=linux`), cross builds, `go test -race -count=1 ./...`; record results in `specs/004-secure-dashboard/verification.md` (Increment A section)

---

# Increment B — resources, history and audit pages; doctor; documentation; visual check

## Phase 5: User Story 3 — See host resources and recent history (P2)

### Tests first

- [ ] T032 [P] [US3] Write e2e `TestDashboardStatusMatchesCLI` in `test/e2e/dashboard_test.go` with a recorded-history fixture state dir: `/status` shows the same metrics, states and reasons as `status --json`; the state dir is unchanged (SC-006, SC-008, FR-042)
- [ ] T033 [P] [US3] Write e2e `TestDashboardStatusNoHistory` in `test/e2e/dashboard_test.go`: empty state dir → "no history recorded" and insufficient-history rates; with a configured loopback probe fixture the probe result matches `status` and no other request is made (FR-042, FR-006)

### Implementation

- [ ] T034 [US3] Implement the status data kind (`report.Status` over `monitor.Status`) in `internal/dashboard/data.go` and `templates/status.html` with its handler in `internal/dashboard/pages.go`, until T032–T033 pass

## Phase 6: User Story 4 — See the audit history (P2)

### Tests first

- [ ] T035 [P] [US4] Write a unit test in `internal/audit/` that the dashboard's ledger read never opens or probes the state lock (a held lock does not change the result; no `flock` call through a test seam) (FR-021, FR-046; research R9)
- [ ] T036 [P] [US4] Write e2e `TestDashboardAuditMatchesCLI` in `test/e2e/dashboard_test.go`: plans and records made by the CLI against fixtures; `/audit` matches `audit --json`; a damaged line is reported; an incomplete final line is shown as possibly in progress; pages of 100 newest first; invalid `page` → 400 (data-model.md `AuditPage.Page`, `AuditPage.Size`, `AuditPage.InProgress`; FR-043, FR-046)
- [ ] T037 [P] [US4] Write a test in `internal/report/audit_test.go` that the exported audit document builder produces exactly the data `WriteAudit --json` writes (CLI output unchanged)

### Implementation

- [ ] T038 [US4] Export the audit document builder in `internal/report/audit.go` (no CLI output change) until T037 passes
- [ ] T039 [US4] Add a lock-free ledger view in `internal/audit/view.go` (incomplete tail = in progress, no `LockHeld`) until T035 passes
- [ ] T040 [US4] Implement the audit data kind, `templates/audit.html` and its handler in `internal/dashboard/` (data-model.md `AuditPage.Page`, `AuditPage.Size`, `AuditPage.InProgress`, `AuditPage.Problems`) until T036 passes

## Phase 7: User Story 5 — Use the dashboard remotely through Tailscale (P3)

- [ ] T041 [P] [US5] Write e2e `TestServeAllowHost` in `test/e2e/dashboard_test.go`: with `--allow-host box.example.ts.net`, requests with that Host (and Origin `https://box.example.ts.net`) are accepted after login; other names still 421; invalid `--allow-host` values exit 2 (data-model.md `AllowedHosts.AllowHost`)
- [ ] T042 [US5] Write `docs/dashboard.md`: `serve`, token file, loopback default, `tailscale serve` route with `--allow-host`, direct tailnet bind, refused exposures (Funnel, LAN, wildcard), the CGNAT-range limitation (research R2), why the cookie has no `Secure` flag (research R4); link it from `README.md` (FR-060)

## Phase 8: Polish and cross-cutting (increment B)

- [ ] T043 [P] Write tests for the `doctor` `dashboard` row in `internal/doctor/doctor_test.go` (private state dir usable, default listen allowed; unavailable with reason otherwise; nothing started or written), run them and see them fail, and only then implement the row in `internal/doctor/doctor.go` with wiring in `internal/cli/cli.go` (FR-061; Principle IX)
- [ ] T044 Re-run the AP-5, header, read-only (including the held-lock session of T021, now also loading `/status` and `/audit`) and redaction e2e tests over every route including `/status` and `/audit` in `test/e2e/dashboard_test.go` (SC-001, SC-004, SC-005, SC-009, FR-046)
- [ ] T045 Browser visual check against the built binary: screenshots of login, inventory, explanation, status and audit pages, logged out and logged in, no script errors; record in `specs/004-secure-dashboard/verification.md` (SC-010; research R13)
- [ ] T046 Increment B gate: full local checks as in T031; record in `specs/004-secure-dashboard/verification.md` (Increment B section)

---

# Phase 9: Aggregate whole-feature acceptance (after A and B are merged)

- [ ] T047 On a clean checkout of merged `main`: full CI on the merge commit; the quickstart table on macOS; SC-001…SC-010 together, including SC-007 on a live host with at least 700 processes (run-owned fixtures only) and the browser visual check; record in `specs/004-secure-dashboard/verification.md`. Only then close issue #4.

---

## Dependencies and execution order

- Phase 1 → Phase 2 (tests T004–T011 before implementation T012–T017) → Phase 3 (US1) →
  Phase 4 (US2). No route other than login, logout and static exists before T015/T016 pass.
- Increment B starts from `main` after increment A merges: Phases 5, 6 and 7 are independent
  of each other; Phase 8 after them; Phase 9 after both increments merge.
- Within each story: tests first, seen failing, then implementation.

## Parallel examples

- Phase 2 tests: T004, T005, T006–T008 (one file, so serial among themselves), T009, T010,
  T011 in parallel.
- Phase 3 tests: T018–T021 in parallel (one file; write as separate test functions).
- Increment B: T032/T033, T035/T036/T037 and T041 in parallel.

## Implementation strategy

MVP = increment A (US1 + US2): a secure dashboard with the inventory and explanations. Then
increment B adds the remaining read-only pages, diagnostics and documentation.

## Delivery breakdown (mirrors plan.md)

| Increment | Tasks | Requirements | Base | Independent acceptance | Rollback |
| --- | --- | --- | --- | --- | --- |
| A — envelope, login, inventory, explanation | T001–T031 | FR-001…FR-023, FR-030…FR-033, FR-040, FR-041, FR-044, FR-045, FR-047, FR-050…FR-055; SC-001…SC-005, SC-006/SC-008 (inventory, explanation), SC-007, SC-009 | `main` (≥ `d768e95`, constitution v1.4.0) | AP-5 and bind refusals against the built binary; one-time login; inventory and explanation match the CLI; only the token file written (plus the state directory and lock when absent); no signals | revert; stale token file is useless |
| B — status, audit, doctor, docs, visual check | T032–T046 | FR-042, FR-043, FR-046, FR-060, FR-061; SC-006/SC-008 (status, audit), SC-010; SC-001/SC-004/SC-005/SC-009 over new routes | `main` after A | all pages match the CLI; no lock probe; docs; screenshots | revert; A keeps working |
| Aggregate | T047 | SC-001…SC-010 together | `main` after B | verification.md walk; then close #4 | n/a |
