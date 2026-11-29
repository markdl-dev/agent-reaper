# Verification: Process Cleanup (F02)

Each increment is recorded separately. The aggregate whole-feature acceptance check
(T066) is recorded last.

## Increment A — read-only plans, ledger and audit (T001–T032)

Date: 2026-11-29. Host: macOS 26 (Darwin 25.5.0, arm64), Go 1.25 (`GOTOOLCHAIN=local`).

### Commands and results

| Check | Command | Result |
| --- | --- | --- |
| Format | `gofmt -l .` | no output |
| Vet | `go vet ./...` | ok |
| Static analysis | `staticcheck ./...` (v0.7.0) | ok |
| Tests | `go test -race -count=1 ./...` | all packages ok; `test/e2e` 111 s |
| Cross builds | `GOOS/GOARCH ∈ {darwin/arm64, darwin/amd64, linux/amd64}`, `CGO_ENABLED=0 go build` plus `go vet` | ok |

### Safety evidence

- **No signalling code path**:
  - `test/lint` `TestNoSignallingOutsideAllowedFiles` passes with an empty allow-list.
  - It catches an injected `syscall.Kill` (verified by temporarily adding one to
    `internal/report/report.go`, then restoring the file).
  - The built binary answers `agent-reaper apply` with `unknown command "apply"`.
- **No network, exec or foreign locks**:
  - `TestNoNetworkImports` and `TestExecOnlyThroughTrustedHelpers` pass; `os/exec` is
    used only in the trusted helper runner, plus `exec.LookPath` in doctor.
  - `TestFileLockingOnlyInStatePackage` passes.
  - `TestLockRefusesSymlink` shows a symlinked lock file is refused.
- **AP-2 preview** (`TestPlanOnlyOrphansDecoysExcluded`):
  - Only the fixture orphan is planned.
  - Four decoys (live-parent worker, terminal-less harness daemon, argv text "claude mcp",
    tmux) are excluded with reasons.
  - Every fixture signal log is empty and every fixture stays alive.
  - HOME is unchanged; the state dir gains only `plans/<id>.json`, `audit.jsonl` and `lock`,
    all 0600 or 0700.
- **SC-009** (`TestPlanDefaultPolicyReportOnly`): the default policy saves no plan and sends
  no signal; an `off` category is explained as off when named; an invalid mode gives exit 4.
- **SC-008** (`TestAuditIntegrityAndRedaction`): planted secrets in argv and environment are
  absent from plan files, ledger, plan, show and audit output (text and JSON).
- **Ledger integrity** (`internal/audit` `TestVerifyDetectsDamage`; e2e):
  - Malformed, unknown-field, deleted, duplicated, reordered, edited and truncated records
    are all detected.
  - On a damaged ledger, `audit` and `plan` exit 7.
  - A deleted ledger makes earlier plans `invalid`.
- **Durability** (`TestCreateLedgerFailureNoPreview`, `TestWriteFileAtomicSyncFailure`,
  `TestAppendFlushFailureIsError`): a flush failure stops the command and no preview is
  returned.
  - Documented residual: a record whose write succeeded but whose flush failed may remain.
    This is fail-safe: it can only make a plan pending (apply still needs the digest and
    revalidation) or consumed. It never moves a plan from consumed back to pending.
- **Lock**: `TestLockExclusiveAndRelease` and `TestLockReleasedWhenHolderDies` (the kernel
  releases the lock when its holder process dies; it is never broken by inference);
  `TestCreateRefusesWhenLocked` returns exit 6.
- **Runaway** (`TestPlanRunawayRequiresSelection` plus unit tests): a busy 160 MiB `hog`
  fixture is listed as a runaway candidate and planned only with `--runaway`.
  - Every e2e `plan` call passes `--only <fixture pids>`. When one test omitted it, a real
    host orphan appeared in the preview. Nothing was signalled, because this increment has no
    apply path, and the test was fixed.

### SC-010 (plan half)

A read-only `plan --json` ran on the development host:

- 725 processes, default policy (all categories `report`), temporary `--state-dir`.
- Exit 0 after 30.5 s, within the limit of stability window 30 s + 5 s.
- `plan: null` (no plan saved), 1 report-only candidate, 36 excluded.
- The state dir contained only `lock` and an empty `plans/`. Nothing was signalled.

### Not covered by increment A

FR-020, FR-021, FR-024…FR-034, FR-045, FR-047 and SC-002…SC-007 depend on the apply and
escalation paths. They are delivered and verified in increments B and C.

## Increment B — revalidated graceful apply (T033–T059)

