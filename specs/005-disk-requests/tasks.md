# Tasks: Accountable disk requests

## Phase 1 — Setup

- [x] T001 Draft I–II amendment in .specify/memory/constitution.md and align docs/plans/agent-reaper-product-plan.md and docs/spec-kit-feature-roadmap.md (FR-002,005).

## Phase 2 — Foundation

- [x] T002 Check F03 view and provider availability in specs/005-disk-requests/research.md (FR-001,003–005).

## Phase 3 — US1 preview

- [x] T003 [US1] Test threshold traces and isolated read-only output in internal/hygiene/preview_test.go and internal/cli/preview_test.go (FR-001,010).
- [x] T004 [US1] Render provisional F03 evidence and operator fallback in internal/hygiene/preview.go and internal/cli/{cli,monitor}.go per contracts/cli.md (FR-001–005,009).
- [x] T005 [US1] Update README.md, VERSION, CHANGELOG.md and docs/decisions/decision-register.md and run project gates (FR-010).

## Phase 4 — US2 and US3 decisions

- [x] T006 [US2] Test attribution, route refusal and ordered response decisions per data-model.md Reply.sequence in internal/hygiene/request_test.go then implement in request.go (FR-003–007,010).
- [x] T007 [US3] Test independent measurement and false claims per data-model.md Measurement.identity in internal/hygiene/request_test.go then implement in request.go (FR-008–010).

## Phase 5 — Integrated lifecycle

- [ ] T008 [US2] Test crash, retention, replay, full disk and hostile paths before implementing data-model.md Storage.snapshot and Request.key reservations and audit in internal/state and internal/audit (FR-002,006,007,010).
- [ ] T009 [US2] Test unavailable helpers, identity races and delivery failures before wiring accepted F05/F09/F08 evidence and authenticated route per data-model.md Delivery.payload in internal/hygiene and internal/cli. Require F06 for builds and worktrees (FR-001,003–007,010).
- [ ] T010 [US3] Test restart, device changes across partial recovery and independent rescan. Require stable identity, FR-001 persistence and FR-009 recovery checks before enabling contact in internal/hygiene and internal/cli. Verify deadlines and escalation per spec.md (FR-001–010).

## Phase 6 — Polish

- [ ] T011 Verify SC-001–006 on merged main, update README.md and record aggregate evidence in specs/005-disk-requests/verification.md (FR-001–020).

## Dependencies and execution order

Follow plan.md A–D in order. T001 and T002 are independent. Within T003 the CLI
and pressure fixtures can run in parallel. T006–007 may accompany A as isolated
decisions. T008 requires accepted governance and a stable candidate identity contract.
T009–010 require accepted providers. Keep every external effect absent until T010.
Repeat local gates and independent review with exact-head CI for every increment.

## Phase 7: Convergence

- [ ] T012 [US2] CRITICAL — Complete C/T008 in internal/state and internal/audit. Prove one durable reservation across crash, retry and concurrency per FR-002 and FR-006 (missing).
- [ ] T013 [US2] CRITICAL — Complete C/T009 in internal/hygiene and internal/cli. Verify accepted providers, exact authorization and authenticated recipient binding per FR-003–007 (missing).
- [ ] T014 [US3] HIGH — Complete C/T010 in internal/hygiene. Prove device continuity through remounts, downgrades and truncated history. Require confirmed persistence before contact, independent measurements, deadlines and fresh recorded F03 recovery before closure per FR-001 and FR-007–009 (pending).
- [ ] T015 HIGH — Rerun A/T005 on a fixture-capable host, add outstanding C negative tests and record D/T011 results in verification.md per FR-010 and SC-001–003 (partial).

## Phase 8 — E after A/B, independent of gated C

- [x] T016 [US1] Test then implement native inventory and coverage per data-model.md Sweep.bounds in internal/hygiene/sweep{,_test}.go (FR-002,010,011).
- [x] T017 [US2] Test and implement attribution and recommendations per data-model.md Attribution.sources in internal/hygiene/review{,_test}.go (FR-003–005,013).
- [x] T018 [US2] [US3] Test then wire triggers, approval, local responses and independent comparison per data-model.md Review.id in internal/cli/sweep{,_test}.go and internal/hygiene/review.go (FR-007–009,012,014).
- [ ] T019 Verify SC-004 with fixtures and project gates, update README.md, VERSION, CHANGELOG.md, docs/decisions/decision-register.md and verification.md (FR-010–014).

Execute in order. T012–015 track gaps in T008–011. None is cleared by E.

T016–018 passed the local fixtures in verification.md. T019 has local
SC-004 evidence and documentation, with the full race gate outstanding.
The complete suite includes real host collectors outside this verification scope.
Independent review, exact-head CI and integrated acceptance remain pending.

## Phase 9, F on 7cd8f1d after E

- [x] T020 [US1] Test and implement fair slices, deadlines, pacing and pass revalidation per data-model.md Checkpoint.cursor in internal/hygiene/incremental{,_test}.go (FR-015–016).
- [x] T021 [US1] Test and wire bounded JSON restart and isolation per data-model.md Checkpoint.cursor in internal/cli/sweep{,_test}.go (FR-015–017).
- [ ] T022 [US1] Document custody and limits in README.md, VERSION, CHANGELOG.md, the decision register and feature docs. Record SC-005 fixtures and project gates in verification.md (FR-015–017).

Run in order. Accept F independently on SC-005, review and exact-head CI.
Rollback and aggregate D follow plan.md. C and E gates remain open.

## Phase 10, G on main 4a705ed after F

- [x] T023 [US1] Test then implement rolling comparisons and recorded deduplication in internal/monitor (FR-018).
- [x] T024 [US1] Test bounded private scope sampling and signed evidence with partial and overlapping roots in internal/policy, internal/hygiene, internal/cli and internal/monitor (FR-019–020).
- [x] T025 [US1] Test then expose watch text and JSON alerts in internal/report (FR-018–020).
- [ ] T026 [US1] Update VERSION, README.md, CHANGELOG.md, decision register and feature docs. Record SC-006 and project gates in verification.md (FR-018–020).

Run in order. G needs no C provider. Revert G and its policy settings
independently. Require review and exact-head CI. Include SC-006 in D/T011.

## Phase 11, H after G on 66f1ed1

- [x] T027 [US1] Record ADR 0003, decision register and .specify/memory/constitution.md exception for FR-021.
- [x] T028 [US1] Test then implement private storage in internal/timeline/store.go and internal/timeline/sqlite.go per data-model.md Timeline.bounds (FR-021).
- [x] T029 [US1] Test then implement descriptor checks, file changes and independent retries in internal/timeline, internal/hygiene/sweep.go and internal/cli/monitor.go per data-model.md Task.identity and Observation.scope (FR-022–023).
- [x] T030 [US1] Test and wire watch, text and JSON queries in internal/cli, internal/report and internal/timeline per data-model.md Incident.window (FR-024).
- [ ] T031 [US1] Update README.md, CHANGELOG.md and VERSION. Record SC-007 and project gates in verification.md (FR-021–024).

Follow plan.md H in order. Storage and worker fixtures are independent.
Keep effects and controls together. Aggregate acceptance stays with D.

T027–030 have local SC-007 evidence in verification.md. T031 has source
and documentation updates. Full race and delivery gates remain open.
