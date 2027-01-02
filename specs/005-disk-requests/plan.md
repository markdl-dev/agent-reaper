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

A through D follow the order below on main. E, F and G have separate bases below. Each needs independent
review and CI on its exact head. Revert each change in reverse order, disabling delivery
first and preserving records and audit. Never replay pending sends on downgrade.

| Increment | Tasks | Requirements | Acceptance |
|---|---|---|---|
| A governance and preview | T001–T005 | FR-001–005,009–010 preview only | US1 trace and no-write tests, missing providers explicit |
| B isolated decisions | T006–T007 | FR-003–010 decision rules only | adversarial US2/3 fixtures, no transport |
| C durable workflow | T008–T010, T012–T014 | FR-001–010 integration | restart, contention, capacity, authenticated end-to-end tests |
| D aggregate | T011 | FR-001–020 | SC-001–006 together on integrated main |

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

## F after E, independent of C

Base 7cd8f1d. T020–022 cover FR-015–017 and SC-005. Use a rotating share
of entry attempts and a stack of directory pages in internal/hygiene.
Verify hashed components on restart. Recheck files on each fresh pass
and separate historical totals from current observations. Directory
timestamps alone miss file edits.
Bound stalled workers and discard late results. internal/cli handles JSON
and operator input. Test SC-005 before review and exact-head CI. Revert F
alone and discard tokens. Include SC-005 in D with SC-001–004.

I–II and VII allow observation without state or audit writes. III–VI require
fresh descriptor checks, redaction and bounded opt-in work. VIII has no
dashboard change. IX uses disposable negative tests. X needs no dependency.
No deviation or provider change.

## G after F, independent of C

Base main 4a705ed. T023–026 cover FR-018–020 and SC-006. Use F03 available
bytes, freshness and serialized history in internal/monitor. Keep a separate
loss signal so free-space recovery rules stay intact. internal/cli samples
up to eight explicit directory scopes with the E walker before recording.
The hourly minimum for growth targets cannot supply paired observations.
Compare complete matching scopes only. Credit at most the largest positive
change as an estimate because roots can alias. Host swap use has no volume
mapping. internal/report renders the evidence.

Store each alert ID and device in the crossing sample. On append error,
check the exact line under the same lock before returning any alert.
Test alternating watchers with a continuous drop beyond 30 minutes
and with a replacement sample at the same time.

I–II and VII permit only existing watch history writes under lock. III–IV
require identity checks and no actions. V–VI limit scope, cost and stored
metadata. VIII leaves the dashboard alone. IX uses synthetic negatives.
X reuses E and F03. No deviation. Accept on SC-006, project gates, independent
review and exact-head CI. Revert G alone and remove its optional policy
entries. Keep old history readable with additive sample fields. D/T011
must include SC-004–006 alongside SC-001–003 before closing #43.

## H after G on 66f1ed1

One change covers T027–031, FR-021–024 and SC-007. Keep #55 intact.
Use a private timeline package, pass metadata out of the existing walker
and add the CLI only with custody and negative fixtures in place.
Query by recorded ID across restarts. Keep process claims separate from
observed facts. Test independent stalled roots and a controlled child
before accepting the join. Test directory and file swaps, damaged rows,
mode changes and rollback against the G reader's kind list. Exercise
both deadlines with stalled I/O, validate references before pruning
and check gaps between the loss baseline and crossing. Replace the
state directory between walks, during a walk and during the capacity
check before locking. Test an extra SQLite page, conflicting links to
one file and a growing file moved between overlapping scopes in both
policy orders. Move an inode into a recovering slot and reverse the
order of overlapping measurements. Simulate two bind mounts of one
root and replace one mount. Replace the held lock and damage each
image during sync. Simulate a drop in available space on each mount
after serialization. Move a file into another root, add a hard link
and move it back. Close a descriptor between two task claims on the
same process. Check stored gaps, duplicate incident IDs, the 2 GiB
boundary and the exact drop in available bytes before expiry.
Stall a walk after it sees a moved file. Simulate a bind mount of each
recorder directory and replace each during a walk. Test per-slot
allocation sums near the integer limit and scope gaps without a
frame summary. Add and drop slots between readings, including aliases.
Reverse two conflicting readings at the same timestamp. Check a
task file that loses privacy during the read and a valid database
with mode 0644. Have two declared processes hold the same file open
for writing and check the incident after readback. Fail a later
descriptor lookup for each process in turn. Check device IDs on
both sides of bit 31. Simulate file bind mounts with unchanged inode
and link count. Query an alert on the 65th device and test a sample
with 65 simultaneous crossings.
Check current alert labels and sweep help when commands share an
invalid argument. Test boot changes on both sides of a descriptor read,
a missed observation, a failed alias and a closed output pipe.
Revert H alone and remove the new policy
entries. Leave private data in place.
Requires independent review and CI on the exact head. D/T011 includes
SC-007 and FR-021–024. No dependency on C and no provider activation.

Constitution check before and after design: I–II need amendment 1.6.0
with H. III–IV allow no actions. V–VI require bounded local helpers
and a closed metadata format. VII retains the state lock and leaves
audit alone. VIII has no dashboard changes. IX requires hostile fixtures.
X and the database restriction limit SQLite use to the optional timeline.
ADR 0003 explains the pinned Go driver and memory accounting. No other
exception.
