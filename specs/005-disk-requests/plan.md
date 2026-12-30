# Implementation Plan: Accountable disk requests

## Summary

Deliver a read-only pressure preview first. Exercise decisions without effects before
connecting any providers. Keep the amendment with or ahead of its first use.

## Delivery correction (DR-026)

A displays current available bytes, sample quality and provisional F03 events.
F03 resets the tier start time on partial recovery. Its bounded display history
cannot establish that an incident began on the current volume. A separate evaluator
in preview would duplicate F03 without providing that evidence. Use ordinary status
history and leave persistence and lineage unavailable.

C owns FR-001 and FR-009 continuity and recovery. Before enabling any contact,
T008–T010 must establish stable volume identity across recorded tier changes,
require fresh continuous pressure for the configured persistence interval and
enforce fresh F03 recovery before closure. Keep unknowns operator-only. Test
remounts, missing records, restarts and partial recovery in C.

## Technical Context

Go 1.25, existing dependencies, macOS arm64/amd64 and partial Linux amd64.
Use the F03 sample budget, history limits and configured filesystem list. No new daemon.
Run focused fixture tests and the full CLAUDE.md suite per increment.

## Constitution Check

Before and after design, I–II allow previews. The proposed 1.5.0 exception must land
before or with any state or contact. No deletion or changes to the plan engine.
III–IV require positive fresh evidence and protection checks. V–VI require operator
opt-in, bounded delivery and redaction. VII requires serialized durable audit before
contact and outcomes for skips and sends. VIII has no dashboard change. IX requires
negative fixtures first. X uses existing packages. No deviations. Effects blocked
pending accepted providers and audit support.

## Project Structure

### Documentation (this feature)

See research.md, data-model.md, contracts/cli.md, quickstart.md and tasks.md.

### Source Code (repository root)

internal/cli dispatches, internal/monitor supplies F03 views, internal/hygiene owns
preview and request decisions. Future storage uses internal/state and internal/audit.

## Delivery and rollback

Each row starts from main including the preceding merged row. Each needs independent
review and CI on its exact head. Revert each change in reverse order, disabling delivery
first and preserving records and audit. Never replay pending sends on downgrade.

| Increment | Tasks | Requirements | Acceptance |
|---|---|---|---|
| A governance and preview | T001–T005 | FR-001–005,009–010 preview only | US1 trace and no-write tests, missing providers explicit |
| B isolated decisions | T006–T007 | FR-003–010 decision rules only | adversarial US2/3 fixtures, no transport |
| C durable workflow | T008–T010, T012–T014 | FR-001–010 integration | restart, contention, capacity, authenticated end-to-end tests |
| D aggregate | T011 | FR-001–010 | SC-001–003 together on integrated main |

## Complexity Tracking

No new dependencies. A and B can be reviewed together. C must keep effects disabled
until all safety and audit controls are present. Only D can close issue 43.

## E — Read-only extension before C

Base main with A/B. T016–T019 cover FR-011–014 and SC-004 in one independently
reviewable increment. Use x/sys descriptor-relative traversal in internal/hygiene,
foreground orchestration in internal/cli and no changes to watch or state.
Run mixed-tree, budget, evidence, response and rescan fixtures plus project gates.
Revert E independently. Include SC-004 in D after C, with the same review and CI.
I–II and VII allow only in-memory observation here. III–VI keep uncertain evidence
local and private. VIII–X remain as above. No exception or provider activation.
