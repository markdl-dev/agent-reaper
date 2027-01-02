# Feature Specification: Accountable disk requests

**Feature** F12 · **Created** 2026-12-30 · **Status** Draft
[Issue 43](https://github.com/markdl-dev/agent-reaper/issues/43), outcome, recommended scope,
dependencies and acceptance bullets 1–10 map in order to FR-001–010 here.
The delivery note advises preview before effects. Roadmap CC-1 through CC-12 apply.

## User Scenarios & Testing

### User Story 1 - Inspect pressure (Priority: P1)

An operator needs to know which filesystem needs attention even without any installed route.
Independent test given a recorded warning and missing inventory, when previewed, then show
pressure, unavailable evidence and manual follow-up without writing or contacting anyone.
Given unreadable history, show uncertainty. This is the safe entry point.

### User Story 2 - Ask the right owner (Priority: P1)

Given sustained pressure and an eligible artifact, when the operator reviews and authorizes
a request, only its verified owner receives a request to review, preserve work and propose
cleanup. Independent test with two sessions under one account must select the proven owner
or withhold the request. A repeated invocation must show the existing request.
This avoids losing work or disclosing another project's details.

### User Story 3 - Verify the outcome (Priority: P1)

Given an outstanding request, when the owner claims completion, independently measure both
the candidate and filesystem. Test separately with a claimed deletion and no space gain.
Show the discrepancy and escalate persistent pressure. This prevents false closure.

### Edge Cases

Clock rollback, interrupted writes, changed mounts, reused identities, partial scans,
unavailable helpers and spoofed or late replies leave uncertainty visible to the operator.
A worsening tier must reach the operator even during a reminder cooldown.

## Requirements

### Functional Requirements

- FR-001 Use F03 warning, critical and recovery events, current tiers, thresholds, persistence
  interval, recovery margin, clear samples and cooldown. Require continuous fresh pressure over
  persistence for contact. Missing or stale evidence cannot clear an incident or permit contact.
- FR-002 Bound observation and storage by time, entries and size. Retain closed records for
  14 days and at least the cooldown. At capacity or on storage error report degraded state,
  preserve unresolved records and halt delivery without repair.
- FR-003 Show confidence and supporting evidence. Require unique fresh project/session records
  corroborated by process identity and working-directory or handle history. Shared, stale,
  absent or conflicting evidence means unknown and operator only. UID alone never qualifies.
- FR-004 Recheck ownership, identity, quiet period, use and protection before every proposal
  and send. Exclude active sessions/builds, open handles, links, foreign ownership, protected
  roots, backups, volumes, Git metadata and dirty, untracked, unpushed, locked or unintegrated
  work. Age, name and urgency never suffice. Refuse unreadable evidence.
- FR-005 Require explicit authorization of the exact preview and authenticated configured owner
  destination. Send only bounded redacted evidence and a request to review and preserve work.
  No route means operator report. No commands, terminal input, issue comments, automatic harness
  actions, scheduler installation or deletion. Any later cleanup requires its own persisted
  exact plan, operator approval and fresh revalidation.
- FR-006 Persist correlation, cooldown and reservation before dispatch. Deduplicate by incident,
  filesystem, candidate identity and owner across retries, concurrent runs and restarts.
  Uncertain sends require operator review. Never resend automatically.
- FR-007 Record times, reason, deadline and delivered, acknowledged, deferred, refused,
  completion-claimed, verified or unresolved state. Authenticate recipient and correlation.
  Reject duplicate, stale, spoofed and out-of-order replies. Neither receipt nor reply grants
  authority. Escalate refusal and expiry. Deferral cannot extend the deadline.
- FR-008 Timestamp independent before/after measurements of allocated and available bytes on
  the same filesystem. Separate estimate, confirmed removals, quarantine and signed free-space
  change. Credit no same-volume move. Report uncertainty from open-deleted files, snapshots,
  hardlinks, shared extents and concurrent writers. Never infer causality from a change.
- FR-009 Only fresh F03 recovery after pressure can close the incident. Verify a request only
  with independent evidence of target reduction and space gain. Claims alone prove neither.
  Report ongoing pressure, insufficient recovery, failed delivery, expired attribution or
  missing evidence with a concrete operator action. Keep unresolved requests visible even
  when pressure clears.
- FR-010 Prove all scenarios on disposable fixtures including threshold boundaries, flapping,
  restart, replacement and symlink races, full disk and the negative cases above. Previews
  must leave files, processes and delivery counts unchanged.

### Key Entities

A filesystem incident groups requests. Each request links one owner and candidate to a
deadline, evidence, responses and measurements. Operator reports include withheld reasons.

## Success Criteria

### Measurable Outcomes

- SC-001 All pressure traces match F03 and every unavailable source is visible (US1).
- SC-002 Zero unauthorized sends or workload changes and at most one delivery per request
  across the entire retry and failure matrix (US2).
- SC-003 Every false claim stays unverified. Every timeout and refusal yields operator
  follow-up. All closures have fresh recovery evidence (US3).

## Assumptions

Use a one-hour response deadline and operator-visible escalation on the next explicit check.
No background guarantee. F05 supplies candidate safety, F06 gates worktrees and builds,
F09 supplies attribution and F08 supplies delivery. Each remains unavailable until accepted
and verified. No new credentials. Transport requiring an account needs separate approval.

## Approved extension to #43

- FR-011 (US1) Inventory ordinary and agent-related usage across explicit roots or
  system scope using native metadata. Show volume capacity, available space,
  logical and allocated file totals, ranked contributors and all coverage gaps.
  Bound elapsed time, traversal, output and depth. Skip links and mount crossings.
- FR-012 (US1) Keep watch lightweight. Offer manual, periodic and low-space
  sweeps in a separate foreground command with configurable limits.
- FR-013 (US2) Separate usage hints from evidence for agent, project and session.
  Expose confidence and unknowns without raw paths. Offer local review guidance.
- FR-014 (US2/3) Require exact approval for an in-memory operator review request.
  Bind local acknowledgement and claim to that review. Independently rescan and
  report signed changes and uncertainty. Local input cannot authenticate an owner,
  verify deletion, close an incident or grant cleanup authority.

SC-004 Disposable mixed trees, hostile links, exhausted budgets, pressure traces,
wrong approvals and false claims show coverage and unresolved outcomes with zero
writes, sends or workload actions.

## Increment F for US1

- FR-015 Let operators opt into a bounded foreground slice and carry progress
  between invocations. Share new work fairly across explicit or system roots.
  Limit directory waits and let operators slow traversal. Preserve E defaults.
- FR-016 Keep historical observations separate from this call. Remeasure
  files on later passes, including nested edits. Reject stale continuations.
  Count each file at most once per root per pass. Preserve exclusions on
  restart. Distinguish pending work, skips, permission failures, other
  errors and timeouts. Never present a gap as full coverage.
- FR-017 Bound and validate operator input. Keep paths private. Never save
  progress implicitly or accept a checkpoint for review or cleanup.

SC-005 Resume a flat disposable tree beyond 100,000 files to exact pass
totals. Bound metadata work on every call.
Exercise one-entry turns, changed descendants, blocked and denied directories,
links, mount changes and hostile input. Prove isolation and progress elsewhere.

## Increment G for US1

- FR-018 On each recorded watch sample compare available bytes with the
  highest comparable reading in the preceding 15 minutes, including the
  boundary. Report a fall strictly above 2 GiB even at healthy capacity.
  Require continuous fresh same-boot volume evidence. Deduplicate aliases
  and consecutive crossings across restarts. Re-arm below or at the limit.
  Give each alert a unique ID. Across watchers, return the alert once
  for a successful or verified visible crossing. Preserve the write error
  and withhold alerts when the failed append cannot be verified.
- FR-019 Show interval, loss, signed host swap use and complete allocated
  directory changes. Distinguish potential transient use from retained
  growth. Report build, emulator, project and agent correlations only with
  evidence. State gaps, uncertainty, unattributed bytes and safe next steps.
  Never add overlapping evidence or infer a writer from timing.
- FR-020 Keep directory sampling bounded and opt-in. Use private watch
  history, human watch output and structured alerts. No extra state,
  dispatch, workload actions or changes to pressure tiers.

SC-006 Synthetic traces cover byte and time boundaries, healthy disks,
interior peaks, restart, recovery, stale or absent history, changed identity,
overlap, incomplete sweeps, redaction and watch alert output.

## Increment H for US1 after G

An operator investigating a rapid loss wants to see which tasks had
write access to growing files, what persisted and where observation failed.

- FR-021 Only explicit foreground watch may record the private local
  timeline. Bound work, records, age and disk use including sidecars.
  Validate all rows and their references before query or mutation.
  Reject a database whose declared page count disagrees with its size.
  Reject repeated file identities or volume devices within a frame and
  crossings without a matching host reading. Keep up to 64 devices
  per host frame. Give alerting devices priority and report any omitted
  volumes or alerts. Preserve the full FR-018 output. Require the FR-018 loss
  threshold and a unique incident ID across stored frames. Check the
  reported loss against comparable endpoints before pruning. Refuse file
  changes in a frame marked `sample_gap`. Reject a frame if the sum of
  changed files' `after_bytes` in any slot exceeds that slot's allocation.
  Open the lock relative to the checked state directory descriptor.
  Refuse file mount crossings at the lock, database and journal.
  Reject same-device bind mounts of the timeline directory.
  Recheck the held lock before database writes, truncation and journal
  removal. Bind writes to checked descriptors. Verify the synced
  journal against the prior image before overwrite. Verify the synced
  database before removing the journal or reporting success.
  Start the append deadline on entry and check
  cancellation before mutations. Refuse low space on either filesystem
  and recheck both after building the image. Preserve G history
  compatibility, audit and defaults.
- FR-022 Capture opaque task context and recheck same-user boot, process
  start and ancestry around writable descriptor evidence. A declared
  root must be a distinct ancestor. State the confidence of each link.
  Record file and descriptor times. A later process
  cannot receive a link for an earlier observation. Keep timing-only and
  ambiguous writers unknown. If multiple declarations share a PID
  and start time, leave that process unlinked. If distinct declared
  processes hold writable descriptors for one inode, leave that file
  unlinked. If a descriptor scan fails, finish the identity checks
  and keep each verified task. Withhold all writer links for a frame
  if any declaration lacks verified identity or complete descriptor coverage.
  Require a regular task file owned by the current user with
  mode 0600 and one link before and after reading it.
- FR-023 Observe allocated bytes and changes in selected trees, including
  temporary and build worktrees. Exclude state and its `timeline` and
  `samples` directories by identity, including through bind mounts.
  Recheck those identities on each walk. Pair observations by device and
  inode before inferring disappearance. A sighting in a recovering or
  incomplete walk rules out disappearance even for a hard link. On
  timeout keep only identities seen before the deadline.
  Use each inode's latest measured allocation as its next baseline.
  If measurements at the latest timestamp disagree, mark the pass
  partial and reset that inode's baseline without reporting a change.
  Moving a file between comparable roots
  must give the same allocation change in either policy order. Never sum
  overlapping roots or shared volume readings. Show gaps and start a
  fresh file baseline after missed observations.
  Retry timed-out roots independently with a fixed worker ceiling.
  Report full and partial scope recoveries separately in host output.
- FR-024 Show the G alert ID in text and JSON watch output. Support
  read-only text and JSON queries by ID. Give each query two seconds,
  including filesystem calls. Report observed
  peaks, temporary and retained growth and signed available space changes
  at five and fifteen minutes. Check mount continuity in each slot before
  counting a physical directory once across aliases, including bind
  mounts. Mark allocation coverage partial for any scope gap through
  the reading, even if the frame omits the summary marker. Check for
  added, missing or changed slots in every frame before combining aliases.
  Report truncation only for omitted results.
  Check host continuity from the loss baseline through each horizon.
  No owner contact or incident closure.

SC-007 Disposable tests join a small real write to its task while excluding
a concurrent process. Exercise short lifetimes, gaps, aliasing, restart,
PID reuse, timeout and recovery, privacy, hostile state, pruning and low space.
