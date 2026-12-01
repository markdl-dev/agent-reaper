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
