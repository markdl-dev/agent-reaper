# Implementation Plan: Host Resource and Growth Monitoring

**Branch**: `003-resource-monitoring` | **Date**: 2026-11-29 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/003-resource-monitoring/spec.md` (roadmap F03,
parent issue #3)

## Summary

The feature adds read-only host monitoring to the Go CLI:

- `agent-reaper status` takes one fresh sample of host pressure and renders it with alert
  states. It writes nothing, takes no lock and signals nothing.
- `agent-reaper watch` samples in the foreground at an interval. It records each sample in a
  bounded, append-only history under the private state directory. Its alert state carries
  hysteresis and cooldown.

Metrics:

- **macOS**: sysctl values and three trusted read-only helpers (`vm_stat`, `zprint`, `iostat`).
- **Linux**: `/proc` and `statfs`.

Alert evaluation is a pure package. History is append-only per-day segments, opened relative to
validated directory descriptors. Later increments add:

- the agent-process view, reusing F01 classification and F02 runaway rules;
- the kernel-zone counter, labelled as an unverified hypothesis;
- growth targets, measured alongside `watch`;
- an opt-in loopback OpenClaw health probe.

The feature is delivered in three independently safe increments (Delivery Breakdown).

## Technical Context

**Language/Version**: Go 1.25 (`go 1.25.0`, toolchain `local`). CI uses `go-version-file: go.mod`.

**Primary Dependencies**:

- Standard library, including `net/http` and `net/url` for the probe only.
- `golang.org/x/sys v0.44.0`: `SysctlRaw`, `SysctlUint64`, `Statfs`, `Openat`, `Fstatat`,
  `Unlinkat`, `Getdents`.
- `github.com/BurntSushi/toml v1.6.0`.

No new modules and no cgo.

**Storage**: append-only JSONL segments under `<state>/samples/`: sample series `s-*` and growth
series `g-*` (research R8, data-model.md). There are no other new files.

**Testing**:

- `go test -race ./...`.
- Golden-input parser tests.
- Pure alert-engine table tests.
- History tests on temporary directories, including symlink-swap and crash-tail cases.
- Fault-injected collectors.
- End-to-end tests on the built binary with task-owned state directories, policies, fixture
  directories, fixture processes (`internal/testfixture`) and a local HTTP fixture.
- Static `test/lint` guards.

**Target Platform**: macOS 14+ (darwin/arm64, darwin/amd64) with full metrics. Linux amd64 gets
the partial set (FR-010).

**Project Type**: single CLI project (`cmd/` + `internal/`).

**Performance Goals**:

- `status` renders within 5 s on a host with at least 700 processes (SC-001).
- The sample budget is 10 s by default.
- `watch` holds the lock for under 1 s per record.

**Constraints**:

- Constitution v1.2.0, Principles I, V, VI and IX.
- CC-1…CC-12.
- No network unless `[monitor.openclaw]` is configured.
- Helpers run from fixed absolute paths with timeouts and output caps.
- No rename, rewrite or truncation of history.
- Deletions only by the `watch` pruner, restricted to the segment-name pattern.

**Scale/Scope**:

- About 725 processes on the reference host.
- History of 14 days at a 60 s interval, about 20k records; the 64 MiB cap is enforced.
- Growth targets: tens.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
| --- | --- | --- |
| I Observe First | See "Principle I" below the table. | PASS (v1.2.0 exception) |
| II Preview = Execution | No mutation of host state; nothing executes. | N/A |
| III Revalidate / Fail closed | Unreadable ⇒ `unavailable`/`unknown`, never `ok` (FR-011, FR-017). Runaway suggestions are re-checked by F02 `plan`. Damaged history is skipped, never trusted. | PASS |
| IV Protect live services | No actions. Protected processes are shown with protection and harness-controls advice only (FR-016). No host-specific defaults (FR-018). | PASS |
| V Explicit side effects | See "Principle V" below the table. | PASS |
| VI Secrets never leak | See "Principle VI" below the table. | PASS |
| VII Auditable actions | No actions to audit. The ledger is untouched. Monitoring runs serialize their writes via the state lock. | N/A (no actions) |
| VIII Secure remote surface | No dashboard. | N/A |
| IX Test-first safety | See "Principle IX" below the table. | PASS |
| X Simplicity | See "Principle X" below the table. | PASS |

**Principle I.**

- Constitution v1.2.0 (PR #21, ADR 0002) adds the monitoring-history exception. `watch` may
  append its own history and delete only its own expired or over-cap segments in the dedicated
  history directory. It opens, and when absent creates, the state directory and lock under the
  unchanged state-directory rules.
- The exception's controls are implemented and tested in increment A:
  - allow-listed names;
  - symlink, path-escape, owner, file-type and hard-link refusal;
  - damaged state stops recording;
  - the state lock;
  - proof that neighbouring files, plans, audit records and outside targets can be neither
    deleted nor modified.
- `status` and `doctor` write nothing and take no exclusive lock.

**Principle V.**

- Network: only an opt-in loopback probe from named configuration, bounded by a timeout and
  visible in output (FR-033…FR-036).
- Helpers: three new read-only helpers with fixed paths, timeouts and output caps.
- Nothing is installed. There is no background mode; `watch` stays in the foreground.

**Principle VI.**

- History stores no argument values, no environment values and no bodies. Paths are redacted.
- An e2e test greps output and history for planted secrets.
- Probe errors never echo userinfo.

**Principle IX.**

- Each safety FR has a failing behavioural test before its implementation: read-only, no network,
  pruning scope, probe validation, `unknown` handling, and the H16, H25 and H26 hazards.
- Fixtures are task-owned. No test touches real workloads.

**Principle X.**

- New packages `monitor`, `alert` and `history`, each separately testable. No new modules.
- Reuses F01 classification, F02 runaway rules, the state directory and lock, and redaction.

Post-design re-check (after `research.md`, `data-model.md` and `contracts/`): no new violations.
The probe is confined to one file by `test/lint`. The three helpers join the existing trusted
allowlist and need no new exec permission. Pruning is confined to one file.

## Project Structure

### Documentation (this feature)

```text
specs/003-resource-monitoring/
├── spec.md
├── plan.md              # this file
├── research.md          # R1–R14
├── data-model.md        # sample, values, alert rule/state/event, history records, growth target
├── quickstart.md        # validation guide
├── contracts/
│   ├── cli.md           # status / watch / doctor additions, JSON, exit codes
│   └── policy.md        # [monitor] section
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
cmd/agent-reaper/main.go             # unchanged
internal/
├── policy/       # + monitor.go: [monitor] section, thresholds, filesystems (A); growth, openclaw (C); kernel-zone keys (B)
│                 #   Fingerprint unchanged (explicit field list) + regression test (A)
├── proc/         # helper_darwin.go: + vm_stat, iostat (A), zprint (B); RunTrustedHelper with output cap (A)
├── monitor/      # NEW: sample model, Collector interface, host_darwin.go / host_linux.go, parsers (A);
│                 #      derived.go (fill rate, swap-outs, kernel-zone rate) (A/B);
│                 #      agents.go (B); kzone (B); growth.go walker + scheduler (C); probe.go (C, the only net file)
├── alert/        # NEW: rules, Evaluate (hysteresis, cooldown, suppression, staleness) (A)
├── history/      # NEW: segments, append, tail read, reader, prune.go (the only deleting file) (A); growth series (C)
├── report/       # + status/watch renderers (A); agent, kernel-zone (B); growth, gateway (C)
├── doctor/       # + monitor-metrics, monitor-helper:*, monitor-history (A); monitor-growth, monitor-probe (C)
├── cli/          # + status, watch, --interval, --count (A)
└── testfixture/  # + mode "files N" (hold N open files) (B); "alloc N" (resident memory) (B)
test/lint/        # + net only in monitor/probe.go; deletion only in history/prune.go (A; probe rule effective in C)
test/e2e/         # + status_test.go, watch_test.go (A); agents_test.go (B); growth_test.go, probe_test.go (C)
specs/002-process-cleanup/contracts/policy.md   # fingerprint sentence corrected (A)
```

**Structure Decision**: The existing single Go module gains three focused packages. The probe and
the pruner are isolated in single files so the static guards can pin them.

## Delivery Breakdown

Constitution v1.2.0 (since v1.1.0) permits one feature → parent issue #3 → several independently safe PRs.
Every PR references #3 without a closing keyword, and needs required CI on its exact head plus an
independent full review loop. Issue #3 closes only after aggregate acceptance.

Exact task IDs from `tasks.md`: A = T001–T030, B = T031–T042, C = T043–T055, aggregate
acceptance = T056.

### Increment A — Host metrics, alert state, history, `status` and `watch` (PR 1)

- **Tasks**: T001–T030.
- **Scope**:
  - The `[monitor]` core policy keys and thresholds, with the fingerprint regression test.
  - darwin and linux host collectors (load, CPU, memory, pressure, compressor, wired, swap,
    filesystems, open files, boot identity), using the helpers `vm_stat` and `iostat`.
  - The alert engine.
  - The history store, with sample series, pruning and crash-tail handling.
  - Derived fill rate, time-to-full and swap-outs grew.
  - `status` and `watch`, text and JSON.
  - The `doctor` checks `monitor-metrics`, `monitor-helper:*` and `monitor-history`.
  - `test/lint` net and deletion guards.
  - Correction of the F02 contract sentence.
- **Requirements**:
  - FR-001…FR-008, FR-010, FR-011, FR-017…FR-030 (host subjects), FR-037…FR-044.
  - SC-001…SC-005, SC-007, SC-008 (host), SC-010.
- **Safety controls landing with the effect**:
  - The read-only proofs for `status`/`doctor` and the `watch` write scope.
  - Pruning scope and symlink checks.
  - Lock protocol.
  - No-network proof.
  - `unknown` handling.

  All of these land in this PR, together with the first writer (`watch`).
- **Explicitly absent**: no agent view, no kernel-zone counter, no growth, no probe. Their policy
  keys are unknown, so they fail closed. No file contains `net`.
- **Seams**:
  - `monitor.HostCollector` interface (fixture-injectable sources);
  - `alert.Evaluate` (pure);
  - `history.Store` (directory fd, clock injected);
  - `cli` builds and runs commands with injectable collectors for tests.
- **Dependencies/base**: `main` after F02 (68e9fa6 or later). Reuses `internal/state` and `internal/proc`.
- **Tests**:
  - parser goldens; alert tables; history (append, tail, prune, symlink swap);
  - derived series;
  - e2e `TestStatusReadOnly`, `TestWatchRecordsAndInterrupt`, `TestWatchLockBusy`,
    `TestNoNetworkByDefault`, `TestMonitorRedaction` (host), `TestStatusLiveRender`;
  - lint guards.
- **Independent acceptance**:
  - CI green on the exact head.
  - On macOS, `status` renders the host metrics within 5 s and changes nothing.
  - `watch --count 3` records 3 records into a temporary state directory.
- **Rollback**: revert PR 1. The `samples/` directory becomes inert (ignored by everything else).
  No other state is affected.

### Increment B — Agent-process resources and kernel-zone counter (PR 2)

- **Tasks**: T031–T042.
- **Scope**:
  - The agent view: per-harness totals, top lists, bounded open-file counts, runaway flags, the
    F02-aligned candidate and suggestion text, and persistent high CPU from history.
  - Agent subjects in the alert engine.
  - The kernel-zone counter via the trusted `zprint`, with the unverified-hypothesis label, the
    rate, and optional thresholds.
  - Fixture modes `files N` and `alloc N`.
- **Requirements**:
  - FR-009, FR-012…FR-016; FR-018 rows for flagged agents and kernel zone; FR-024 agent data.
  - SC-008 (agent names), SC-009.
- **Safety controls**:
  - Suggestions never create plans or ledger records (asserted).
  - Protected processes get harness-controls text only.
  - No restart advice (asserted).
- **Dependencies/base**: `main` after PR 1.
- **Tests**:
  - agent view with fixture processes (e2e `TestAgentViewFlags`);
  - persistence and gap unit tests;
  - `zprint` parser goldens, including zone absent;
  - label and no-restart assertions.
- **Independent acceptance**:
  - CI green on the exact head.
  - Fixture runaways are flagged correctly, with 0 plans and 0 signals.
- **Rollback**: revert PR 2. History records lose their agent and kernel-zone fields, which
  readers treat as absent.

### Increment C — Growth targets and the loopback OpenClaw probe (PR 3)

- **Tasks**: T043–T055.
- **Scope**:
  - Growth targets: policy keys, walker, measurement alongside `watch`, growth series, baselines,
    top growers, and display in `status`.
  - The probe: address validation at policy load, the bounded client (`probe.go`, the only `net`
    file), display and history.
  - The `doctor` checks `monitor-growth` and `monitor-probe`.
- **Requirements**:
  - FR-031…FR-036; FR-018 growth and gateway rows.
  - SC-003 (probe half), SC-006.
- **Safety controls**: address validation and the dial guard land with the client in the same PR.
  The growth walk is no-follow, same-device and content-free from its first commit.
- **Dependencies/base**: `main` after PR 2.
- **Tests**:
  - walker unit tests: symlink root, symlinked subdirectory, other device where available,
    denied, timeout, hard links;
  - e2e `TestGrowthFixture`, `TestWatchGrowthConcurrent`, `TestProbeFixture` (ok, error,
    timeout, refused, redirect);
  - policy validation tests.
- **Independent acceptance**:
  - CI green on the exact head.
  - The growth fixture is detected within ±1%.
  - The probe fixture covers every outcome, and invalid addresses are rejected.
- **Rollback**: revert PR 3. Growth segments become inert, and policies with growth or openclaw
  keys fail closed again.

### Aggregate whole-feature acceptance (closes issue #3)

Task T056.

After A, B and C are merged, run the following on the resulting `main`:

1. Full CI on the merge commit.
2. The quickstart table on macOS.
3. The SC-001…SC-010 walk, with evidence, recorded in
   `specs/003-resource-monitoring/verification.md`.
4. A read-only live `status` with default policy and an empty temporary `--state-dir`: it
   renders within 5 s and the directory stays empty.
5. `watch --count 2` with a temporary state directory, recording 2 records.

Issue #3 closes only after this passes.

## Complexity Tracking

No constitution violations. History pruning relies on the explicit Principle I exception in
v1.2.0.

## Follow-up #49 (FR-045–046, T057–059)

One PR from main after A–C. Use the existing process counter reads and a suspend-excluding
clock. Keep one previous endpoint per recognized process in memory. Compare before
rendering, count jobs before top-list filtering, and drop derived fields from history.
Constitution I–X: no new actions, permissions, persisted data, dependencies or network;
require positive evidence and test with fixtures. Check clock jumps, wake, identity churn,
missing readings, load and output. Revert this PR to roll back without migrating history.
