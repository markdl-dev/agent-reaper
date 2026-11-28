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
