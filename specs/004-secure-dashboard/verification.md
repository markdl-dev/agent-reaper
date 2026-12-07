# Verification: Secure Read-Only Dashboard (F04)

## Increment A — `serve`, the security envelope, inventory and explanation pages (T001–T031)

Date: 2026-12-05. Base: `main` @ `e35ec93` (constitution v1.4.0 merged as PR #34; DR-019
post-merge record as PR #35).

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output |
| `go vet ./...` (native and `GOOS=linux`) | ok |
| `staticcheck ./...` (v0.7.0, the version CI runs) | ok |
| `go test -race -count=1 ./...` | every package ok; `test/e2e` 374.7 s |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |

### Test-first evidence (Principle IX)

Each control's tests were written and run against compiling stubs before the
implementation, and seen failing:

- T004–T011 (listen validation, allowed hosts, token file, nonces, sessions, limiter,
  middleware, request limits, shared cache): every group failed against stubs. Two checks
  passed against the stubs by construction ("a loopback address never consults the interface
  list"; "collection errors are not cached"). They guard against mistakes in a real
  implementation.
- T003: a planted `http.Client` in a dashboard file made `TestDashboardHasNoOutboundClient`
  (and `TestNoNetworkImports`) fail; the self-test covers a planted client inside an
  allowed file and a renamed `net` import.
- T018–T021, T024–T026: every e2e test failed before `serve` existed (unknown flag, exit 2);
  T019–T021 then failed only on the missing inventory page until T029.
- T027: escaping and unavailable-state tests failed before the pages existed.
- T028: `TestBuildExplainDocumentMatchesExplainJSON` failed against a stub builder.
- T030: with the shared cache bypassed, `TestDashboardConcurrentLoads` failed (50 loads saw
  50 different collections); with the cache, one collection.

### Safety evidence

- **Listen rules** (FR-002…FR-004, SC-002): `TestParseListen` (32 cases with an injected
  interface list) and e2e `TestServeRefusesListenAddresses`: wildcard v4/v6, LAN, link-local,
  public, documentation and multicast addresses, host names and an unassigned tailnet-range
  address exit 5; malformed values exit 2; nothing is written and nothing listens. A tailnet
  address is accepted only when assigned locally; an interface-lookup failure refuses every
  non-loopback address.
- **Token file** (FR-007, FR-055; constitution v1.4.0 §I): unit tests cover 32 random bytes,
  mode 0600, atomic replacement through `dashboard-token.tmp` under the state lock, refusal
  of a symlink, hard link, directory, FIFO, wrong mode or foreign owner at either name (target
  and linked files untouched), refusal of a non-private or symlinked state directory, removal
  of a valid leftover temporary, no temporary left after a flush failure (previous token
  intact), and `state.ErrBusy` after the bounded retry with nothing written. The e2e test
  shows a held lock exits 6 after at least 2 s with no token or temporary written and the
  holder's lock untouched; an interrupt during that wait exits 0 at once with nothing written
  (`TestWriteTokenFileCancelledWhileWaiting`). A random-source failure during login leaves
  the token usable (`TestLoginRandomFailureKeepsToken`).
- **Token use and sessions** (FR-008…FR-014, SC-003): digest only in memory; own value only;
  single use; 10-minute expiry; failed attempts do not consume; 64 nonces; 16 sessions;
  30-minute idle and 12-hour total expiry; logout; `subtle.ConstantTimeCompare` through
  `equalSecret` (AST check). E2e `TestServeTokenOnce`: the token is never printed, the file
  is 0600, the session cookie is `HttpOnly; SameSite=Strict` without `Domain` or `Max-Age`,
  reuse fails, a restart replaces the token and the old one fails, logout ends the session.
  `TestSessionBoundToSecretPrefix` (DR-021): the cookie path is the session's secret prefix;
  the cookie replayed at `/`, another session's prefix, a forged or short prefix gets 401;
  logout on another prefix is refused; logout clears the scoped cookie. AP-5 adds the cookie
  replayed outside its prefix (401).
- **AP-5** (SC-001): e2e `TestServeAP5` against the built binary: no or forged session 401;
  foreign or rebinding Host 421 (with or without a session); cross-origin login and logout
  403; missing or wrong CSRF 403. No refused body carries host data, the token or a session
  cookie, and the refused logouts leave the session intact.
- **Request checks and headers** (FR-015…FR-019, FR-051, FR-052): `guard_test.go` covers
  the order Host → method → Origin/CSRF → session, 405 and no state change on GET, the
  security headers on every response including refusals, and the login and session cookie
  attributes. `TestRequestLimitsOverTheWire` sends raw requests: a 17 KiB header, or many small
  ones adding up past 16 KiB, gets 431 with the security headers; a head padded with 20 KiB
  of whitespace (small when parsed) is served; a 70 KiB head gets the Go standard library's
  own 431 without the dashboard's headers (the documented exception, DR-020); an absolute-form or
  `OPTIONS *` target 400; a 5 KiB body 413 whether declared, chunked, `text/plain` or on a
  GET; and `Host: 127.0.0.1:0` 421 (allowed hosts follow the bound port). On port 80 the
  port-less `Host` and `Origin` browsers send are accepted (`TestAllowedHosts`).
- **Read-only** (FR-020…FR-023, SC-004): e2e `TestServeReadOnly`: after start, the test holds
  the state lock for the whole session; login, the inventory, an explanation and logout all
  succeed while it is held. The state directory gains only `dashboard-token` and `lock`; HOME
  and an outside sentinel are unchanged; a `log-signals` fixture is alive with an empty log;
  interrupt exits 0 and the token file remains. With the default location, only the state
  directory (and missing parents), its lock and the token file appear under HOME. No outbound
  client exists in the dashboard (lint, T003).
- **Redaction** (FR-030…FR-033, SC-005): e2e `TestDashboardRedaction`: planted secrets in
  argv, a credential URL, the executable path and an environment value, and the login token,
  are absent from every page body, response header and the server's output. 4xx bodies and
  stderr do not echo a request marker sent in the path, query, header, Host, Origin and form.
  `TestPagesEscapeProcessData` shows markup in process names, arguments, evidence and policy
  text is escaped. `TestServeRedactsTokenPath`: a credential-shaped segment and a control
  character in the state directory are not printed with the token-file path.
- **Same data as the CLI** (FR-040, FR-041, FR-044, FR-045, SC-006, SC-008): e2e
  `TestDashboardInventoryMatchesScan` (orphan, multiplexer and secret-argv fixtures: verdict,
  harness, role, protection, user, reason, evidence codes and lineage equal `scan --json`;
  the collection time is shown). `TestDashboardExplain` (verdict, harness, reason, evidence,
  protection, environment-name count and ancestry equal `explain --json`; unknown, malformed,
  changed-identity and `..` references give 404; a gone process gives 404 saying it is gone).
  `TestPagesShowUnavailableStates` shows unknown RSS/CPU and unavailable sampling as such;
  `TestProcessPageUnreadableDetails` shows unreadable details as unavailable with the
  reason, never as an empty environment; `TestInventoryCollectionError` shows a failed
  collection as unavailable (503, redacted reason, attempt time). Only rows of the inventory
  document can be opened: a process hidden by the default view gives 404
  (`TestProcessPageOnlyForVisibleRows`).
- **Shared, bounded collections** (FR-053, FR-054, SC-007): `TestCacheSingleFlight` (50
  concurrent requests, one collection, at most one running; reuse within 5 s), errors not
  cached, and a cancelled request does not cancel the shared collection, which its own
  20-second limit ends. E2e `TestDashboardConcurrentLoads`: 50 concurrent loads, all 200
  within 10 s, one collection. The live-host run with at least 700 processes is part of the
  aggregate acceptance (T047).

### Post-merge check (PR #36)

- Merged as `bcf8c48` (squash) from the reviewed head `9a25206`; the merged tree equals that
  head. PR CI on `9a25206` passed (lint, test on macOS and Ubuntu).
- Post-merge CI on `bcf8c48`: the first attempt failed one Ubuntu job in an F03 test,
  `TestGrowthViewScalesWithSubdirectories` (`internal/monitor`), whose 3-second wall-clock
  limit was exceeded (3.16 s under `-race`); PR #36 does not touch that code. A rerun of the
  failed job passed. Known gap: that timing check can fail on a slow runner.
- Documents checked: `README.md` (dashboard section added in the PR, accurate);
  this feature's spec, plan, research, data model, contract, quickstart and tasks (accurate,
  T001–T031 checked); `docs/spec-kit-feature-roadmap.md` (F04 status said "planned":
  corrected); `docs/decisions/decision-register.md` (DR-019, DR-020, DR-021 said "review
  pending": corrected); the verification skill (did not cover `serve`: maintained, below).
- Verification skill (DR-015): `/maintain-verification-skill` ran on this branch. The four
  existing features were driven live (scan/explain, doctor, status/watch, plan/guard/apply/
  audit) with no drift. Added `features/dashboard.md` and helper commands `serve-start`,
  `dash` and `serve-stop` (`cli` refuses `serve`; `cleanup` stops a running server). Live
  pass: start on `127.0.0.1:0`, login 303 to `/s/<prefix>/` with the scoped cookie,
  inventory rows equal `scan --json` for three fixtures, explanation 200, eight AP-5 probes
  (missing and wrong CSRF included) as required, logout then 401, SIGINT exit 0, state diff only `dashboard-token` and `lock`,
  token absent from evidence, fixtures unsignalled. Two helper bugs found during the pass
  were fixed and re-driven (a start that read stale files, and errexit on a not-yet-written
  log). Increment B extends the entry with the status and audit pages.
- Remaining gaps: increment B (T032–T046), the aggregate acceptance (T047), and the F03
  timing check above.

### Not covered by increment A

Status and audit pages, the doctor row, `docs/dashboard.md` (Tailscale route), the browser
visual check (increment B), and the aggregate acceptance (T047).

## Increment B — status and audit pages, doctor row, documentation, visual check (T032–T046)

Date: 2026-12-06. Base: `main` @ `9123243` (increment A merged as PR #36, `bcf8c48`; its
post-merge check and verifier coverage as PR #37, `9123243`).

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output |
| `go vet ./...` (native and `GOOS=linux`) | ok |
| `staticcheck ./...` (v0.7.0; darwin and `GOOS=linux`) | ok |
| `go test -race -count=1 ./...` | every package ok; `test/e2e` 405.3 s |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |

### Test-first evidence (Principle IX)

- T037 `TestBuildAuditDocMatchesWriteAudit` and T035 `TestViewWithoutLock` failed against stub
  builders before `report.BuildAuditDoc` and `audit.ViewWithoutLock` existed.
- T032, T033 and T036 failed (status and audit pages 404) before the pages existed. T041
  `TestServeAllowHost` passed from the start: increment A implemented `--allow-host`; the test
  now guards it.
- T043 `TestDoctorDashboardRow` failed (no row) before the row existed.
- The new lint `TestDashboardNeverProbesTheStateLock` caught a planted `LockHeld` probe and a
  planted `Lock` call in a dashboard file.

### Safety and equivalence evidence

- **Status page** (FR-042, SC-006, SC-008): e2e `TestDashboardStatusMatchesCLI` with a
  recorded-history state directory: the history availability and record count equal
  `status --json`; every non-agent alert subject of `status --json` is on the page and unknown
  states read the same; the collection time is shown; the state directory is unchanged except
  `dashboard-token`. The page also embeds the CLI's own `status` text report.
  `TestDashboardStatusNoHistory`: an empty state directory shows "no history recorded" and
  "insufficient history"; a configured loopback probe fixture gives the same outcome as
  `status --json` (ok, 200), its body is not shown, and it received one request per status
  collection.
- **Audit page** (FR-043, FR-046): e2e `TestDashboardAuditMatchesCLI`: records equal
  `audit --json` newest first; invalid page numbers (`0`, `-1`, `x`, `1.5`, 20 digits) give
  400; an incomplete final line is shown as possibly in progress, not damage; a complete
  invalid line is reported as damage, as `audit --json` reports it. Anchor problems that stay
  unchanged across the lock-free re-reads are listed as unconfirmed with a pointer to the
  locked `audit` (DR-022; `TestViewWithoutLockStableTransientUnconfirmed`,
  `TestAuditUnconfirmedTransientState`). `TestAuditPaging`: 100
  records per page newest first, a page past the end is empty, a repeated or empty `page` is
  400. The ledger is read with `audit.ViewWithoutLock`, which takes no lock probe (unit test
  with the lock held, AST check, and the dashboard-wide lint).
- **Doctor row** (FR-061): `TestDoctorDashboardRow`: available for a private or not-yet-created
  default state directory, with the default listen address; unavailable for a missing explicit
  directory, a mode-0755 or symlinked directory, and a symlinked `dashboard-token` or
  `dashboard-token.tmp`; nothing written.
- **Over every route** (T044; SC-001, SC-004, SC-005, SC-009): AP-5 adds `/status` and `/audit`
  without a session (401, no host data) and with a foreign Host (421), and checks the security
  headers on responses of every route, refused or not. The held-lock read-only session now also
  loads `/status` and `/audit` while the test holds the state lock. Redaction covers the status,
  audit and audit-400 responses.
- **Remote route** (T041, FR-060): `--allow-host box.example.ts.net` accepts that Host with
  Origin `https://box.example.ts.net` (login and pages); other names and a non-listen port get
  421; an `http://` Origin for that name is cross-origin (403); invalid names exit 2.
  `docs/dashboard.md` documents the `tailscale serve` route, the direct tailnet bind, refused
  exposures (Funnel, LAN, wildcard), the CGNAT-range limitation and the cookie's missing
  `Secure` flag.

### Browser visual check (T045, SC-010)

Run-owned server from this checkout (verifier run `20261205T184725Z-45873`), the installed
Chrome in headless mode with a throwaway profile under `.verify/scratch` (git-ignored). The
login page and the 401 page were captured from the live loopback URL; the inventory,
explanation, status and audit pages were fetched with the session over loopback and rendered
with the served stylesheet, at 1280 px (and the inventory at 390 px). All seven pages render
readably and correctly: navigation, the logout button, verdict and state colours, tables,
the history summary and the audit table; wide tables scroll inside their container on narrow
screens. Chrome logged no console or content-security-policy messages; the pages have no
script. Screenshots stay local (they show this host's processes) and are not committed.

### Not covered by increment B

The aggregate acceptance (T047): full CI on the merge commit, the quickstart table on macOS,
SC-001…SC-010 together and SC-007 on a live host with at least 700 processes.

### Post-merge check (PR #38)

- PR #38 squash-merged on 2026-12-07 as `ba5a072` with the exact-head guard `c392dbf`; the
  merged tree equals the reviewed head (`git diff c392dbf ba5a072` is empty). PR CI on
  `c392dbf` passed (lint, test on macOS and Ubuntu). Independent full review: 13 passes; pass
  12 stopped on a convergence conflict resolved by DR-022; pass 13 on the final head was clean.
- Documents checked: `README.md` (dashboard link, accurate); this feature's spec, plan,
  research, data model, contract, quickstart and tasks (accurate; data model, research and
  this file updated in the PR for DR-022; T032–T046 checked); `docs/dashboard.md` (accurate);
  `docs/spec-kit-feature-roadmap.md` (increment B said "in review": corrected);
  `docs/decisions/decision-register.md` (DR-022 said "implementing": corrected).
- Verification skill (DR-015): `/maintain-verification-skill` for the new pages. The map and
  helper covered only inventory and explanation: added `dash get status` (alert rows reduced
  to host-wide subjects and this run's fixtures, full report withheld) and
  `dash get audit [page]`, the status and audit sub-features, the doctor `dashboard` row and
  gotchas. Live pass (verifier run `20261207T113203Z-7417`, merged `main` plus these docs):
  doctor `dashboard` available; login 303 with the scoped cookie; inventory 200; status 200
  with no history recorded and no host agent subject in evidence; audit page equal to
  `audit` for a plan-created record; `page=0` 400; eight AP-5 probes as required; logout then
  401; SIGINT exit 0; fixtures unsignalled; no session id, prefix or token in evidence.
- Product note (not fixed here): the audit page says "1 records" for a single record.
- Remaining gaps: the aggregate acceptance (T047) and the F03 timing check noted above.


## Aggregate whole-feature acceptance (T047)

Date: 2026-12-07. Base: a clean checkout of `main` @ `b95f4dc` (increment A as PR #36,
increment B as PR #38, post-merge checks as PRs #37 and #39; `git status` empty; the verifier
build reports `b95f4dc` without `-dirty`). Host: macOS, darwin/arm64.

### Commands and results

| Check | Result |
| --- | --- |
| Full CI on the merge commits (push): `ba5a072` run 47809339639, `b95f4dc` run 47818064840 | lint (staticcheck), test (macos-latest), test (ubuntu-latest): all success |
| `gofmt -l .`; `go vet ./...` (darwin and `GOOS=linux`) | no output; ok |
| `staticcheck ./...` v0.7.0 (darwin and `GOOS=linux`) | ok |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |
| `go test -race -count=1 ./...` (the quickstart table on macOS) | every package ok; `test/e2e` 411.7 s |

The live checks ran through the project verifier (`verify-agent-reaper`) on the built merge
commit with an isolated HOME, a run-owned state directory and only run-owned fixtures
(verifier run `20261207T123710Z-40979`). Evidence and screenshots are kept locally under
`.verify/` (git-ignored); the screenshots show this host's processes and are not committed.

### Success-criteria walk

| Criterion | Evidence | Result |
| --- | --- | --- |
| SC-001 AP-5 against the built binary; refused bodies carry no host data | e2e `TestServeAP5` (every route, T044) on `b95f4dc`; verifier `dash probe`: eight probes as required (run `20261207T113203Z-7417`, same product code) | met |
| SC-002 disallowed listen values refused before listening | `TestParseListen`, e2e `TestServeRefusesListenAddresses` | met |
| SC-003 the token works exactly once | e2e `TestServeTokenOnce`, `TestLoginRandomFailureKeepsToken` | met |
| SC-004 no signals; only the token file (and new directory and lock) written; no temporary left | e2e `TestServeReadOnly` (with the state lock held, every route), lint `TestDashboardNeverProbesTheStateLock`; live: fixtures `signals: none` | met |
| SC-005 no planted secret and no token in any page, header, log or output | e2e `TestDashboardRedaction`, `TestServeRedactsTokenPath`; no token, session id or prefix in verifier evidence | met |
| SC-006 pages show what `scan`, `explain`, `status` and `audit` show | e2e `TestDashboardInventoryMatchesScan`, `TestDashboardExplain`, `TestDashboardStatusMatchesCLI`, `TestDashboardAuditMatchesCLI`; live audit page equal to `audit` | met |
| SC-007 50 concurrent loads, at most one collection per kind, each page within 10 s on a host with at least 700 processes | Live: 720 processes (191 run-owned `sleep` processes added, then stopped by recorded pid and start time; 0 left). e2e `TestDashboardConcurrentLoads` passed (50 loads, one collection, 1.6 s). Verifier page loads at 724 processes: inventory 1.24 s, explanation 0.28 s, status 1.28 s, audit 0.07 s. `TestCacheSingleFlight` for every kind | met |
| SC-008 collection time on every page; unavailable and unknown never shown as healthy | `TestPagesShowUnavailableStates`, e2e `TestDashboardStatusNoHistory`, `TestAuditUnconfirmedTransientState`; live status page shows `fs.ttf` unknown (insufficient history) | met |
| SC-009 security headers on every response; no other-origin reference | `TestGuardHeadersEverywhere`, e2e header checks over every route (T044) | met |
| SC-010 browser visual check, logged out and in | Installed Chrome, headless, throwaway profile: login, 401, inventory, explanation, status and audit at 1280 px and inventory narrow, from the live loopback server of the run above. All readable and correctly rendered; no console or content-security-policy messages; no script. At 390 px the capture is cropped (desktop Chrome lays out at its minimum window width); at 520 px text wraps and the wide table scrolls inside its container | met |

### Result

T047 passed: all increments are merged, CI is green on the merge commits, and SC-001…SC-010
hold together on merged `main`. Issue #4 can close.

Known gaps, recorded and not blocking: the audit page says "1 records" for one record; the
F03 timing check noted above can fail on a slow runner.
