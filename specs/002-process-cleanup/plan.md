# Implementation Plan: Process Cleanup Plans with Revalidated Execution and Audit

**Branch**: `002-process-cleanup` (increment A); `002-process-cleanup-b`, `002-process-cleanup-c` for later increments | **Date**: 2026-11-29 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/002-process-cleanup/spec.md`

## Summary

This feature adds the first mutating path, following the product's value loop
(preview → authorize → revalidate + act → audit), while keeping every F01 read-only guarantee.

- `agent-reaper plan` takes several stability samples. Each sample is a full F01 collection and
  classification. From them the command builds a persisted, digest-protected plan of eligible
  orphan trees (orphans, browsers, dev servers), plus explicitly selected runaways. The plan is
  gated by per-category modes, and every decision is recorded in a durable, hash-chained audit
  ledger.
- `agent-reaper apply <id> --digest <d>`, under an exclusive state lock, refuses stale,
  altered or unauthorized plans, then re-observes and re-qualifies whole trees.
- On macOS, apply watches each member for exit, exec and fork before its final identity check,
  then sends individual graceful stop requests and waits once for all of them, recording every
  outcome.
- Forced termination exists only through a separately authorized escalation plan.
- `audit` reads and verifies the ledger.

Delivery is split into three independently safe pull requests (see **Delivery Breakdown**).

## Technical Context

**Language/Version**: Go 1.25 (`go 1.25.0`, toolchain `local`; CI `actions/setup-go` with
`go-version-file: go.mod`)

**Primary Dependencies**: standard library; `golang.org/x/sys v0.44.0` (darwin `Kqueue`/
`Kevent`, `EVFILT_PROC`, `NOTE_EXIT|NOTE_EXEC|NOTE_FORK`, `F_FULLFSYNC`, `Flock`,
`SysctlKinfoProc`, `kern.procargs2`); `github.com/BurntSushi/toml v1.6.0` (policy). No new
modules. No cgo.

**Storage**: plain files in the per-user state directory (F01 `paths.StateDir`, or
`--state-dir`): the `lock` file, the `audit.jsonl` ledger (append-only, hash-chained, flushed
durably), and `plans/<id>.json` (canonical JSON, SHA-256 digest). See `data-model.md`.

**Testing**:

- `go test -race ./...`.
- Unit tests with fake collectors, probers, watchers and signallers, including injected
  identity readers for PID-reuse simulation.
- darwin integration tests with real kqueue against fixtures.
- End-to-end tests against the built binary, using disposable fixture processes, an isolated
  `--state-dir` and plans restricted to fixture pids. Apply end-to-end tests run on darwin only.
  Linux asserts that apply is refused.

**Target Platform**: macOS 14+ (darwin/arm64, darwin/amd64) full; Linux amd64: plan, plan
list/show and audit work, and apply is refused with a capability reason (research R9).

**Project Type**: single CLI project (`cmd/` + `internal/`).

**Performance Goals**:

- `plan` within stability window + 5 s on a host with at least 700 processes.
- `apply` of up to 50 members within apply window + wait + 10 s (SC-010).

**Constraints**:

- No network.
- No group signals.
- No forced termination outside escalation plans.
- Every record is flushed durably before the step it guards.
- Fail closed on any missing evidence, ledger damage or capability gap.
- Redaction everywhere (F01 FR-022/023); raw executable paths are kept only as hashes.

**Scale/Scope**: typical host with 500–3,000 processes; orphan trees of up to about 100 members
(an observed automation-browser tree had 81).

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
| --- | --- | --- |
| I Observe First | `scan`/`explain`/`doctor`/`plan list`/`plan show`/`audit` write nothing and signal nothing. `plan` writes only its own plan files and ledger records in the state dir, which Principle II requires; it never signals, deletes or moves host files, runs Git, or fetches. Proven by e2e signal logs and before/after state snapshots. All modes default to `report`. | PASS |
| II Preview = Execution | Persisted plan with exact members and identity snapshots; apply needs id + full digest and the ledger-recorded digest; execution only skips, never adds (FR-027/028) | PASS |
| III Revalidate / Fail closed | Stability sampling; whole-tree pre-check; watch → durable intent → final identity → pending-event check → signal; ledger damage, capability gap or any unknown ⇒ refuse or skip | PASS |
| IV Protect live services | F01 protected classes reused unchanged; `--only`/`--runaway`/escalation cannot bypass them; no group signals at all (stricter than IV); no host defaults | PASS |
| V Explicit side effects | No network; new read-only helper `/usr/sbin/lsof` uses fixed argv, a timeout, the trusted-path check, and runs for runaway pre-candidates only; nothing installed; no self-promotion of modes | PASS |
| VI Secrets never leak | Plans and audit hold redacted display forms and exe hashes only; planted-secret e2e greps plans, audit and output | PASS |
| VII Auditable actions | Every creation, refusal, intent, outcome and interruption recorded with who/what/when; hash chain; state lock serializes CLI now and the dashboard/scheduler later | PASS |
| VIII Secure remote surface | No dashboard in this feature | N/A |
| IX Test-first safety | Each hazard (H03, H04, H06, H23, H24) and each safety FR gets a failing behavioural test first; fixtures and state are task-owned; a plan-content guard runs before every e2e apply | PASS |
| X Simplicity | New packages `state`, `audit`, `plan`, `execute`; no new dependencies; reuses F01 classification instead of a second rule set | PASS |

Post-design re-check (after `research.md`, `data-model.md` and `contracts/`): no new violations.
The darwin `lsof` helper is the only new external process; it is read-only and bounded, which
satisfies V.

## Project Structure

### Documentation (this feature)

```text
specs/002-process-cleanup/
├── spec.md
├── plan.md              # this file
├── research.md          # R1–R13 decisions
├── data-model.md        # policy additions, plan, ledger, status machine
├── quickstart.md        # validation guide
├── contracts/
│   ├── cli.md           # plan / plan list / plan show / apply / audit, exit codes 5–7
│   └── policy.md        # [cleanup] section
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
cmd/agent-reaper/main.go            # unchanged entry point
internal/
├── policy/       # + [cleanup] section, categories, bounds, Fingerprint()           (A)
├── classify/     # + Options{IgnoreActivity} for runaway pre-candidates               (A)
├── proc/         # + ReadIdentity(pid) (darwin/linux); open-file counts (lsof/proc)   (A: counts; B: ReadIdentity)
├── state/        # NEW: state dir validation/creation, flock lock, durable write helpers (A)
├── audit/        # NEW: ledger append/verify/hash chain, status derivation, reconcile  (A)
├── plan/         # NEW: model, canonical JSON + digest, store, eligibility builder    (A); escalation builder (C)
├── execute/      # NEW: apply engine; Prober/Watcher/Signaller interfaces;
│                 #      watcher_darwin.go (kqueue), watcher_other.go (unavailable)    (B); forced action (C)
├── doctor/       # + state, ledger, durable-storage checks (A); apply capabilities (B)
├── cli/          # + plan, plan list/show, audit, --state-dir, exit codes 5–7 (A); apply (B); --escalate (C)
├── report/       # + plan / apply / audit renderers (redacted)                       (A, B)
└── testfixture/  # + modes: log-signals, ignore-term, exec-on, fork-on, hog, flip     (A: flip/hog/log-signals; B: exec-on/fork-on/ignore-term)
test/e2e/         # + plan_test.go (A), apply_test.go (B, darwin), escalate_test.go (C)
docs/safety/process-identity.md     # residual race explanation (B, FR-047)
```

**Structure Decision**: Keep F01's single module and layered `internal/` packages. The new
packages follow PP D-5 (`collect → classify → policy → plan → execute → audit`) so that
planning, execution and audit stay separately testable. `execute` exists only from increment B
onward.

## Delivery Breakdown

Constitution v1.1.0 permits one feature → parent issue #2 → several independently safe PRs.
Increments are listed in order below. The exact task IDs from `tasks.md` are: A = T001–T032, B = T033–T059, C = T060–T065, aggregate acceptance = T066.

### Increment A — Read-only cleanup plans, ledger and audit (PR 1)

- **Tasks**: T001–T032.

- **Scope**:
  - Policy `[cleanup]` section and fingerprint.
  - Category mapping and modes.
  - Stability sampling.
  - Tree, `--only` and runaway eligibility, including open-file counts.
  - Plan model, canonical JSON, digest, store, expiry and status.
  - State directory validation, the state lock, and durable writes.
  - The hash-chained ledger, with integrity checks and reconciliation of interrupted applies.
  - `plan`, `plan list`, `plan show`, `audit`, `--state-dir`, exit codes 5–7.
  - `doctor` checks for the state directory, ledger and durable storage.
  - Fixture modes `flip`, `hog` and `log-signals`.
- **Explicitly absent**:
  - There is no `apply` command, and no code path that calls `kill`.
  - `plan` output states that apply is not available in this build.
  - A grep test asserts that no package outside `internal/testfixture` calls `syscall.Kill`,
    `unix.Kill` or `os.Process.Signal`/`Kill`.
- **Requirements**:
  - FR-001…FR-019, FR-022, FR-023, FR-035, FR-036, FR-037 (vocabulary only), FR-038
    (plan-creation durability), FR-039, FR-040, FR-041, FR-042, FR-043, FR-044 (state and
    durable-storage capabilities), FR-046.
  - SC-001 (preview half), SC-008 (plans and audit), SC-009, SC-010 (plan half).
- **Seams**: `plan.Builder` (collector, classify, policy, clock and open-file counter injected);
  `audit.Ledger` (path, clock and user injected); `state.Dir`/`state.Lock`.
- **Dependencies/base**: F01 on `main` (`097d3d0`). Branch `002-process-cleanup`; this PR also
  carries spec, plan and tasks.
- **Tests**:
  - Policy bounds and fingerprint changes.
  - Plan digest and tamper detection; canonical re-marshal; regex id and symlink refusal.
  - Stability flip, identity change, tree change across samples, blocked descendant, `--only`,
    runaway selection, unobservable open files.
  - Ledger append, verify, hash chain, partial-in-progress vs damage, reconcile, status
    derivation.
  - Lock contention.
  - e2e:
    - default policy → no plan;
    - AP-2 preview with fixtures (only the orphan tree planned; decoys excluded with reasons);
    - every fixture's signal log empty after `plan`;
    - audit on a corrupted ledger → exit code 7;
    - planted secrets absent from plans, audit and output.
- **Independent acceptance**: all of the above pass on CI for the exact head. Running `plan`
  with every category in `apply` mode still sends no signals and prints no runnable apply
  command. `scan`/`explain`/`doctor` behave as in F01.
- **Rollback**: revert PR 1. State files already written are inert (nothing reads them). The
  ledger and plan formats are versioned (`v: 1`).

### Increment B — Revalidated graceful apply (PR 2)

- **Tasks**: T033–T059.

- **Scope**:
  - `apply` with full authorization checks (FR-020/021), under the lock with reconciliation.
  - `apply-started` consumption.
  - Apply-time re-observation (apply samples).
  - Whole-tree pre-check and re-qualification, including runaway thresholds.
  - darwin kqueue watcher.
  - Per member: durable intent → final `ReadIdentity` → pending-event check → `kill(pid,
    SIGTERM)`.
  - Shared wait; outcomes; `apply-ended`.
  - Audit-write failure stops further signals.
  - Linux and other platforms refuse with a capability reason.
  - `doctor` apply capabilities.
  - `docs/safety/process-identity.md`.
  - Fixture modes `exec-on`, `fork-on` and `ignore-term`.
- **Safety controls landing with the effect**: authorization, digest/ledger/policy/mode checks,
  lock, revalidation, watching, durable write-ahead intent, the never-broaden rule, abandonment
  on tree changes, the no-group-signal rule, refusal when a capability is missing, and the
  plan-content guard in e2e. All of these are in this same PR. A KILL path does not exist in B.
- **Requirements**:
  - FR-020, FR-021, FR-024…FR-032, FR-038 (apply records), FR-044 (apply capabilities),
    FR-045, FR-047.
  - SC-001 (apply), SC-002, SC-003 (no non-member signals; no forced termination at all),
    SC-004, SC-005, SC-006, SC-007, SC-010 (apply half).
- **Seams**: `execute.Engine{Prober, Watcher, Signaller, Ledger, Collector, Clock}`.
- **Dependencies/base**: increment A merged to `main`; branch `002-process-cleanup-b` from the
  updated `main`.
- **Tests**:
  - Unit, with fakes:
    - PID-reuse via injected prober → `identity_mismatch` and no signal;
    - exec or exit between intent and signal;
    - fork before signal → `raced`;
    - descendant busy → whole tree `skipped`;
    - reparent exemption;
    - EPERM → `denied`;
    - ledger write failure → stop;
    - shared-wait outcomes (`done`/`survived`/`raced`);
    - refusal matrix;
    - no signal to a non-member under any fake sequence.
  - darwin integration: the real watcher on fixtures (exit, exec and fork events).
  - e2e (darwin):
    - AP-2 apply: orphans `done`, decoy signal logs empty;
    - exec-in-place → `identity_mismatch` (AP-3);
    - refusals (altered file, expired, wrong digest, changed policy, damaged/missing ledger,
      consumed);
    - concurrent apply → one busy (exit code 6);
    - apply process killed mid-wait → next `plan` records `interrupted` and no fixture
      re-signalled;
    - `ignore-term` fixture → `survived` and still alive.
  - Linux: apply refused with exit code 5 and a `plan-refused` record.
- **Independent acceptance**: tests pass on CI for the exact head, and AP-2/AP-3 pass against
  the built binary on macOS CI. Without increment C, survivors are only reported, which is safe
  and usable.
- **Rollback**: revert PR 2. Plans revert to preview-only. Ledgers written by B remain valid for
  A's verifier, because the record types already exist in A's vocabulary.

### Increment C — Escalation plans and forced termination (PR 3)

- **Tasks**: T060–T065.

- **Scope**:
  - `plan --escalate <id>`: source must be `applied`; categories must permit escalation;
    survivors only, with identity unchanged and no `raced`/`identity_mismatch` in their tree.
  - Escalation plan kind `escalation`, action `forced-stop`.
  - Apply path reused with `SIGKILL`, re-qualification relaxed only for activity and runaway
    thresholds, and no escalation of an escalation plan.
- **Safety controls landing with the effect**: escalation permission (default off), a separate
  id and digest, a separate expiry, the same revalidation and watching, and the same audit.
  All of B's controls are already merged.
- **Requirements**: FR-033, FR-034; US5; SC-003 (forced termination only via an applied
  escalation plan), SC-004/SC-005 for escalation plans.
- **Dependencies/base**: increment B merged; branch `002-process-cleanup-c` from the updated
  `main`.
- **Tests**:
  - Unit: escalation builder rules (permission, source status, survivors only, raced trees
    excluded, identity changed → excluded) and the forced action using fakes.
  - e2e (darwin): an `ignore-term` fixture `survived` → escalation plan → apply → `done`;
    escalation refused when not permitted or when the source plan is interrupted; a decoy
    never receives KILL.
- **Independent acceptance**: tests pass on CI for the exact head; US5 scenarios pass against
  the built binary.
- **Rollback**: revert PR 3. Survivors are reported and nothing is forcibly terminated.

### Aggregate whole-feature acceptance (closes issue #2)

Tasks T066 and T067. They are delivered in one acceptance PR: documentation plus T067, a
test-only addition for the SC-001 evidence gap found by the walk. It changes no runtime code, and
reverting it removes only evidence.

After A, B and C are merged, run the following on the resulting `main`:

1. The full CI on the merge commit.
2. The complete quickstart table on macOS.
3. The success-criteria walk SC-001…SC-010, with evidence, recorded in
   `specs/002-process-cleanup/verification.md`.
4. A read-only live `plan` on the development host with default policy: no plan saved (SC-009)
   and protected services listed as protected or excluded. No apply is ever run on the host.

Issue #2 closes only after this passes. PRs 1–3 reference #2 without closing keywords.

## Complexity Tracking

No constitution violations; nothing to justify.
