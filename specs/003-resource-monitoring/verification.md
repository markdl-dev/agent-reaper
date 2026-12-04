# Verification: Host Resource and Growth Monitoring (F03)

## Increment A — host metrics, alert state, history, `status` and `watch` (T001–T030)

Date: 2026-11-29. Base: `main` @ `553edc7` (governance v1.2.0 merged as PR #21).

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output (after formatting four files) |
| `go vet ./...` (native and `GOOS=linux`) | ok |
| `staticcheck ./...` (darwin and `GOOS=linux`) | ok |
| `go test -race -count=1 ./...` | every package ok; `test/e2e` 320.4 s |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |

### Safety evidence

- **Read-only `status` and `doctor`** (e2e `TestStatusReadOnly`):
  - a state directory with recorded history, the home tree and an outside sentinel are
    unchanged (snapshot of mode and SHA-256);
  - no lock file is created;
  - the default state location is not created;
  - a `log-signals` fixture stays alive with an empty log.

  The doctor unit test `TestDoctorMonitorChecks` shows the history directory is never created,
  and a symlinked history directory is reported, not followed.
- **`watch` write scope** (constitution v1.2.0 Principle I exception; `TestWatchWriteScope`):
  - only expired, pattern-matching segments are deleted;
  - `notes.txt`, the audit ledger, plans and an outside file are untouched;
  - a symlinked look-alike segment stops recording, and nothing is written or deleted.

  History unit tests cover more cases:
  - symlinked, hard-linked, wrong-mode and directory segments are refused for append and prune,
    and an outside sentinel reached through a hard link is neither modified nor deleted;
  - pruning never touches the newest segment, segments under 48 h after their day ended, or
    growth segments by size cap;
  - at most 64 unlinks happen per call;
  - an unterminated tail rolls over to a new segment;
  - an in-progress tail is told apart from damage.
- **Static guards** (`test/lint`):
  - deletion appears only in `internal/history/prune.go`;
  - no rename or truncate appears in the monitoring packages;
  - no `net` import exists (the existing guard is unchanged);
  - no notification tool is named in the exec-capable files (H25).

  Self-tests prove each guard fires.
- **Lock protocol**:
  - `TestRecorderLockBusyRecordsNothing` and e2e `TestWatchLockBusy`: a busy lock means "not
    recorded", exit 0, and no history is created;
  - `TestConcurrentRecorders`: 8 concurrent recorders produce no duplicate events, because state
    is re-read under the lock.
- **Unknown, never ok** (SC-004, `TestCollectFaultsAreUnavailableNeverZero`): every broken
  source makes only its own metrics `unavailable`, with a reason and no zero value. A budget
  overrun marks the pending metrics "time budget".
- **Alerts** (SC-005, `internal/alert` tests): hysteresis per rule type, the critical step-down
  rule, cooldown suppression, paired recoveries, per-kind availability events and staleness. An
  oscillating series yields exactly one transition.
- **Derived values** (SC-007): the fill rate is within ±5%; "not filling"; insufficient history;
  future-dated samples are ignored.
- **No network** (`TestNoNetworkByDefault`): 0 connections to a loopback listener; `lsof` shows
  no sockets for a running `watch`.
- **Redaction** (`TestMonitorRedaction`): a planted `ghp_` token in filesystem and state-directory
  paths is absent from text output, JSON output and history.
- **H25** (`TestNoDesktopNotification`): with every metric forced critical, `watch` spawns only
  `iostat` and `vm_stat`.
- **Live render** (SC-001, `TestStatusLiveRender`): 1–3 s on the development host. Every metric
  that `doctor` reports available has a value, and the temporary state directory stays empty.
- **`watch --count 3`** (SC-010, `TestWatchRecordsAndInterrupt`): exactly 3 records, spaced by
  the 10 s interval. An interrupt during the wait or during sampling exits 0 within 1.5 s, with
  no partial line and no surviving process in the group.

### Delivery

- **PR #22:** merged as `9bdd125` (squash, head-commit guard `b5f163d`).
- **Exact-head CI:** run 46611297638, with lint, ubuntu and macos all green.
- **Independent review:** first cycle, 25 passes. Fresh full-scope cycle after merging `main`
  (#23, #24): full completion at pass 4.
- **Convergence decisions:** decision 20 (owner-approved reopen; register DR-012) and decisions 21
  and 22 (delegated spec alignment; register DR-013). All are recorded in the review cycle.
- **Changes made during review, beyond the plan:**
  - bounded recovery of the previous day's history;
  - crash remnants survive rollover;
  - complete record validation (a boundary matrix of 24 rows), with validation before every
    append;
  - FR-018 memory rule: no kernel-pressure component, and a strict compressed-memory comparison;
  - one budget group per filesystem, and no restart of stalled sources;
  - damaged history stops recording.
- **Deferred with rationale (P2):**
  - trigger provenance for recovery events after an absolute-byte trigger (follow-up with F08);
  - the recent-events horizon is limited to the history window (contract clarified).

### Not covered by increment A

- Agent-process view and kernel-zone counter (increment B).
- Growth targets and the OpenClaw probe (increment C).

## Increment B — agent-process view and kernel-zone counter (T031–T042)

Date: 2026-12-02. Verified on branch `003-resource-monitoring-b` (with `main` @ `0159c12` merged
in) before merge; merged in PR #28 (see Delivery).

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output |
| `go vet ./...` | ok |
| `staticcheck ./...` (darwin and `GOOS=linux`) | ok |
| `go test -race -count=1 ./...` | every package ok; `test/e2e` 293.6 s |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |

### Safety and acceptance evidence

- **SC-009** (e2e `TestAgentViewFlags`, macOS): orphaned `files`, `alloc` and `hog` fixtures and a
  live-parent fixture, under a policy that lowers `cleanup.runaway`:
  - each is flagged with the threshold it meets (`open files ≥ 32`, `rss ≥ 64 MiB`,
    `cpu ≥ 50%`);
  - the `agent-reaper plan --runaway <pid>` text appears only for the busy runaway candidate
    (`hog`), with `mode_permits` false and the `report` mode note;
  - the idle `files` and `alloc` orphans are reported as planned in the `orphans` category, with
    no `--runaway` command, matching F02's runaway selection;
  - after `status` and `watch` there is no `plans/` directory and no `audit.jsonl`;
  - every signal log is empty, and every fixture is still alive.
- **SC-008 (agents):** a fixture whose executable path and argv carry a planted secret-shaped
  string never shows it, or its argv, in `status`, `status --json`, `watch`, `watch --json` or
  history.
- **FR-024:** history stores only the recorded agent projection (`TestRecorderAgentProjection`);
  recorded agent values are validated on read (`TestRecordAgentValuesValidated`).
- **FR-015 persistence:** span, gap, PID reuse and absence rules (`persist_test.go`); `Evaluate`
  never modifies the caller's sample.
- **FR-014:** at most `fd_cap` processes are measured, largest memory first; the rest are
  `not measured`, and unreadable counts are `unavailable` (`TestAgentViewFDCap`).
- **H25:** `watch` starts only the trusted read-only helpers. The allowed set now includes
  `zprint` and the agent view's `ps`, `launchctl` and `lsof` (`TestNoDesktopNotification`).
- **Kernel-zone counter** (T039–T041): parser, rate, opt-in alert and the "unverified upstream
  hypothesis — not a diagnosis" label with no restart or reboot advice (`kzone_test.go`,
  `status_test.go`).
- **Built-binary proof** with the project verifier (`verify-agent-reaper`), task-owned fixtures
  and an isolated state directory: `status --json` reports an available agent view in `report`
  mode with harness totals and `files_measured` within the default cap; every runaway suggestion
  is the exact command and no other entry carries one; the text has an `AGENTS` section; `status`
  leaves the state directory unchanged; `watch` reports flagged agents, creates no plans and no
  ledger, and records the agent projection without display-only fields; the five decoy fixtures
  stay alive with no signals. Run evidence is kept locally under `.verify/` (git-ignored).

### Review

Independent full review (review-loop `--final`, Codex gpt-5.6-sol at high reasoning): complete
at pass 8. Passes 1–7 found 17 issues (2 P1, 15 P2), all fixed with regression tests and none
deferred. Changes made during review, beyond the plan:

- history records from increment A, which have no kernel-zone value, stay valid;
- an unreadable kernel-zone counter is `unknown` and counts for host availability; on Linux it
  is shown as `n/a` with its reason and label;
- warned agent subjects are kept, and shown, until readings prove recovery or the process exits;
- persistence requires the same executable, and nothing is carried from stale alert state;
- the `--runaway` suggestion matches F02 selection (idle orphan candidates are planned as
  orphans);
- open-file counts are kept only if the process identity is unchanged after counting, and
  `lsof` output is counted as it streams;
- `ps` and `launchctl` output is capped (32 MiB);
- the view counts recognized harnesses only.

### Delivery

- **PR #28:** merged as `c990c14` (squash, head-commit guard `cd84cbe`). The merged tree is
  identical to the reviewed head.
- **Exact-head CI:** run 46752340265, with lint, ubuntu and macos all green.
- **Independent review:** first cycle complete at pass 8 (head `f02982b`). A fresh full-scope
  cycle on the merge head `cd84cbe`, after a documentation-only commit, completed at pass 1
  with no findings.
- **Merged is not released:** no tag or release was made.

### Not covered by increment B

- Linux: `TestAgentViewFlags` is skipped there, as for the other orphan-candidate fixtures.
- Growth targets and the OpenClaw probe (increment C).

## Increment C — growth targets and the loopback OpenClaw probe (T043–T055)

Date: 2026-12-02. Verified on branch `003-resource-monitoring-c` (from `main` @ `5973942`) before
merge.

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output |
| `go vet ./...` (darwin and `GOOS=linux`) | ok |
| `staticcheck ./...` (darwin and `GOOS=linux`) | ok |
| `go test -race -count=1 ./...` | every package ok; `test/e2e` 342.2 s |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |

### Safety and acceptance evidence

- **SC-006** (e2e `TestGrowthFixture`): a fixture with a 25 h baseline seeded in the history
  format, grown by 6 MiB past a 4 MiB alert size, is reported as `warning` by `status`, with the
  delta within ±1% of the known allocated growth. A symlink to a larger outside tree in the
  fixture is not counted. Growth history holds no path.
- **Walker** (`growth_test.go`): allocated size within ±1%; hard links counted once; symlinked
  root `error`; symlinks and symlinked subdirectories not followed; a directory swapped for a
  symlink mid-walk not followed; other filesystems skipped (stat seam; a real mount point only
  when `AGENT_REAPER_TEST_MOUNT` names one); unreadable subdirectory `denied` with no partial
  size; missing root `absent`; deadline `timeout`; vanishing entries tolerated; only directories
  are opened (a FIFO and an unreadable file in the tree are never opened).
- **FR-032 scheduling** (`growth_sched_test.go`): due by `growth_interval`, never-measured then
  oldest first, one at a time in a goroutine that `Take` never waits for; abandoned at stop; a
  per-target timeout recorded as `timeout`; unrecorded measurements requeued; baselines (newest
  ≥ 24 h, else oldest ≥ 3 h, else insufficient history; a new definition starts fresh); growth
  appended under the lock in the same step as the sample. `TestWatchGrowthConcurrent`: a slow
  target does not delay the second sample beyond the 10 s interval.
- **SC-008 / FR-044** (`TestGrowthRedaction`): a secret-shaped label and subdirectory name and a
  terminal escape never appear in `watch`, `watch --json`, `status`, `status --json`, `doctor`
  or growth history; the escape is shown in its sanitized form.
- **SC-003 / FR-033…FR-036:**
  - policy rejects https, non-loopback hosts (`127.0.0.2`, `0.0.0.0`, hostnames, IPv4-mapped and
    zoned forms, short and octal IPv4), missing or out-of-range ports, userinfo (never echoed),
    queries, fragments, other or percent-encoded paths, and timeouts outside 100 ms–10 s;
    `localhost` becomes `127.0.0.1` without resolution (`monitor_c_test.go`);
  - the client: 2xx `ok`; 500, timeout, refused and redirect `critical` with a fixed reason; no
    redirect followed; at most 4 KiB of body read; no `Authorization`, `Cookie` or proxy header;
    proxy environment ignored; the dial guard refuses non-loopback addresses (`probe_test.go`);
  - e2e `TestProbeFixture` covers each outcome against a loopback fixture server, the output line
    with address and timeout, and history holding only outcome, status, latency and reason (no
    address, body or error text); a secret in the response body never appears;
    `TestProbeInvalidAddressRefused`: exit 4 for `status` and `watch`, no credential echo, 0
    requests; `TestNoNetworkByDefault` still holds without a probe.
- **Network lint:** `TestNoNetworkImports` allows `net` and `net/http` only in
  `internal/monitor/probe.go` and `net/url` and `net/netip` only in `internal/policy/monitor.go`;
  `TestNoNetworkImportsSelfTest` proves every other placement is still rejected.
- **Doctor** (`internal/doctor/monitor_c_test.go`): `monitor-growth` per target (existing
  directory, symlink, not a directory, absent), without printing the path or walking;
  `monitor-probe` configured or not, never contacted (0 connections to a listening fixture).
- **Built-binary proof** with the project verifier (`verify-agent-reaper`), a run-owned growth
  tree, and a loopback HTTP fixture the run started and stopped (19 of 19 checks): `doctor`
  reports both checks without contacting the probe; `status` shows `GATEWAY` (404 critical, then
  200 ok) and `GROWTH` and leaves the state directory unchanged; `watch` records three growth
  records (total and two subdirectories; the symlinked one skipped) in an owner-only `g-`
  segment, with no path and no probe address in history and only the probe projection recorded;
  nothing from the run is left running. Run evidence is kept locally under `.verify/`
  (git-ignored).

### Review

Independent full review (review-loop `--final`, Codex gpt-5.6-sol at high reasoning): complete
at pass 7 (head `6c18eab`). Passes 1–6 raised 19 findings forming 18 distinct issues (4 P1,
14 P2): 16 fixed with regression tests, each shown failing on the earlier code in an isolated
copy; 1 deferred; 1 judged invalid. Changes made during review, beyond the plan:

- a walk blocked on a hung filesystem ends as `timeout` at its deadline, the target is not walked
  again while that walk is still blocked, and a result arriving after the deadline is a timeout;
- redacted labels stay distinct (a definition-hash suffix); subdirectories whose names sanitize
  alike are merged, with their sizes summed; baselines are matched per label, definition and
  subdirectory, in one indexed pass;
- alert state keeps at most 32 subdirectory subjects per target, warnings first; a warned
  subdirectory that vanishes or is not measured stays until recovery is proven, and `status`
  shows it as "not in the latest measurement";
- stale alert state is ignored when choosing growth subjects;
- growth lines are appended with one write and one flush per segment; an oversized sample or
  growth line is refused before anything is written; growth history reports `in_progress`;
- with growth targets, `monitor.retention` must be at least twice `monitor.growth_interval`;
- the probe host must be spelled exactly `127.0.0.1`, `[::1]` or `localhost` (owner-approved);
- a response body that stalls after a 2xx status is `critical` with reason `timeout`;
- the `watch` line counts subdirectory growth alerts.

Deferred (P2): growth already appended stays in history when the following sample append fails;
see DR-017. Invalid: listing every subdirectory in text `status` (the contract shows each total
and its largest growers; JSON lists all).

### Delivery

- **PR #30:** merged as `44fe966` (squash). The merged tree is identical to the reviewed head
  `6c18eab`.
- **Exact-head CI:** run 47120314539, with lint, ubuntu and macos all green.
- **Independent review:** complete at pass 7 (head `6c18eab`), full scope.
- **Merged is not released:** no tag or release was made.

### Not covered by increment C

- A real second filesystem for the walker unless `AGENT_REAPER_TEST_MOUNT` is set.
- A growth delta and its `warning` through the CLI: a baseline must be at least 3 h old, so the
  verifier shows sizes only and `TestGrowthFixture` (a seeded 25 h baseline) proves SC-006.

## Aggregate whole-feature acceptance (T056)

**Superseded.** The walk below was run from a working checkout without a recorded clean-build
provenance, so it does not count as acceptance. A clean rerun on `4c80ef8` failed; after the
fixes in PR #32, T056 passed on a clean checkout of `b6a5119` (both after this section).

Date: 2026-12-03. Base: `main` @ `44fe966` (increments A, B and C merged as PRs #22, #28, #30).
Host: macOS, darwin/arm64.

### Commands and results

| Check | Result |
| --- | --- |
| Full CI on the merge commit `44fe966` (run 47123730310, push) | lint (staticcheck), test (macos-latest), test (ubuntu-latest): all success |
| `gofmt -l .`; `go vet ./...` (darwin and `GOOS=linux`) | no output; ok |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |
| `go test -race -count=1 -v ./...` (quickstart table on macOS) | every package ok, 0 failures; `test/e2e` 355.1 s; skipped: `TestGrowthOtherDeviceReal` (no `AGENT_REAPER_TEST_MOUNT`) and the lock-holder helper process |
| Read-only live `status`, default policy, empty state directory | exit 0 in 1.2 s; the state directory stayed empty |
| `watch --interval 10s --count 2`, temporary state directory | exit 0; 2 sample lines; 2 records in one owner-only segment |

`staticcheck` is not installed locally; the CI lint job runs it on the merge commit. The live
commands ran through the project verifier (`verify-agent-reaper`) on the built merge commit, with
an isolated HOME, a run-owned state directory and only run-owned fixtures. Evidence is kept
locally under `.verify/` (git-ignored).

### Success-criteria walk

| Criterion | Evidence | Result |
| --- | --- | --- |
| SC-001 render within 5 s on a host with at least 700 processes; every available metric has a value | Live: 724 processes (60 run-owned `sleep` processes added to reach the threshold, then stopped by recorded pid), default policy, no growth or probe: `status --json` 1.2 s and `status` 1.2 s, exit 0; `doctor` reports all host metrics readable and all 32 metric values are `ok`. e2e `TestStatusLiveRender` | met |
| SC-002 `status`/`doctor` write nothing and signal nothing; `watch` changes only history | e2e `TestStatusReadOnly`, `TestWatchRecordsAndInterrupt`; live: state listings identical around `status` (an empty and a configured run); the probe fixture alive with no signals | met |
| SC-003 no network by default; invalid probe addresses refused; no redirect | e2e `TestNoNetworkByDefault`, `TestProbeFixture`, `TestProbeInvalidAddressRefused`; lint `TestNoNetworkImports`; `internal/policy` address tests. Live: `doctor` reports the probe without contacting it; `127.0.0.2` and credentialed addresses exit 4 without echoing the password and with 0 requests | met |
| SC-004 missing, denied or unparsable source is `unavailable`, never `ok` | `internal/monitor` `TestCollectFaultsAreUnavailableNeverZero`, `TestKernelZoneUnavailableCountsForAvailability`, `TestLoadHistoryRefusedIsUnavailable` | met |
| SC-005 hysteresis, suppression, rise never suppressed | `internal/alert` `TestLowerIsWorseHysteresis`, `TestCooldownSuppressionAndRise`, `TestCooldownExpiresAllowsReport` and the table tests | met |
| SC-006 growth delta ±1%; symlinked and other-filesystem content excluded | e2e `TestGrowthFixture`; `internal/monitor` walker tests (other filesystem via the stat seam). Live: a 5 MiB tree with a symlink to 16 MiB outside measures 5 MiB; subdirectories `a` and `b`, not the link | met |
| SC-007 fill rate ±5% and time-to-full tier | `internal/monitor` `TestFillRateAndTimeToFull`, `TestFillRateRequiresSameDevice` | met |
| SC-008 no planted secret in output or history | e2e `TestMonitorRedaction`, `TestAgentViewFlags`, `TestGrowthRedaction`, the `TestProbeFixture` body check. Live: no path or probe address in history | met |
| SC-009 runaway flags with the right threshold; suggestion only for candidates; 0 plans, records, signals | e2e `TestAgentViewFlags`. Live: the `hog` fixture flagged `rss` and `high_cpu`, `runaway_candidate`, suggestion `agent-reaper plan --runaway <pid>`, `mode_permits` false | met |
| SC-010 `watch --count 3` records 3; interrupt leaves no partial record or child | e2e `TestWatchRecordsAndInterrupt`; live `watch --count 2` recorded 2 | met |

### Delivery

| Increment | PR | Merge commit | Review | CI on exact head |
| --- | --- | --- | --- | --- |
| A — host metrics, alerts, history, `status`/`watch` | #22 | `9bdd125` | independent final review loop, full completion | run 46611297638 |
| B — agent view, kernel zone | #28 | `c990c14` | independent final review loop, full completion (pass 8; fresh cycle pass 1) | run 46752340265 |
| C — growth, probe | #30 | `44fe966` | independent final review loop, full completion (pass 7) | run 47120314539 |
| Aggregate acceptance (T056) | #31 | `4c80ef8` | independent final review loop | run on the PR head |

### Clean rerun on `4c80ef8` (2026-12-04)

Source: a new detached worktree of `main` @ `4c80ef8` (`origin/main`), with
`git status --porcelain --ignored` empty before the build, after it and after the tests. Go
1.25.7, `GOTOOLCHAIN=local`.

| Check | Result |
| --- | --- |
| `gofmt -l .`; `go vet ./...` (darwin and `GOOS=linux`); cross builds | no output; ok; ok |
| `go test -race -count=1 ./...` | exit 1 after 602 s: 598 passed, 2 skipped, 2 failed |

- `internal/cli` `TestDoctorStateDirFlag` hit the 10-minute package timeout. `doctor` was
  blocked in `open(2)` of the real home's `Library/Application Support/com.apple.TCC` (its
  privacy-permission check) for over 9 minutes. The check had no time limit, and the unit test
  used the real home directory.
- `test/e2e` `TestPlanRunawayRequiresSelection` failed once under the full concurrent run
  ("plan must contain only the fixture: []") and passed 3 of 3 times alone.

The live verifier pass and the SC walk were not run.

Diagnosis and fixes (follow-up PR):

- Privacy check: DR-018. The open now runs in a child process with a 5 s limit that ends
  itself at the limit; `doctor` waits at most 1 s longer, with no goroutine or blocked thread,
  and the row reports access unknown on timeout. The `internal/cli` tests run
  with a private `HOME`.
- Runaway-plan failure: a test-fixture defect, not product behaviour. The `hog` and `alloc`
  fixtures wrote one byte per page once and never touched their memory again. During a full
  race run on this 16 GiB host, macOS reclaimed it: a `--rss-mib=160` hog sampled every second
  fell from 165 MiB to 3 MiB resident within 10 s of the load starting and stayed there (299 of
  309 samples under 64 MiB). A fixture under its runaway threshold is then correctly not
  planned or flagged. The same load also failed `TestAgentViewFlags` ("pid … not in the agent
  view") in 3 of 3 runs with the old fixture. The fixtures now fill their memory with random
  bytes and touch every page every 200 ms. Under the same load the hog stayed at or above
  163 MiB and `alloc` at or above 99 MiB, with `alloc` at most 0.2% CPU (still idle). The
  runaway-plan failure message now includes the exclusion reasons.

### Clean aggregate acceptance on `b6a5119` (2026-12-04)

Source: a new detached worktree of `main` @ `b6a5119` (PR #32 merged; tree identical to its
reviewed head `3f193f5`). `git status --porcelain --ignored` was empty before the build and
after the tests. Go 1.25.7, `GOTOOLCHAIN=local`. Host: macOS 26.5, darwin/arm64.

| Check | Result |
| --- | --- |
| CI on the PR #32 head `3f193f5` (run 47283052584) and on the merge commit `b6a5119` (run 47285333090, push) | lint (staticcheck), test (macos-latest), test (ubuntu-latest): all success |
| `gofmt -l .`; `go vet ./...` (darwin and `GOOS=linux`); cross builds darwin/arm64, darwin/amd64, linux/amd64 | no output; ok; ok |
| `go test -race -count=1 ./...` | exit 0 in 352 s: 633 passed, 0 failed; skipped `TestGrowthOtherDeviceReal` (no `AGENT_REAPER_TEST_MOUNT`) and the lock-holder helper process; no test process left |
| Live verifier run (`verify-agent-reaper` from the same checkout, isolated HOME, run-owned state and fixtures) | `launch` reports the checkout clean and merged; every step exited as expected; cleanup stopped all five fixtures, evidence kept |
| `watch --interval 10s --count 2`, default policy, a new empty temporary state directory (separate verifier run) | exit 0; 2 sample lines; exactly 2 records in one owner-only segment (`-rw-------`); no plan or audit file |

`staticcheck` is not installed locally; CI runs it.

Success-criteria walk:

| Criterion | Evidence | Result |
| --- | --- | --- |
| SC-001 | 730 processes (205 run-owned `sleep` processes added to reach the threshold, then stopped by recorded pid; none left), policy with only `version = 1`, empty state directory: `status` 1.21 s, `status --json` 1.21 s, `doctor` 1.50 s, all exit 0; the state directory listing is unchanged; 32 values `ok`, 4 `insufficient_history` (rates that need recorded history). e2e `TestStatusLiveRender` | met |
| SC-002 | e2e `TestStatusReadOnly`, `TestWatchRecordsAndInterrupt`. Live: state listings identical around `status` (empty, default and configured runs) and `doctor`; every fixture alive with `signals: none` | met |
| SC-003 | e2e `TestNoNetworkByDefault`, `TestProbeFixture`, `TestProbeInvalidAddressRefused`; lint `TestNoNetworkImports`. Live: `doctor` shows the probe as not contacted (0 requests); `127.0.0.2` and a credentialed address exit 4 with no request and no echoed password; requests carry no `Authorization` or `Cookie` header | met |
| SC-004 | `TestCollectFaultsAreUnavailableNeverZero`, `TestKernelZoneUnavailableCountsForAvailability`, `TestLoadHistoryRefusedIsUnavailable` | met |
| SC-005 | `TestLowerIsWorseHysteresis`, `TestCooldownSuppressionAndRise`, `TestCooldownExpiresAllowsReport` | met |
| SC-006 | e2e `TestGrowthFixture`, `TestWatchGrowthConcurrent`. Live: a 5 MiB tree with a symlink to 16 MiB outside measures 5 MiB, subdirectories `a` and `b` only, delta `insufficient_history` | met |
| SC-007 | `TestFillRateAndTimeToFull`, `TestFillRateRequiresSameDevice` | met |
| SC-008 | e2e `TestMonitorRedaction`, `TestAgentViewFlags`, `TestGrowthRedaction`, `TestProbeFixture`. Live: no run path or probe address in the state directory; the planted password in no output or history | met |
| SC-009 | e2e `TestAgentViewFlags`, `TestPlanRunawayRequiresSelection`. Live: `hog` flagged `rss` and `high_cpu`, `runaway_candidate`, suggestion `agent-reaper plan --runaway <pid>`, `mode_permits` false, with the report-mode note in text | met |
| SC-010 | e2e `TestWatchRecordsAndInterrupt`. Live: `watch --count 3` exit 0, 3 sample lines, 3 sample records and the growth records in owner-only segments | met |

All of SC-001…SC-010 are met together on `b6a5119`. Evidence is kept locally (raw test
JSON, provenance, command outputs); it is not committed.

| Fix | PR | Merge commit | Review | CI on exact head |
| --- | --- | --- | --- | --- |
| Bounded privacy check, resident test fixtures | #32 | `b6a5119` | independent final review loop, full completion (two cycles, no findings) | run 47283052584 |

Issue #3 closes after the PR that records this acceptance merges.

