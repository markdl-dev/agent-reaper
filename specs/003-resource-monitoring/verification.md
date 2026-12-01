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

