---

description: "Task list for F02 process cleanup plans with revalidated execution and audit"
---

# Tasks: Process Cleanup Plans with Revalidated Execution and Audit

**Input**: Design documents from `/specs/002-process-cleanup/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/cli.md, contracts/policy.md, quickstart.md

**Tests**: Required. Constitution IX makes test-first safety non-negotiable. For every safety
requirement and audited hazard (H03, H04, H06, H23, H24), a failing behavioural test task comes
before its implementation task.

**Organization**: Phases follow the delivery increments in plan.md (A → B → C), and inside each
increment they are grouped by user story. P1 story US2 (apply) is in increment B because its
safety controls must land together with it (constitution: no safety half-measures).

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies on incomplete tasks)
- **[Story]**: User story from spec.md (US1–US6)

## Safety rules for every task

- Tests act only on disposable fixture processes started by the test itself, an isolated
  temporary `--state-dir`, and an explicit test policy. Never act on real host processes,
  real state directories, or real policy files.
- Every end-to-end `apply` goes through the plan-content guard (T045). The guard aborts the test
  unless every plan member pid belongs to a fixture the test started.
- Increment A contains **no** signalling code path; this is enforced by T002.

---

# Increment A — Read-only cleanup plans, ledger and audit (PR 1)

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: test infrastructure that later phases need

- [x] T001 [P] Add fixture modes `flip` (alternate busy/idle every `--period`), `hog` (hold `--rss-mib` resident memory), and the `--siglog <path>` option. With `--siglog`, every mode records each received signal name to that file before acting, and `log-signals` mode exits on TERM. Add `SignalLog(t, path)` and `StartLogged` helpers. Files: internal/testfixture/fixture/main.go, internal/testfixture/testfixture.go
- [x] T002 [P] Write the signalling-surface guard test. It parses every non-test Go file and fails if any package other than internal/testfixture does any of the following:
  - references `syscall.Kill`, `unix.Kill`, `os.FindProcess`, `(*os.Process).Signal` or `(*os.Process).Kill`, or passes a non-positive pid to a kill call;
  - imports `net` or `net/http` (FR-046);
  - uses `os/exec` outside the trusted-helper runner in internal/proc (FR-046);
  - calls a file-locking function (`Flock`, `FcntlFlock`) outside internal/state (FR-023).

  File: test/lint/nosignal_test.go

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: policy, state, ledger, plan model and classification seams used by every story

**⚠️ CRITICAL**: no user-story work begins until this phase is complete

- [x] T003 [P] Write `[cleanup]` policy tests. File: internal/policy/policy_test.go. Cover:
  - defaults, and every bound edge (below, at and above each limit);
  - `window/samples` failing the sampling-window rule;
  - unknown category or key → error;
  - invalid mode;
  - missing categories default to report/false;
  - `Fingerprint()` changes when any single setting, protect rule or override changes, and is
    stable across reloads of identical files.
- [x] T004 Implement `[cleanup]` parsing and validation, the `Category` enum, the `CategoryOf(role, treeCategory)` mapping and `(*Policy).Fingerprint()` (canonical JSON excluding Source). Files: internal/policy/policy.go, internal/policy/cleanup.go. Fields (data-model.md):
  - `Policy.cleanup.stability_window`, `Policy.cleanup.stability_samples`;
  - `Policy.cleanup.apply_window`, `Policy.cleanup.apply_samples`;
  - `Policy.cleanup.wait`, `Policy.cleanup.plan_expiry`;
  - `Policy.cleanup.runaway.rss_mib`, `Policy.cleanup.runaway.cpu_percent`,
    `Policy.cleanup.runaway.open_files`;
  - `Policy.cleanup.category.mode`, `Policy.cleanup.category.escalation`.
- [x] T005 [P] Write state tests. File: internal/state/state_test.go. Cover:
  - the default directory is created with mode 0700 when missing;
  - `--state-dir` is never created;
  - refusal when the directory is a symlink, group- or world-accessible, or owned by another
    uid (simulated through an injected stat);
  - lock: only `<state>/lock` is ever opened for locking, and no other file is locked or probed (FR-023); a second exclusive lock reports busy; a lock is released when its descriptor closes
    and after a child process holding it is stopped; never broken by pid or age;
  - atomic durable write: `O_EXCL|O_NOFOLLOW`, mode 0600, rename, directory flush; an injected
    flush failure is returned.
- [x] T006 Implement the state package. Files: internal/state/dir.go, internal/state/lock.go, internal/state/durable.go, internal/state/durable_darwin.go (`F_FULLFSYNC`), internal/state/durable_other.go (`fsync`).
- [x] T007 [P] Write ledger tests. File: internal/audit/ledger_test.go. Cover:
  - append sets contiguous `seq`, `prev` = SHA-256 of the previous line, `user` and `time`, and
    flushes durably (injected flush failure → error, nothing reported as stored);
  - verify detects malformed JSON, unknown fields or types, truncated lines, duplicated or
    skipped seq, and a broken `prev` chain;
  - a trailing partial line is "in progress" when the lock is held by another descriptor and
    damage otherwise;
  - status derivation: pending, expired, applied, interrupted; refusal leaves status unchanged;
    a missing `plan-created` record makes the plan invalid;
  - reconcile writes `interrupted` with the members that have no outcome, and is idempotent.
- [x] T008 Implement the ledger. Files: internal/audit/record.go, internal/audit/ledger.go, internal/audit/verify.go, internal/audit/status.go, internal/audit/reconcile.go. Fields (data-model.md):
  - `AuditRecord.v`, `AuditRecord.seq`, `AuditRecord.time`, `AuditRecord.user`, `AuditRecord.prev`;
  - `AuditRecord.type`, `AuditRecord.plan`, `AuditRecord.digest`, `AuditRecord.kind`,
    `AuditRecord.expires`, `AuditRecord.source_plan`;
  - `AuditRecord.reason`, `AuditRecord.member`, `AuditRecord.signal`, `AuditRecord.outcome`,
    `AuditRecord.missing`, `AuditRecord.counts`.
- [x] T009 [P] Write plan model and store tests. Files: internal/plan/model_test.go, internal/plan/store_test.go. Cover:
  - canonical marshal round-trip; digest equals the SHA-256 of the file bytes;
  - any edited byte, reordered or duplicated key, or unknown field is rejected;
  - an id failing the regex, or containing a path separator, is rejected before any file
    access;
  - the store refuses symlinks, non-0600 files and files with a foreign owner;
  - store writes never touch any path outside `<state>/plans` (FR-046);
  - list reports files without a matching `plan-created` record as invalid;
  - raw executable paths never appear in the file (only `exe_hash` and the redacted form).
- [x] T010 Implement the plan model, canonical encoding, digest, id generation and store. Files: internal/plan/model.go, internal/plan/store.go. Fields (data-model.md):
  - `Plan.v`, `Plan.id`, `Plan.kind`, `Plan.source_plan`, `Plan.created`, `Plan.expires`,
    `Plan.user`, `Plan.tool_version`, `Plan.platform`, `Plan.policy_fingerprint`,
    `Plan.overrides`, `Plan.action`, `Plan.wait`, `Plan.trees`, `Plan.report_only`,
    `Plan.excluded`;
  - `Tree.category`, `Tree.root`, `Tree.runaway`, `Tree.measurements`, `Tree.members`;
  - `Member.identity`, `Member.category`, `Member.role`, `Member.harness`, `Member.reason`,
    `Member.evidence`;
  - `Candidate.pid`, `Candidate.name`, `Candidate.category`, `Candidate.verdict`,
    `Candidate.reason`.
- [x] T011 [P] Write `classify.Options{IgnoreActivity}` tests: a busy detached worker past grace is an `orphan-candidate` only with the option; every other F01 blocker (tty, young, protected, unreadable, service, other user) still blocks; default classification is unchanged (all F01 verdict tests still pass). File: internal/classify/verdict_test.go
- [x] T012 Implement `classify.ClassifyWith(snapshot, policy, Options)`, with `Classify` unchanged as the default. Activity is ignored only in the decision and in `memberBlock`. File: internal/classify/verdict.go
- [x] T013 [P] Write open-file counter tests: parsing of `lsof -F f` output; a timeout, non-zero exit or unparseable output gives "unobservable"; a counter for a pid set; Linux `/proc/<pid>/fd` counting against a temporary fake root; `/usr/sbin/lsof` passes the trusted-helper check. Files: internal/proc/openfiles_test.go, internal/proc/helper_darwin_test.go
- [x] T014 Implement the open-file counters (darwin via trusted `/usr/sbin/lsof -n -P -w -F f -p <pids>`, 5 s timeout; linux via `/proc`) and add `lsof` to the trusted helpers. Files: internal/proc/openfiles.go, internal/proc/openfiles_darwin.go, internal/proc/openfiles_linux.go, internal/proc/helper_darwin.go

**Checkpoint**: foundation ready.

---

## Phase 3: User Story 1 — Preview exactly what a cleanup would touch (Priority: P1) 🎯 MVP

**Goal**: `plan` saves a digest-protected plan of eligible orphan trees and lists report-only and excluded candidates; nothing is signalled.

**Independent Test**: fixture orphan plus decoys → the plan contains only the orphan tree; decoys are excluded with reasons; every fixture's signal log is empty.

- [x] T015 [P] [US1] Write builder tests using fake collector sequences. File: internal/plan/builder_test.go. Cover:
  - `TestBuilderAP2`: AP-2 set (orphan helper, live-parent MCP, terminal-less gateway-like
    daemon, argv text "claude mcp") → only the orphan tree is planned, and decoys are excluded
    with verdict and reason; excluded protected candidates name their protection class and
    owning harness (FR-011);
  - `TestStabilityFlipExcluded`: activity flips between samples → excluded (H03);
  - root or member identity changes, or the member set changes across samples → excluded;
  - `TestTreeBlockedByDescendant`: a descendant that is protected, unreadable, has a tty, is
    young, or whose category is not in plan mode → the whole tree is excluded and the blocking
    member is named (FR-010);
  - `--only` restricts roots, and listed non-roots or ineligible pids are reported, never
    added (FR-008);
  - protected processes cannot enter through `--only` (FR-011);
  - each member's own category, with `none` taking the tree category (FR-012);
  - report-mode categories are listed as report-only;
  - nothing eligible → no plan (FR-005);
  - deterministic ordering.
- [x] T016 [US1] Implement `plan.Builder`: `n` collections at window/n, `ClassifyWith` per sample, the all-samples eligibility intersection, categories and modes, report-only and excluded lists, overrides, measurements placeholder, and deterministic order. File: internal/plan/builder.go
- [x] T017 [US1] Write tests and implement the creation flow in this order: acquire lock (busy → exit 6) → verify ledger (damaged → exit 7, no plan) → reconcile → build → store the plan file durably → write the `plan-created` record (digest, kind, expires) durably → return the preview. An injected ledger failure after storing must yield no preview and exit 7 (FR-038). Files: internal/plan/create.go, internal/plan/create_test.go
- [x] T018 [P] [US1] Write tests and implement renderers for the plan preview (table and `agent-reaper/plan-result/v1` JSON), `plan list` (status and invalid files) and `plan show`. In this increment, the output says that apply is not available in this build. Planted secrets must be absent. Files: internal/report/plan.go, internal/report/plan_test.go
- [x] T019 [US1] Write tests and implement CLI `plan`, `plan list`, `plan show <id>`, `--only`, the global `--state-dir`, exit codes 5/6/7 and usage text. No command reads a mode from flags. Files: internal/cli/cli.go, internal/cli/cleanup.go, internal/cli/cli_test.go
- [x] T020 [US1] Write e2e `TestPlanOnlyOrphansDecoysExcluded` (AP-2 preview, built binary, isolated state dir, test policy with `orphans` in plan mode and a short stability window, `--only` restricted to fixture pids). Assert: the plan has only the orphan tree; decoys are excluded with reasons; every fixture signal log is empty; the state dir gained only `plans/<id>.json`, `audit.jsonl` and `lock`. File: test/e2e/plan_test.go
- [x] T021 [US1] Write e2e `TestPlanListShowReadOnly`: `plan list`, `plan show` and `audit` leave the state dir byte-identical. A tampered plan file is shown as invalid. File: test/e2e/plan_test.go

**Checkpoint**: preview works and is independently useful.

---

## Phase 4: User Story 4 — Stage cleanup per category (Priority: P2)

**Goal**: every category defaults to `report`; modes come only from policy.

**Independent Test**: with the default policy, no plan is saved; in plan mode a plan is saved without a runnable apply command.

- [x] T022 [P] [US4] Write e2e `TestPlanDefaultPolicyReportOnly` (SC-009: no plan saved, candidates listed as report-only, zero signals). Also cover: `off` mode means not evaluated, yet still visible in `scan`; an invalid mode or out-of-range value gives exit 4 and no plan. File: test/e2e/plan_test.go
- [x] T023 [US4] Write unit tests and implement mode gating. Plan creation requires plan or apply mode for the tree category and every member category. The preview names categories that are not in apply mode. No CLI flag or environment variable can raise a mode. Files: internal/plan/builder_test.go, internal/plan/builder.go

---

## Phase 5: User Story 3 — Review an append-only audit history (Priority: P2)

**Goal**: `audit` lists and verifies the ledger, read-only.

**Independent Test**: a corrupted ledger gives exit 7 and `plan` refuses; filters work; secrets are absent.

- [x] T024 [P] [US3] Write tests for audit rendering and filtering: by plan, since/until, outcome; problems; an in-progress partial line while a lock holder exists; `agent-reaper/audit/v1` JSON. File: internal/report/audit_test.go
- [x] T025 [US3] Implement the `audit` command and renderer. It is read-only; it probes the lock with a shared non-blocking lock only when the lock file exists, and never creates files. Files: internal/report/audit.go, internal/cli/cleanup.go
- [x] T026 [US3] Write e2e `TestAuditIntegrityAndRedaction`. Cover:
  - `plan-created` is visible with the user;
  - a byte-flipped ledger gives `audit` exit 7 and `plan` exit 7;
  - a deleted ledger makes an earlier plan file listed as invalid;
  - planted fixture secrets are absent from plans, audit and all output (SC-008).
  File: test/e2e/audit_test.go

---

## Phase 6: User Story 6 (plan part) — Runaway candidates by explicit choice (Priority: P3)

**Goal**: runaways are listed with measurements and planned only when named.

**Independent Test**: a `hog` fixture above a lowered threshold is listed, and is planned only with `--runaway`.

- [x] T027 [P] [US6] Write runaway builder tests. File: internal/plan/runaway_test.go. Cover:
  - `TestRunawayRequiresSelection`: a threshold exceeded in every sample → listed and not
    planned;
  - `--runaway <pid>` with `runaways` in plan mode → planned with measurements;
  - below the threshold in any one sample → not a candidate;
  - unobservable open files → missing evidence that does not count toward the threshold;
  - a protected runaway (live-session MCP) → refused, with a suggestion naming the owning
    harness (FR-015);
  - descendants must meet FR-010 except idleness;
  - each member's category must permit the action.
- [x] T028 [US6] Implement runaway detection (an `IgnoreActivity` pre-candidate plus thresholds over every sample, with open-file counts only for pre-candidates) and the `--runaway` CLI option. Files: internal/plan/runaway.go, internal/cli/cleanup.go
- [x] T029 [US6] Write e2e `TestPlanRunawayRequiresSelection`: a `hog` fixture with `rss_mib` lowered in the test policy; listed without `--runaway`, planned with it. File: test/e2e/plan_test.go

---

## Phase 7: Polish for increment A

- [x] T030 [P] Write tests and implement `doctor` checks: the state directory (exists, private, owner, file system type), ledger integrity summary, the durable storage method (`F_FULLFSYNC` or `fsync`), and lock availability. Files: internal/doctor/doctor.go, internal/doctor/doctor_test.go
- [x] T031 [P] Document the `plan`, `plan list`, `plan show` and `audit` commands, the `[cleanup]` policy section and the read-only nature of increment A. File: README.md
- [x] T032 Run the full verification (`gofmt -l .`, `go vet ./...`, `staticcheck ./...`, `go test -race -count=1 ./...`, and cross builds for darwin/arm64, darwin/amd64 and linux/amd64). Record the commands and results under "Increment A". Also record the SC-010 plan-half timing: a read-only `plan` on the development host with default policy and a temporary `--state-dir`, so no plan is saved and nothing is signalled; elapsed time must be ≤ stability window + 5 s. File: specs/002-process-cleanup/verification.md

**Increment A checkpoint**: PR 1 is complete. There is no apply path, and T002 proves there are no kill calls outside the fixtures.

---

# Increment B — Revalidated graceful apply (PR 2)

## Phase 8: User Story 2 — Apply an authorized plan with fail-closed revalidation (Priority: P1)

**Goal**: `apply <id> --digest <d>` stops only revalidated, still-eligible plan members with graceful stop requests, and records every outcome.

**Independent Test**: AP-2 apply on fixtures (orphans `done`, decoy signal logs empty) and AP-3 (exec-in-place → `identity_mismatch`, no signal).

- [x] T033 [P] Add fixture modes. All of them also support `--siglog`. File: internal/testfixture/fixture/main.go
  - `exec-on --trigger <file> --exec-as <path>`: replaces its own program in place when the
    trigger file appears;
  - `fork-on --trigger <file>`: spawns a `sleep` child when the trigger file appears;
  - `ignore-term`: logs and ignores SIGTERM.
  - `tree --children <n>`: spawns n `sleep` children (default 1, the existing behaviour).
- [x] T034 [P] [US2] Write `proc.ReadIdentity` tests: a fixture's identity matches its snapshot; an exec-in-place fixture changes exe/comm with the same pid and start time; an exited pid returns not-found; an unreadable exe returns an error, never a partial identity. File: internal/proc/identity_test.go
- [x] T035 [US2] Implement `proc.ReadIdentity(pid)`. Files: internal/proc/identity_darwin.go (`kern.proc.pid` and `kern.procargs2`), internal/proc/identity_linux.go
- [x] T036 [P] [US2] Write watcher tests. File: internal/execute/watcher_darwin_test.go (darwin build tag) and internal/execute/watcher_other_test.go. Cover:
  - real kqueue on fixtures delivers exit, exec (exec-on) and fork (fork-on) events;
  - registering an exited pid reports gone;
  - non-darwin `NewWatcher` returns `ErrUnsupported`.
- [x] T037 [US2] Implement the `Watcher` interface. Files: internal/execute/watcher.go, internal/execute/watcher_darwin.go (`EVFILT_PROC`, `NOTE_EXIT|NOTE_EXEC|NOTE_FORK`), internal/execute/watcher_other.go
- [x] T038 [P] [US2] Write authorization tests (H24, FR-020/021). Each of these cases yields exactly one `plan-refused` record with its reason, exit 5, and zero fake signals:
  - unknown id;
  - current time before created, or after expiry;
  - already applied; interrupted;
  - altered file; symlink; mode 0644;
  - other user;
  - `plan-created` record missing; ledger digest ≠ file digest;
  - operator digest missing, wrong or abbreviated;
  - policy fingerprint changed;
  - a category not in apply mode;
  - watcher unavailable.
  File: internal/execute/authorize_test.go
- [x] T039 [US2] Implement authorization. File: internal/execute/authorize.go
- [x] T040 [P] [US2] Write engine tests with fake Collector, Prober, Watcher, Signaller and Ledger. File: internal/execute/engine_test.go. Cover:
  - `apply-started` is stored before any revalidation;
  - PID reuse via the injected prober → `identity_mismatch`, and no member of that tree is
    signalled (AP-3, H06);
  - a member that becomes busy or protected → that member `skipped` and the rest of the tree
    `skipped` (FR-024);
  - a new member found at the table re-check, or a fork event before a signal → remaining
    members `raced` (FR-028);
  - the reparent exemption applies only when a planned parent exited and the new parent is
    pid 1;
  - exit between intent and signal → `gone`, exec → `identity_mismatch`; zombie → `gone`;
  - the event log proves the order watch → durable intent → final identity → event check →
    signal (FR-027);
  - EPERM → `denied`, ESRCH → `gone`, other errors → `error`, and independent trees continue;
  - the shared wait yields `done`, `survived` or `raced`, and SIGTERM is the only signal
    (FR-029/030);
  - a ledger failure at any write stops all further signals and exits 7;
  - randomized event sequences never signal a non-member, never use pid ≤ 0, and never send
    KILL (SC-003);
  - summary counts.
- [x] T041 [US2] Implement the engine:
  - re-observation over apply samples;
  - whole-tree pre-check and re-qualification;
  - watch registration before the table re-check;
  - the per-member sequence;
  - the root-first breadth-first order;
  - the shared wait;
  - outcomes and `apply-ended`.

  Also implement the signaller with `unix.Kill(pid>0, SIGTERM)` only. Files: internal/execute/engine.go, internal/execute/requal.go, internal/execute/signal_unix.go
- [x] T042 [US2] Update the signalling-surface guard so that, outside internal/testfixture, only internal/execute/signal_unix.go may call a kill function, and only with a positive pid. File: test/lint/nosignal_test.go
- [x] T043 [P] [US2] Write tests and implement the apply renderer (table and `agent-reaper/apply-result/v1` JSON, refusal form, redacted). Files: internal/report/apply.go, internal/report/apply_test.go
- [x] T044 [US2] Write tests and implement CLI `apply <id> --digest <hex64>`: a missing or empty `--digest` is a refusal (a `plan-refused` record, exit 5, per FR-021), not a usage error; exit codes 0/5/6/7; on non-darwin, a capability refusal recorded in the ledger. In the `plan` preview, the "apply is not available" line is replaced by the exact apply command, shown only when every category is in apply mode. Files: internal/cli/cleanup.go, internal/cli/cli_test.go, internal/report/plan.go
- [x] T045 [US2] Implement the e2e plan-content guard `mustBeFixtureOnlyPlan(t, stateDir, planID, fixturePIDs)`. It parses the plan file and fails the test before any apply if any member pid is not a fixture started by this test, or if the state dir is outside the test's temporary directory. Every apply e2e test calls it. File: test/e2e/guard_test.go
- [x] T046 [US2] Write e2e `TestApplyOrphansDecoysUntouched` (darwin; AP-2): fixture orphan tree plus decoys with `--siglog`; plan; guard; apply. Assert: orphans `done` and gone; every decoy signal log empty and every decoy alive. File: test/e2e/apply_test.go
- [x] T047 [US2] Write e2e `TestApplyExecInPlaceMismatch` (darwin; AP-3): plan an `exec-on` fixture, trigger the exec, guard, apply. Assert `identity_mismatch`, an empty signal log for the new image, and the process alive. File: test/e2e/apply_test.go
- [x] T048 [US2] Write e2e `TestApplyRefusals` (SC-005). Each of these yields exit 5 (or 7 for a ledger problem), zero signals in fixture logs, and a refusal record where the ledger is readable:
  - altered plan file;
  - expired plan (short expiry in the test policy);
  - wrong digest;
  - changed policy;
  - byte-flipped ledger; deleted ledger;
  - second apply.
  File: test/e2e/apply_test.go
- [x] T049 [US2] Write e2e `TestConcurrentApplyOneProceeds` (SC-007): two `apply` processes are started together on one state dir; exactly one gets exit 6. File: test/e2e/apply_test.go
- [x] T050 [US2] Write e2e `TestApplyKilledThenInterrupted` (SC-006): an `ignore-term` fixture with a long wait; the test SIGKILLs its own `agent-reaper apply` child mid-wait; the next `plan` writes `interrupted`; the fixture log shows exactly one TERM. File: test/e2e/apply_test.go
- [x] T051 [US2] Write e2e `TestApplyIgnoreTermSurvives`: an `ignore-term` fixture → `survived`, still alive, no KILL received. Also write `TestApplyFiftyMembersTiming` (SC-010 apply half): a 50-member fixture tree (`tree --children 49`), plan, guard, apply; elapsed time must be ≤ apply window + wait + 10 s. File: test/e2e/apply_test.go
- [x] T052 [US2] Write e2e `TestApplyRefusedOnLinux` (linux build tag): apply exits 5 with the capability reason; a `plan-refused` record exists; `doctor` reports apply as unavailable. File: test/e2e/apply_linux_test.go

## Phase 9: User Story 6 (apply part) — Runaway re-qualification (Priority: P3)

- [x] T053 [P] [US6] Write engine tests: a runaway root re-qualifies on its threshold in every apply sample, not on idleness; below every threshold → `skipped`; its descendants still meet FR-010 except idleness. File: internal/execute/engine_test.go
- [x] T054 [US6] Implement runaway re-qualification. File: internal/execute/requal.go
- [x] T055 [US6] Write e2e `TestApplyRunaway` (darwin): a `hog` fixture with a lowered threshold; plan with `--runaway`; guard; apply → `done`. File: test/e2e/apply_test.go

## Phase 10: User Story 3 (apply part) — Audit of applies (Priority: P2)

- [x] T056 [US3] Write e2e `TestAuditAfterApply` (SC-004; implemented as the ledger-sequence assertions inside `TestApplyOrphansDecoysUntouched`). The ledger reads in this order: `plan-created`, `apply-started`, one `intent` before each signal, exactly one `outcome` per member, `apply-ended` with counts. Every record names the invoking user and passes integrity checks. File: test/e2e/apply_test.go

## Phase 11: Polish for increment B

- [x] T057 [P] Write tests and implement `doctor` apply capabilities: a watcher probe on its own pid, the signalling scope (own processes, individually), and on Linux "program-replacement watching unavailable". Files: internal/doctor/doctor.go, internal/doctor/doctor_test.go
- [x] T058 [P] Write the residual identity race explanation (FR-047; research R8) and reference it from `doctor` output and from the README apply section. Files: docs/safety/process-identity.md, README.md
- [x] T059 Run the full verification and record the results under "Increment B", including macOS e2e evidence. File: specs/002-process-cleanup/verification.md

**Increment B checkpoint**: PR 2 is complete. Graceful apply only; there is no KILL path anywhere.

---

# Increment C — Escalation plans and forced termination (PR 3)

## Phase 12: User Story 5 — Deliberately escalate survivors (Priority: P3)

**Goal**: forced termination only through a separately authorized escalation plan.

**Independent Test**: `ignore-term` fixture → `survived` → escalation plan → apply → `done`; refusals when escalation is not permitted.

- [x] T060 [P] [US5] Write escalation builder tests. File: internal/plan/escalate_test.go. Cover:
  - escalation not permitted (the default) → refused;
  - source not `applied` (pending, interrupted) → refused;
  - only `survived` members are included;
  - a tree with `raced` or `identity_mismatch` → excluded;
  - a current identity that differs from the snapshot → excluded;
  - escalation of an escalation plan → refused;
  - the escalation plan gets its own id, digest and expiry and references the source plan.
- [x] T061 [US5] Implement `plan --escalate <id>` (lock, ledger verify, `escalation-created` record) and the CLI option. Files: internal/plan/escalate.go, internal/cli/cleanup.go
- [x] T062 [P] [US5] Write engine tests for forced action: SIGKILL only when `Plan.kind` is `escalation`; re-qualification is relaxed only for idleness and runaway thresholds; a member that is protected or in a non-apply category → `skipped`; identity mismatch → no signal; the full refusal matrix applies to escalation plans. File: internal/execute/engine_test.go
- [x] T063 [US5] Implement the forced action in the engine and signaller (KILL allowed only for escalation plans; the guard test from T042 still passes). Files: internal/execute/engine.go, internal/execute/signal_unix.go
- [x] T064 [US5] Write e2e `TestEscalateSurvivor` (darwin). An `ignore-term` fixture plus a decoy; plan; guard; apply → `survived`; `plan --escalate`; guard; apply → `done`. The decoy log shows no signals. Escalation is refused when the category disallows it or the source plan is interrupted. File: test/e2e/escalate_test.go
- [x] T065 Document escalation in the README and record verification under "Increment C". Files: README.md, specs/002-process-cleanup/verification.md

---

# Aggregate whole-feature acceptance (after A, B and C are merged)

- [x] T066 On merged `main`, run:
  - the full CI on the merge commit;
  - the quickstart table on macOS;
  - the walk of SC-001…SC-010 with evidence;
  - a read-only live `plan` on the development host with default policy (no plan saved;
    protected services listed). Never run `apply` on the host.

  Record the results in specs/002-process-cleanup/verification.md. Only then close issue #2.
- [x] T067 Close the SC-001 evidence gap found by the T066 walk: no test planned a headless-browser
  tree. Add `TestAllCategoriesPlanGenuineOrphanTrees` (all three categories in plan mode → agent
  helper, browser-with-child and dev-server trees each planned under their own category). File:
  internal/plan/builder_test.go

---

## Delivery Breakdown (mirrors plan.md)

| Increment | PR | Base | Tasks | Requirements | Independent acceptance | Rollback |
| --- | --- | --- | --- | --- | --- | --- |
| A — read-only plans, ledger, audit | 1 | `main` @ 097d3d0 | T001–T032 | FR-001…FR-019, FR-022, FR-023, FR-035…FR-037, FR-038 (plan creation), FR-039…FR-044 (state/durable), FR-046; SC-001 (preview), SC-008, SC-009, SC-010 (plan) | CI green on exact head; T002 proves no kill path; `plan` never signals even with apply mode | revert PR 1; state files inert |
| B — revalidated graceful apply | 2 | `main` after PR 1 | T033–T059 | FR-020, FR-021, FR-024…FR-032, FR-038 (apply), FR-044 (apply), FR-045, FR-047; SC-001…SC-007, SC-010 | CI green on exact head; AP-2/AP-3 e2e on macOS; no KILL path | revert PR 2; plans become preview-only |
| C — escalation | 3 | `main` after PR 2 | T060–T065 | FR-033, FR-034; US5; SC-003 (forced only via escalation), SC-004/SC-005 for escalation | CI green on exact head; US5 e2e on macOS | revert PR 3; survivors only reported |
| Aggregate | 4 (docs + test) | `main` after PR 3 | T066, T067 | SC-001…SC-010 together | verification.md walk; then close #2 | n/a |

Each PR references #2 without a closing keyword, and needs required CI on its exact head plus
an independent full review loop before merge.

## Dependencies & Execution Order

- Increment A: T001 and T002 come first. Phase 2 (T003–T014) blocks every story. The test task
  of each pair precedes its implementation (T003→T004, T005→T006, T007→T008, T009→T010,
  T011→T012, T013→T014). US1 (T015–T021) comes before US4 (T022–T023), which reuses the
  builder; US3 (T024–T026) can run in parallel with US4; US6-plan (T027–T029) needs T016 and
  T014. Polish (T030–T032) comes last.
- Increment B needs PR 1 merged. Order: T033, then T034→T035 and T036→T037 (parallel), then
  T038→T039, then T040→T041, then T042–T044, then T045, then e2e T046–T052, then T053–T056, then
  polish T057–T059.
- Increment C needs PR 2 merged. Order: T060→T061, then T062→T063, then T064, then T065.
- T066 needs all three PRs merged.

## Parallel Examples

- Phase 2 tests in parallel: T003, T005, T007, T009, T011, T013 (separate packages).
- US1: T015 and T018 in parallel (builder vs renderer), then T016, T017, T019 in order.
- Increment B: T034 and T036 in parallel, and T043 in parallel with T040/T041.

## Implementation Strategy

1. MVP = increment A through US1 (T001–T021). This alone gives evidence-backed, digest-stable
   cleanup previews.
2. Finish increment A (US4, US3, US6-plan, polish) → PR 1 → CI and review → merge.
3. Increment B → PR 2 → CI (including macOS e2e) and review → merge.
4. Increment C → PR 3 → CI and review → merge.
5. T066 aggregate acceptance → close #2.
