---

description: "Task list for F01 read-only agent process inventory"
---

# Tasks: Read-only Agent Process Inventory and Explanation

**Input**: Design documents from `/specs/001-process-inventory/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/

**Tests**: Required by constitution Principle IX (test-first safety); test tasks precede
the implementation they cover within each phase.

**Organization**: Tasks are grouped by user story.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup (Shared Infrastructure)

- [X] T001 Initialize Go module `github.com/markdl-dev/agent-reaper` (go 1.25.0, deps x/sys v0.44.0, BurntSushi/toml v1.6.0) in go.mod
- [X] T002 Create package skeleton per plan (cmd/agent-reaper/main.go, internal/{cli,proc,classify,policy,redact,report,doctor,paths,taxonomy,testfixture}/, test/e2e/; package docs live in each package's main file rather than doc.go)
- [X] T003 [P] Add CI workflow (gofmt, vet, staticcheck v0.7.0, race tests on ubuntu + macos, cross builds darwin/arm64, darwin/amd64, linux/amd64) in .github/workflows/ci.yml
- [X] T004 [P] Add Makefile targets (build, test, lint, cross) in Makefile

---

## Phase 2: Foundational (Blocking Prerequisites)

- [X] T005 [P] Write redaction tests (secret flags, NAME=value, URL userinfo, bearer, token prefixes, JWT, high-entropy, home path, non-UTF-8, truncation) in internal/redact/redact_test.go
- [X] T006 [P] Implement redaction per research R8 in internal/redact/redact.go (data-model.md Observation.Argv)
- [X] T007 [P] Define Identity/Observation/Snapshot types and Collector interface in internal/proc/model.go (data-model.md Identity.PID, Identity.StartTime, Identity.UID, Identity.Executable, Observation.State, Observation.RSSKiB, Observation.CPUPercent, Observation.EnvKeys, Observation.EnvIDs, Observation.DetailsReadable)
- [X] T008 Implement procargs2 parser (exe, argv, env split; env values kept only for allowlist `XPC_SERVICE_NAME`) with tests in internal/proc/procargs.go and internal/proc/procargs_test.go (data-model.md Observation.EnvIDs)
- [X] T009 Implement darwin collector (sysctl table, procargs2 same-user, bracketing identity re-read, ps sampler with timeout, launchctl list service map) in internal/proc/collector_darwin.go, internal/proc/sampler.go, internal/proc/service_darwin.go
- [X] T010 [P] Implement linux /proc collector (stat, cmdline, environ keys, status uid, cputime sampling) in internal/proc/collector_linux.go
- [X] T011 [P] Implement fake collector for unit tests in internal/proc/fake.go
- [X] T012 Implement fixture process helper (modes: sleep, busy, spawn-detached-child, set env markers, set argv decoy text, report pid/start) and test harness utilities in internal/testfixture/
- [X] T013 Integration test: real collector sees fixture identity, argv (redacted), env keys, detects identity change for exited fixture in internal/proc/collector_integration_test.go
- [X] T014 [P] Implement config/state path resolution in internal/paths/paths.go with tests

**Checkpoint**: snapshot collection works on darwin and linux.

---

## Phase 3: User Story 1 - See agent processes and verdicts (Priority: P1) 🎯 MVP

**Goal**: `scan` lists agent processes with harness, role, lineage, activity and verdict.

**Independent Test**: fixture suite verdicts + no side effects (SC-002, SC-004).

- [X] T015 [P] [US1] Write recognition rule tests (executable, interpreter script, launcher package, browser flags, env marker keys, ancestry inheritance, argv decoy text never matches) in internal/classify/recognize_test.go
- [X] T016 [US1] Implement recognition rules per research R4 in internal/classify/recognize.go (data-model.md Recognition.Harness, Recognition.Role)
- [X] T017 [P] [US1] Write verdict engine tests for decision order 1–10 incl. supervised-child, orphan-tree, service-managed, young, busy, tty, other-user, self in internal/classify/verdict_test.go
- [X] T018 [US1] Implement verdict engine with evidence/missing evidence per data-model.md decision order in internal/classify/verdict.go (data-model.md Verdict.Value, Verdict.Reason, Verdict.Evidence, Verdict.Missing, Verdict.TreeRoot, Evidence.Code, Evidence.Effect)
- [X] T019 [US1] Implement built-in protected classes and default policy in internal/policy/policy.go and internal/taxonomy/taxonomy.go (data-model.md Policy.sampling.window, Policy.sampling.idle_cpu_percent, Policy.classify.grace_period)
- [X] T020 [P] [US1] Implement table and JSON v1 rendering per contracts/scan-output.schema.json in internal/report/
- [X] T021 [US1] Implement CLI wiring (`scan`, global flags, exit codes) per contracts/cli.md in internal/cli/ and cmd/agent-reaper/main.go
- [X] T022 [US1] E2E: build binary, spawn genuine orphan + decoys, assert verdicts (genuine orphan = `orphan-candidate` on darwin, `unknown` on linux), JSON schema validity, no planted secret in any output, no signals and no file changes in test/e2e/scan_test.go

**Checkpoint**: MVP — read-only scan works.

---

## Phase 4: User Story 2 - Explain a verdict (Priority: P1)

- [X] T023 [P] [US2] Write explain tests (ancestry chain, unknown with missing reasons, gone pid, identity changed, protection rule shown) in internal/cli/cli_test.go and test/e2e/more_test.go
- [X] T024 [US2] Implement `explain <pid>` with ancestry and exit code 3 handling in internal/cli/cli.go and internal/report/explain.go
- [X] T025 [US2] E2E explain for each fixture in test/e2e/more_test.go

---

## Phase 5: User Story 3 - Operator policy (Priority: P2)

- [X] T026 [P] [US3] Write policy loader tests (missing file defaults, protect rules, overrides with reasons, unknown keys, bad types, out-of-bounds, unreadable file, non-overridable classes) in internal/policy/policy_test.go
- [X] T027 [US3] Implement strict TOML policy loader per contracts/policy.md in internal/policy/policy.go (data-model.md Policy.protect, Policy.override, Policy.version)
- [X] T028 [US3] Apply operator rules and overrides in verdict engine and show override banner in table/JSON in internal/classify/verdict.go and internal/report/
- [X] T029 [US3] Test that defaults contain no host-specific PIDs/paths/hosts (FR-017) in internal/policy/policy_test.go
- [X] T030 [US3] E2E policy scenarios (protect fixture, override banner, malformed policy exit 4) in test/e2e/more_test.go

---

## Phase 6: User Story 4 - Doctor (Priority: P3)

- [X] T031 [P] [US4] Write doctor tests with injected probes in internal/doctor/doctor_test.go
- [X] T032 [US4] Implement capability checks per contracts/cli.md (process table, own/other details, sampling, service manager, privacy folders read-probe without listing contents, helpers, config/state dirs + permissions, platform) in internal/doctor/doctor.go
- [X] T033 [US4] Wire `doctor` command and E2E (no writes) in internal/cli/cli.go and test/e2e/more_test.go

---

## Phase 7: Polish & Cross-Cutting Concerns

- [X] T034 Performance check: scan on development host with ≥700 processes under 5 s; record timing in specs/001-process-inventory/verification.md
- [X] T035 Live read-only verification on development host (doctor, scan, scan --json, explain) with redacted captured output summary in specs/001-process-inventory/verification.md (SC-006)
- [X] T036 [P] Update README.md with build and F01 usage
- [X] T037 Run full CI-equivalent locally (gofmt, vet, staticcheck, race tests, cross builds) and record results in specs/001-process-inventory/verification.md

---

## Dependencies & Execution Order

- Setup (T001–T004) → Foundational (T005–T014) → US1 (T015–T022) → US2, US3, US4 (each
  depends on US1's engine; US2/US3/US4 independent of each other) → Polish.
- Within phases: tests before implementation; [P] tasks touch distinct files.

## Parallel Examples

- Foundational: T005 + T007 + T010 + T011 + T014 in parallel.
- US1: T015 + T017 + T020 in parallel, then T016 → T018 → T021 → T022.

## Implementation Strategy

MVP = Phases 1–3 (read-only scan). Then explain (US2), policy (US3), doctor (US4), polish.
All within one PR for issue #1.

## Phase 8: Convergence

- [X] T038 Protect attached agent subprocesses and helpers whose nearest agent ancestor (session, gateway or subprocess) is alive, alongside MCP servers, in internal/classify/verdict.go with tests per FR-012 (partial)
