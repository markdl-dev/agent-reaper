# Specification Quality Checklist: Process Cleanup Plans with Revalidated Execution and Audit

**Purpose**: Validate specification completeness and quality before proceeding to planning
**Created**: 2026-11-29
**Feature**: [spec.md](../spec.md)

## Content Quality

- [x] No implementation details (languages, frameworks, APIs)
- [x] Focused on user value and business needs
- [x] Written for non-technical stakeholders
- [x] All mandatory sections completed

## Requirement Completeness

- [x] No [NEEDS CLARIFICATION] markers remain
- [x] Requirements are testable and unambiguous
- [x] Success criteria are measurable
- [x] Success criteria are technology-agnostic (no implementation details)
- [x] All acceptance scenarios are defined
- [x] Edge cases are identified
- [x] Scope is clearly bounded
- [x] Dependencies and assumptions identified

## Feature Readiness

- [x] All functional requirements have clear acceptance criteria
- [x] User scenarios cover primary flows
- [x] Feature meets measurable outcomes defined in Success Criteria
- [x] No implementation details leak into specification

## Notes

- Iteration 1 (2026-11-29): an independent fresh-context review of draft v1 found 4 must-fix
  items: runaway members could never re-qualify at apply; trees could be executed partially;
  single-use depended on a ledger that could fail open; SC-010 conflicted with serial durable
  waits. It also found 10 should-fix items (outcome mapping, reparenting exemption, pre-signal
  ordering, status lifecycle, lock release, "eligible descendants" wording, per-member category
  gating, fail-closed descendants, coverage of ambiguous/browser/dev-server/supervised fixtures
  and audit "who", and an out-of-scope G1 change) and 4 optional ones. All were resolved in
  iteration 2: FR-006/007, FR-010…FR-013, FR-017, FR-021, FR-022, FR-024…FR-030, FR-033,
  FR-034, FR-036…FR-041, SC-001…SC-005, and US2/US3/US5/US6 scenarios. The G1 change is now
  only a note for F08.
- Command names (`plan`, `plan show`, `plan list`, `plan --only/--runaway/--escalate`, `apply`,
  `audit`) and the category/mode vocabulary are accepted product constraints from the roadmap
  and PP D-7/U29, not implementation choices. Signal names are described behaviourally
  (graceful stop request / forced termination).
- Research-derived decisions (repeated-window idleness, watch-before-revalidate, no automatic
  forced termination, no group signals, durable write-ahead audit, no foreign-lock probing,
  documented residual race) are recorded as constraints with provenance. The delivery note is
  advisory planning input only.
- Coverage vs roadmap F02:
  - Plan model, persistence, expiry and digest → FR-001…FR-008.
  - Modes → FR-016…FR-019.
  - Authorization → FR-020, FR-021.
  - State lock → FR-022, FR-023.
  - Revalidation → FR-024…FR-028.
  - Executor → FR-029…FR-032.
  - Escalation → FR-033, FR-034.
  - Audit ledger and command → FR-035…FR-041.
  - Runaway → FR-013…FR-015.
  - Fixtures → SC-001, SC-002 and Assumptions.
  - Exclusions → FR-046 and Assumptions.
  - Completion conditions → AP-2 (SC-001), AP-3 (SC-002), protected/ambiguous untouched
    (SC-001, SC-003), audit of every action and skip (SC-004).
- Hazards:
  - H03 → FR-009, FR-013.
  - H04 → FR-029, FR-011.
  - H06 → FR-025, FR-027, FR-034.
  - H23 → FR-028.
  - H24 → FR-020.
- Upstream items:
  - U10 "no issue comments" → FR-046.
  - U29 → FR-016.
- Cross-cutting constraints:
  - CC-1 → FR-042.
  - CC-2 → FR-024…FR-028.
  - CC-3 → FR-010, FR-013.
  - CC-4 → FR-011.
  - CC-5 → FR-036.
  - CC-6 → FR-046.
  - CC-7 → FR-043.
  - CC-9 → FR-046.
  - CC-11 → FR-022.
  - CC-8, CC-10 and CC-12 are planning-level constraints (plan.md).
