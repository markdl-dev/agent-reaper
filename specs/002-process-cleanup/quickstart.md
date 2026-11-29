# Quickstart Validation: Process Cleanup (F02)

> **Safety**: never run `apply` against real host processes during development. Every scenario
> below uses fixture processes started by the test suite, an isolated `--state-dir`, a test
> policy, and `--only`/`--runaway` restricted to fixture pids. The automated tests also check
> the plan content before any apply.

## Prerequisites

- Go per `go.mod`, run from the repository root.
- macOS for the apply scenarios (Linux refuses `apply`; see the research document,
  `research.md` R9).

## Automated validation (the authoritative path)

```sh
gofmt -l .                        # no output
go vet ./...
staticcheck ./...
go test -race -count=1 ./...      # unit, integration (fixtures) and e2e (built binary)
for t in darwin/arm64 darwin/amd64 linux/amd64; do
  GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/agent-reaper
done
```

Focused suites:

| Scenario | Test | Increment | Proves |
| --- | --- | --- | --- |
| Default policy saves no plan | `test/e2e` `TestPlanDefaultPolicyReportOnly` | A | SC-009, US4-1 |
| Preview contains only orphans (AP-2 preview) | `test/e2e` `TestPlanOnlyOrphansDecoysExcluded` | A | SC-001, US1-1 |
| Flipping activity excluded | `internal/plan` `TestStabilityFlipExcluded` | A | US1-4 |
| All three categories planned (browser and dev-server trees) | `internal/plan` `TestAllCategoriesPlanGenuineOrphanTrees` | aggregate | SC-001 |
| Tree blocked by one descendant | `internal/plan` `TestTreeBlockedByDescendant` | A | US1-5, FR-010 |
| Runaway listed, not planned unless named | `internal/plan` `TestRunawayRequiresSelection` | A | US6-1/2 |
| Ledger hash chain, damage and partial-in-progress | `internal/audit` `TestVerify*` | A | FR-039, FR-041 |
| Interrupted reconciliation | `internal/audit` `TestReconcileInterrupted` | A | FR-040 |
| Lock contention | `internal/state` `TestLockExclusiveAndRelease`, `TestLockReleasedWhenHolderDies`; e2e `TestConcurrentApplyOneProceeds` | A, B | SC-007 |
| Apply stops orphans, decoys untouched (AP-2) | `test/e2e` `TestApplyOrphansDecoysUntouched` | B | SC-001, SC-003 |
| Identity replaced (AP-3) | `internal/execute` `TestPIDReuseIdentityMismatch`; e2e `TestApplyExecInPlaceMismatch` | B | SC-002 |
| Refusals (altered, expired, digest, policy, ledger) | `test/e2e` `TestApplyRefusals` | B | SC-005 |
| Crash mid-apply never resumed | `test/e2e` `TestApplyKilledThenInterrupted` | B | SC-006 |
| Survivor and escalation | `test/e2e` `TestEscalateSurvivor` | C | US5, SC-003 |

## Manual walkthrough (fixtures only)

1. Build: `go build -o /tmp/ar ./cmd/agent-reaper`.
2. Create a private state directory: `mkdir -m 700 "$TMPDIR/ar-state"`.
3. Write a test policy with `[cleanup.category.orphans] mode = "apply"`, `grace_period = "5s"`
   and a short stability window.
4. Start a fixture orphan from the test helper. Do not use a real agent process.
5. Run `/tmp/ar plan --state-dir "$TMPDIR/ar-state" --policy <test policy> --only <fixture pid>`.
   - **Expect**: one tree, an id, a 64-character digest and the apply command.
6. Run `/tmp/ar apply <id> --digest <digest> --state-dir … --policy …`.
   - **Expect**: the fixture is recorded `done`.
7. Run `/tmp/ar audit --plan <id> --state-dir …`.
   - **Expect**: `plan-created`, `apply-started`, `intent`, `outcome done` and `apply-ended`
     records, in that order.
8. Run the same `apply` again.
   - **Expect**: `refused: plan already applied`, exit code 5.

See `contracts/cli.md` for output shapes and `data-model.md` for the files written.