Date: 2026-11-29. Host: macOS 26 (Darwin 25.5.0, arm64), Go 1.25. Base: `main` @ `eaf9bed`
(increment A merged as PR #16).

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output |
| `go vet ./...` (native and all three cross targets) | ok |
| `staticcheck ./...` (v0.7.0) | ok |
| `go test -race -count=1 ./...` | all 15 packages ok (`internal/execute` 19.7 s, `test/e2e` 224.8 s) |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 (`CGO_ENABLED=0`) | ok |

### Safety evidence

- **Single signalling surface**:
  - `test/lint` allows only `internal/execute/signal_unix.go`.
  - `TestSignallerGuardPresent` checks that this file refuses pid ≤ 1 and any signal other
    than SIGTERM before `unix.Kill`.
  - `TestUnixSignallerRefusals` covers the same refusals at run time.
- **Order of operations (FR-027)**: `TestApplyHappyPathOrder` asserts apply-started →
  watch (all members) → per member: intent → final-identity → events → signal → apply-ended.
- **AP-3 / H06**:
  - `TestPIDReuseIdentityMismatch` (unit, injected prober): mutation-checked; it fails when
    the final identity check is removed.
  - e2e `TestApplyExecInPlaceMismatch`: a real exec-in-place keeps the pid and start time;
    apply records `identity_mismatch`; the new image logs no signal and keeps running.
- **AP-2 / SC-001 / SC-003** (e2e `TestApplyOrphansDecoysUntouched`):
  - The orphan receives exactly one TERM and is recorded `done`.
  - Four decoys stay alive and log nothing.
  - Every e2e apply passes the plan-content guard first (`mustBeFixtureOnlyPlan`).
- **SC-003 (randomized)**: `TestRandomSequencesNeverSignalNonMembers` runs 100 random sequences
  of exits, execs, forks, identity changes and permission errors. No non-member, no pid ≤ 1
  and no signal other than SIGTERM is ever sent, and every member gets an outcome.
- **SC-004** (e2e): the ledger reads plan-created, apply-started, intent, outcome,
  apply-ended. Every record names the invoking uid, and the ledger verifies as intact.
- **SC-005** (e2e `TestApplyRefusals`):
  - These are refused with exit 5 and no signal: wrong digest, prefix digest, altered plan
    file, changed policy, and a deleted ledger together with its anchor.
  - These exit 7: a damaged ledger, and a deleted ledger whose anchor remains.
  - Expiry and the rest of the refusal matrix are covered at unit level by
    `TestAuthorizeRefusals` (16 cases).
- **SC-006** (e2e `TestApplyKilledThenInterrupted`): the apply is SIGKILLed mid-wait. The next
  `plan` records `interrupted`, a resume attempt is refused, and the fixture logged exactly
  one TERM and still runs.
- **SC-007** (e2e `TestConcurrentApplyOneProceeds`): the second apply exits 6, and the fixture
  received exactly one TERM.
- **No forced termination**:
  - e2e `TestApplyIgnoreTermSurvives`: a TERM-ignoring fixture is recorded `survived` and
    keeps running.
  - `TestWaitOutcomes` (unit) asserts SIGTERM only.
- **Runaway re-qualification**: `TestRunawayRequalification` (unit) and e2e `TestApplyRunaway`
  (a busy 160 MiB hog over a 64 MiB threshold is stopped).
- **SC-010 (apply half)**: e2e `TestApplyFiftyMembersTiming`, 50 members in 2.3 s; the limit is
  apply window 1 s + wait 3 s + 10 s.
- **Linux (FR-045)**:
  - `TestApplyRefusedOnLinux` (linux build tag) asserts the exit 5 capability refusal, the
    refusal record and doctor's `apply` unavailable.
  - It is compiled and vetted locally with `GOOS=linux`. It executes on the ubuntu CI job,
    which is part of the exact-head CI gate before merge.
- **FR-047**: `docs/safety/process-identity.md`; doctor reports `identity-check` (partial),
  and `TestDoctorApplyCapabilities` covers it.

## Increment C — escalation plans and forced termination (T060–T065)

Date: 2026-11-29. Base: `main` @ `260358e` (increment B merged as PR #17).

### Commands and results

| Check | Result |
| --- | --- |
| `gofmt -l .` | no output |
| `go vet ./...` (native and three cross targets) | ok |
| `staticcheck ./...` (darwin and `GOOS=linux`) | ok |
| `go test -race -count=1 ./...` | all 15 packages ok (`test/e2e` 241.9 s) |
| Cross builds darwin/arm64, darwin/amd64, linux/amd64 | ok |

### Safety evidence

- **Escalation builder** (`internal/plan` `TestEscalateSurvivorsOnly`, `TestEscalateRefusals`):
  - Only `survived` members with an unchanged identity are included.
  - All nine refusal paths are recorded in the ledger:
    - not permitted (the default);
    - source without a completed apply;
    - raced tree;
    - identity_mismatch tree;
    - identity changed;
    - survivor exited;
    - no survivors;
    - unknown id;
    - invalid id.
  - An escalation plan cannot be escalated.
- **Authorization** (`TestAuthorizeEscalation`):
  - Escalation needs a source with a completed apply and escalation permitted for every
    category.
  - A cleanup plan carrying a forced action is refused.
  - Mutation-checked: fails on increment B's code.
- **Forced action** (`TestEscalationSendsKillOnly`, `TestEscalationRequalification`):
  - SIGKILL is sent only for escalation plans, and the intent records KILL.
  - Cleanup plans still send SIGTERM only.
  - Activity is relaxed for survivors.
  - A protected or identity-changed survivor is never signalled.
  - Mutation-checked.
- **Signalling surface**:
  - `UnixSignaller` permits only SIGTERM and SIGKILL, and refuses pid ≤ 1.
  - The `test/lint` guard checks that the allow-list precedes `unix.Kill`.
  - `TestUnixSignallerRefusals` uses only a nonexistent pid, so even a broken guard could not
    signal anything.
  - An earlier version of that test signalled its own pid. It was rewritten when SIGKILL
    became a permitted signal; only the test process itself was ever affected.
- **US5 end to end** (e2e `TestEscalateSurvivor`):
  - A TERM-ignoring fixture is `survived` after the graceful apply.
  - Escalation is refused for a never-applied plan and without permission.
  - The escalation plan, created without any signal, is applied with its own digest. The
    survivor is killed and recorded `done`.
  - The decoy stays alive with an empty signal log.
  - Escalating an escalation plan is refused, and so is a second escalation apply.
  - The ledger shows `escalation-created` and a KILL intent.
