# Feature Specification: Process Cleanup Plans with Revalidated Execution and Audit

**Feature Branch**: `002-process-cleanup`

**Created**: 2026-11-29

**Status**: Draft

**Input**: User description: "Roadmap F02 — Process cleanup plans with revalidated execution and audit: an operator previews a cleanup plan for orphaned agent process trees, stale headless/automation browsers and abandoned dev servers, authorizes it by plan id + digest, and only identity-revalidated, still-eligible targets are signalled, with every outcome recorded in an append-only audit ledger."

## Source Provenance

- Roadmap: `docs/spec-kit-feature-roadmap.md` § F02 (stable ID **F02**; parent GitHub issue #2;
  depends on F01, merged as `12d0f7e`).
- Product plan: `docs/plans/agent-reaper-product-plan.md` §2 (value loop: preview → authorize →
  revalidate + act → audit), §4 D-3, D-6, D-7, D-8, D-16, D-17; §5 T1–T4, T11, T12; §7 SC-1…SC-6,
  SC-8; §8 AP-2, AP-3.
- Upstream inventory: `docs/research/upstream-inventory.md` U03, U04 (cleanup part), U07
  (termination part), U09, U10, U11 (process part), U29; hazards H03, H04, H06, H23, H24.
- Cross-cutting constraints: roadmap CC-1…CC-12.
- Constitution: v1.1.0 (Principles I–X binding).
- Accepted research-derived decisions (operator decision trail, 2026-11-28; they tighten PP D-8
  within its accepted intent): repeated-window activity confirmation; exit and program-replacement
  watching established before final revalidation; zombies count as exited; no automatic forced
  termination (separately authorized escalation only); no process-group signals for discovered
  trees; durably stored write-ahead audit with a fixed outcome vocabulary and crash
  reconciliation; never probe other programs' locks; documented residual identity race; do not
  race harness self-reaping.
- F01 baseline reused: process identity, `orphan-candidate` verdict, protected classes,
  operator policy file, redaction and `doctor` (`specs/001-process-inventory/spec.md` FR-002,
  FR-008…FR-016, FR-020…FR-024).
- Note for F08 (not part of this feature): the research recommends that scheduled jobs emit
  reports and plans only and never apply; roadmap gate G1 is to be re-decided at F08.
- **Delivery note (advisory planning input, not a requirement):** constitution v1.1.0 permits
  this feature to ship through one or more independently safe pull requests under parent issue
  #2. Increments, if any, are planned in `plan.md`/`tasks.md` (for example, read-only plan,
  preview and audit first, then the executor together with every safety control it depends on),
  with whole-feature acceptance (AP-2, AP-3) verified on merged `main` before issue #2 closes.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Preview exactly what a cleanup would touch (Priority: P1)

The operator of an always-on agent host suspects leftover agent subprocesses, orphaned
headless browsers or abandoned dev servers are wasting memory. They run `agent-reaper plan`
and receive a saved cleanup plan: an identifier, a digest, an expiry time, and the exact process
trees that would be stopped, each with its identity, category, decisive reason and evidence.
Candidates that were considered but excluded are listed with the reason. Nothing on the host is
signalled.

**Why this priority**: Preview is the foundation of every later action (preview equals
execution). It is valuable on its own: the operator learns precisely what is safe to stop and
why, and can act manually if they prefer.

**Independent Test**: With disposable fixture processes (genuine orphan trees plus decoys),
run `plan` with the relevant categories in `plan` mode and verify the saved plan contains only the
orphan trees, decoys are listed as excluded with reasons, and no fixture received any signal.

**Acceptance Scenarios**:

1. **Given** an orphaned owned agent helper whose parent session has exited, a live-parent MCP
   server, a terminal-less gateway-like daemon, and a process whose arguments contain the text
   "claude mcp", **When** the operator runs `plan`, **Then** the plan contains only the orphaned
   helper's tree and the other three are listed as excluded with their verdict and reason.
2. **Given** a category in `report` mode, **When** the operator runs `plan`, **Then** that
   category's candidates are shown as report-only and are not placed in the saved plan.
3. **Given** no eligible targets, **When** the operator runs `plan`, **Then** the output states
   that nothing is eligible, no plan is saved, and the command succeeds.
4. **Given** a candidate that was idle in one activity sample but busy in another during the
   stability window, **When** the operator runs `plan`, **Then** it is excluded as not
   consistently idle.
5. **Given** an orphan tree with one descendant that is protected, unreadable, attached to a
   terminal or of a category whose mode does not permit planning, **When** the operator runs `plan`,
   **Then** the whole tree is excluded and the blocking descendant and reason are shown.
6. **Given** the operator passes `--only` with specific process ids, **When** the plan is
   created, **Then** only trees rooted at those processes can appear (subject to whole-tree
   eligibility), and any listed process that is not an eligible root is reported as excluded
   rather than added.
7. **Given** a saved plan, **When** the operator runs `plan show <id>` or `plan list`, **Then**
   the plan's targets, digest, expiry and status (`pending`, `expired`, `applied`,
   `interrupted`) are shown without changing anything.

---

### User Story 2 - Apply an authorized plan with fail-closed revalidation (Priority: P1)

The operator reviews the preview and runs `agent-reaper apply <plan-id> --digest <digest>`.
The tool confirms the plan is unexpired, unused, unaltered, and still governed by the same
policy, then re-observes every target. A tree is stopped only if every one of its members is
still the same process (identity unchanged), still eligible, and still consistently idle;
otherwise the tree is skipped and recorded. The tool never stops a process that was not in the
plan.

**Why this priority**: This is the core value: reclaiming resources without risking live agent
services. It must be safe against process-id reuse, races and stale plans (T2, H06, H23, H24).

**Independent Test**: Create a plan against fixture orphans, then apply it with the correct
digest and verify the orphans exit gracefully and every outcome is recorded; separately replace
a planned fixture with a different process between plan and apply and verify it is skipped with
`identity_mismatch` and receives no signal.

**Acceptance Scenarios**:

1. **Given** a pending plan for a fixture orphan tree in an `apply`-mode category, **When** the
   operator applies it with the correct id and digest, **Then** each member is revalidated
   individually and sent a graceful stop request, members that exit within the wait bound are
   recorded `done`, and a summary lists every target's outcome.
2. **Given** a planned target that exited and whose process id was reused by a different
   process before apply, **When** the plan is applied, **Then** that target is recorded
   `identity_mismatch`, no member of its tree is signalled, and the replacement process receives
   no signal.
3. **Given** a missing or wrong digest, an expired plan, an already applied or interrupted plan, a
   plan whose saved content was altered, or a policy that changed since the plan was created,
   **When** the operator runs `apply`, **Then** the whole plan is refused, a refusal record with
   its reason is written, and nothing is signalled.
4. **Given** a planned member that became busy or protected, or whose category is no longer in
   `apply` mode, **When** the plan is applied, **Then** that member is recorded `skipped` with its
   reason, the rest of its tree is recorded `skipped` (tree abandoned), and nothing in that tree
   is signalled.
5. **Given** a planned member that exited (including exited but not yet reaped) before its
   signal, **When** the plan is applied, **Then** it is recorded `gone` and not signalled.
6. **Given** a planned tree that gained a new member, or whose member gained a different live
   parent (any ancestry change other than reparenting caused by a planned member's exit),
   **When** the plan is applied, **Then** the remaining members of that tree are recorded `raced`
   and not signalled.
7. **Given** a member that replaces its program, or exits, after its intent record but before the
   signal, **When** the plan is applied, **Then** the change is detected, recorded
   (`identity_mismatch` or `gone`) and no signal is sent to it.
8. **Given** a target that ignores the graceful stop request, **When** the wait bound elapses,
   **Then** it is recorded `survived`, and no forced termination is sent.
9. **Given** another `plan` or `apply` is already running against the same state directory,
   **When** the operator runs `apply`, **Then** the command refuses immediately and signals
   nothing.

---

### User Story 3 - Review an append-only audit history (Priority: P2)

Later, the operator wants to know what the tool did and did not do. They run
`agent-reaper audit` and see every plan creation, refusal, apply, per-target intent and outcome,
filterable by plan, time and outcome, with secrets redacted. If the history is damaged or an
apply was interrupted, the tool says so instead of hiding it, and refuses to act on it.

**Why this priority**: Auditability is a constitution-level safety contract (SC-6) and the
operator's evidence that the tool behaved; it is needed before trusting `apply` routinely.

**Independent Test**: Apply a fixture plan, then run `audit --plan <id>` and verify one outcome
per member and one intent per member that reached signalling; corrupt the ledger in a disposable
state directory and verify `audit` reports the damage with a non-zero exit status and `apply`
refuses.

**Acceptance Scenarios**:

1. **Given** a completed apply, **When** the operator runs `audit --plan <id>`, **Then** it shows
   the plan creation, the apply start, an intent record before each signal, an outcome for every
   member, and the apply end, in order, each naming the invoking user.
2. **Given** an apply that was interrupted (for example, the tool was killed mid-run), **When**
   the operator next runs `plan` or `apply`, **Then** the interrupted plan is recorded as
   `interrupted`, is never resumed, and `audit` shows which members have no recorded outcome.
3. **Given** a ledger containing a malformed, truncated, duplicated or out-of-sequence record,
   **When** the operator runs `audit`, **Then** each problem is reported and the command exits
   non-zero; **and when** the operator runs `plan` or `apply`, **Then** the command refuses.
4. **Given** a ledger that was deleted or replaced after a plan was created, **When** the
   operator applies that plan, **Then** the apply is refused because the plan's creation record
   cannot be found.
5. **Given** a ledger with records for processes whose command lines contained secrets, **When**
   the operator views it in any format, **Then** no secret value appears.

---

### User Story 4 - Stage cleanup per category without surprise escalation (Priority: P2)

The operator decides how far each cleanup category may go: `off`, `report`, `plan` or `apply`.
Out of the box every category is `report`, so a fresh install can never stop anything. The
operator raises a category in the policy file when they are confident; the tool never raises a
mode on its own.

**Why this priority**: Staged rollout (U29) lets operators build confidence on a mixed-agent host
before allowing action, and prevents self-promotion from report to act mode.

**Independent Test**: With the default policy, run `plan` against fixture orphans and verify no
plan is saved; raise one category to `plan`, create a plan and verify `apply` is refused; raise
the category to `apply`, create a new plan (the earlier one no longer matches the policy) and
verify apply proceeds.

**Acceptance Scenarios**:

1. **Given** no operator policy, **When** the operator runs `plan`, **Then** all categories are
   `report`, candidates are listed as report-only, and no plan is saved.
2. **Given** a category in `plan` mode, **When** the operator applies a plan containing that
   category's targets, **Then** the apply is refused with a reason naming the category mode.
3. **Given** a category in `off` mode, **When** the operator runs `plan`, **Then** that
   category's candidates are not evaluated for cleanup (they remain visible in `scan`).
4. **Given** a policy file that sets an unknown mode or an out-of-range value, **When** any
   command runs, **Then** it fails with a precise error and produces no plan.

---

### User Story 5 - Deliberately escalate survivors (Priority: P3)

Some targets ignore the graceful stop request. The operator reviews the survivors and, only for
categories whose policy permits escalation, runs `agent-reaper plan --escalate <plan-id>` to
create a separate escalation plan listing only those survivors, then authorizes it with its own
id and digest. Forced termination happens only through this second, explicit authorization.

**Why this priority**: Needed for completeness of cleanup, but rare; keeping it a separate step
prevents automatic escalation against a process that may have been reused or replaced (H06).

**Independent Test**: Use a fixture that ignores graceful stop requests; apply its plan and
verify `survived`; create an escalation plan and apply it with its digest; verify the survivor
is forcibly stopped only after revalidation, and that escalation is refused when the category
does not permit it.

**Acceptance Scenarios**:

1. **Given** an applied plan with survivors in a category that permits escalation, **When** the
   operator runs `plan --escalate <plan-id>`, **Then** a new plan is saved containing only
   survivors whose identity is unchanged and whose tree had no `raced` or `identity_mismatch`
   outcome, marked for forced termination, with its own id, digest and expiry, and referencing
   the source plan.
2. **Given** a category that does not permit escalation (the default), or a source plan that is
   interrupted, **When** the operator requests an escalation plan, **Then** it is refused with a
   reason.
3. **Given** an escalation plan, **When** it is applied, **Then** every target is revalidated
   exactly as in a normal apply before any forced termination is sent.

---

### User Story 6 - Act on runaway processes only by explicit choice (Priority: P3)

A detached agent worker is not idle but is consuming excessive memory, CPU or open files.
The tool surfaces it as a runaway candidate with the measurements, but includes it in a plan only
when the operator names it explicitly. A runaway process that belongs to a live harness session
is reported with a suggestion to use that harness's own controls and is never targeted.

**Why this priority**: Covers upstream's session-guard termination (U07) without treating
resource use as abandonment proof (H03).

**Independent Test**: Run a fixture detached worker that holds memory above a lowered threshold
while busy; verify `plan` lists it as a runaway candidate but does not include it, that
`plan --runaway <pid>` (with the category in `plan` or `apply` mode) includes it, and that
applying the plan re-confirms the threshold rather than idleness.

**Acceptance Scenarios**:

1. **Given** a detached, owned, unprotected agent worker that exceeds a runaway threshold in
   every sample of the stability window, **When** the operator runs `plan` without naming it,
   **Then** it is listed as a runaway candidate with measurements and is not in the plan.
2. **Given** the same process named explicitly, **When** the plan is created, **Then** it appears
   as a runaway target with its measurements as evidence.
3. **Given** a planned runaway target that has dropped below every threshold at apply time,
   **When** the plan is applied, **Then** it is recorded `skipped` and not signalled.
4. **Given** a runaway MCP server whose parent session is alive, **When** the operator names it,
   **Then** it is refused as protected and the output suggests the harness's own stop command.

---

### Edge Cases

- **Process id reused between plan and apply**: identity mismatch ⇒ `identity_mismatch`, tree not
  signalled (AP-3).
- **Target exits but remains unreaped (zombie)**: counts as exited ⇒ `gone`; never signalled.
- **Target replaces its program in place** (same process id and start time): detected through
  program-identity checks and replacement watching before the signal ⇒ `identity_mismatch`;
  during the wait ⇒ `raced`. The residual window that cannot be closed without an exact process
  handle is documented.
- **New child appears in a planned tree during apply or the wait**: tree is abandoned ⇒ remaining
  members `raced`; the new child is never signalled.
- **Planned root exits first and its children are reparented to init**: expected reparenting
  caused by a planned member's exit does not invalidate the children's identity.
- **Plan file edited, replaced, symlinked or made readable by others**: digest, file-type or
  permission check fails ⇒ whole plan refused.
- **State directory missing, not private, or owned by another user**: `plan`/`apply` refuse with a
  precise reason; read-only commands report it.
- **Audit record cannot be durably written** (disk full, permission): apply stops immediately;
  no further signals; the condition is reported.
- **Audit ledger damaged, deleted or replaced**: `plan` and `apply` refuse; plans whose creation
  record is missing can never be applied. Recovery is a deliberate operator action outside the
  tool (moving the damaged ledger aside), after which earlier plans remain unusable.
- **Tool killed mid-apply**: next `plan`/`apply` records the plan `interrupted`; it is consumed and
  never resumed; its lock is released automatically when the killed process ends.
- **Clock set backwards or forwards between plan and apply**: the plan is refused when the
  current time is earlier than its creation time or later than its expiry.
- **Two applies at once (CLI twice, later dashboard or scheduler)**: exclusive state lock ⇒ one
  proceeds, the other refuses.
- **`audit` runs while an apply is writing**: a trailing incomplete record is reported as in
  progress, not as damage, while the state lock is held.
- **Another program holds its own lock file** (for example a harness session lock): never
  acquired, tested or removed as evidence.
- **Signal permission denied** (for example, a process changed owner): recorded `denied`; other
  trees continue.
- **Policy changed between plan and apply** (including a category lowered from `apply`): whole
  plan refused.
- **Operator names a protected process with `--only` or `--runaway`**: refused as protected;
  never added.
- **Linux host without equivalent guarantees**: `apply` refuses with the capability reason shown by
  `doctor`; `plan`, `plan show`, `plan list` and `audit` still work.

## Requirements *(mandatory)*

### Functional Requirements

**Plans and preview**

- **FR-001**: `plan` MUST observe the host freshly, evaluate every category whose mode is not
  `off`, and save a plan containing the eligible target trees of categories in `plan` or `apply`
  mode; it MUST list report-only candidates and excluded candidates (with verdict and reason)
  separately, and MUST NOT signal any process.
- **FR-002**: A plan MUST record: a unique identifier, creation time, expiry time, the invoking
  user, the policy fingerprint, the tool version, and for each target tree its category, root and
  members, and for every member its category, an identity snapshot (process id, start time,
  owner, executable path, executable name, parent, process group), decisive reason, evidence,
  intended action (graceful stop, or forced stop in an escalation plan) and the wait bound.
- **FR-003**: Each plan MUST carry a full-length, collision-resistant digest computed over its
  complete content and shown in the preview; at apply, the saved content MUST be re-digested and
  any difference from the recorded digest, or from the operator-supplied digest (no
  abbreviation or prefix matching), MUST refuse the whole plan.
- **FR-004**: Plans MUST be stored as regular files (not links) in the tool's private state
  directory, readable and writable only by the invoking user; `plan` and `apply` MUST refuse when
  the state directory or a plan file is owned by another user, accessible to others, or not a
  regular file.
- **FR-005**: When no target is eligible, `plan` MUST report that and MUST NOT save a plan.
- **FR-006**: Plans MUST expire (default 15 minutes, configurable from 1 minute to 24 hours);
  `apply` MUST refuse when the current time is earlier than the plan's creation time or later
  than its expiry. Plans MUST be single-use: a plan is consumed once its apply start is durably
  recorded, regardless of outcome; a refused apply does not consume the plan.
- **FR-007**: A plan's status MUST be one of `pending`, `expired`, `applied` (apply ended) or
  `interrupted` (apply started but never ended); `plan list` and `plan show <id>` MUST display
  plans and their status without changing anything.
- **FR-008**: `plan --only <pid>…` MUST restrict the plan to trees rooted at the listed processes,
  subject to whole-tree eligibility (FR-010); a listed process that is not an eligible root MUST
  be reported as excluded with its reason and MUST NOT be added.

**Eligibility**

- **FR-009**: A tree root MUST be eligible only if it is an `orphan-candidate` under the F01
  rules and current policy, and it was idle in every one of the repeated activity samples taken
  across the configured stability window.
- **FR-010**: A tree MUST comprise the root and all of its descendants at planning time. Every
  descendant MUST be agent-related (F01 recognition, including F01's attribution of an orphaned
  worker's unrecognised descendants to its tree), owned by the invoking user, fully read,
  unprotected, not managed by the service manager, idle in every stability sample, without a
  controlling terminal, past the start-up grace period, not an agent session, gateway,
  multiplexer, terminal or container/VM runtime, and of a category whose mode permits planning.
  Any condition that is false or cannot be established for any descendant MUST exclude the
  whole tree, with the blocking members and reasons shown.
- **FR-011**: Built-in protected classes (F01 FR-012, including children claimed by a live
  harness supervisor or session) and operator protection rules MUST make a process untargetable
  by every path, including `--only`, `--runaway` and escalation; active named overrides MUST be
  shown in every preview, plan and apply summary. The tool MUST NOT race a harness's own
  lifecycle management: when a protected process would otherwise be a candidate, the report
  names the owning harness.
- **FR-012**: Every member MUST be assigned exactly one category from its own role:
  `orphans` (agent subprocesses, helpers and MCP servers), `browsers` (headless or automation
  browsers) or `dev-servers`; a member without a recognised role of its own (an unrecognised
  descendant attributed by F01) takes its tree's category; a tree's category is its root's.
  Explicitly selected runaway trees
  MUST be category `runaways`, and their members' own categories MUST also permit the action.
- **FR-013**: A runaway candidate MUST satisfy every `orphan-candidate` condition except
  idleness and MUST exceed at least one configured threshold — resident memory, sustained CPU
  use, or open file count where observable — in every stability sample; a criterion that cannot
  be observed MUST be shown as missing evidence and MUST NOT count toward the threshold. A
  runaway tree's descendants MUST satisfy every FR-010 condition except idleness.
- **FR-014**: Runaway candidates MUST be listed with their measurements and MUST enter a plan
  only when the operator names each root explicitly (`plan --runaway <pid>…`) and the `runaways`
  category is in `plan` or `apply` mode.
- **FR-015**: A process that exceeds a runaway threshold but is protected (for example, an MCP
  server or agent subprocess under a live session) MUST be reported with a suggestion to use the
  owning harness's own controls and MUST NOT be targeted.

**Category modes and policy**

- **FR-016**: Each category (`orphans`, `browsers`, `dev-servers`, `runaways`) MUST have a mode
  of `off`, `report`, `plan` or `apply`, set only in the operator policy file; every category MUST
  default to `report`; the tool MUST NOT raise a mode itself and no command-line option may raise
  a mode above the policy value.
- **FR-017**: Plan creation for a tree MUST require mode `plan` or `apply` for its category and
  every member's category; applying MUST require mode `apply` for all of them at apply time.
- **FR-018**: The policy fingerprint MUST cover every setting that affects eligibility or action;
  `apply` MUST refuse the whole plan when the current fingerprint differs from the plan's.
- **FR-019**: The policy MUST allow, within documented bounds: the stability window and sample
  count, the apply-time re-confirmation window and sample count, the graceful-stop wait bound,
  plan expiry, runaway thresholds, and per-category escalation permission (default not
  permitted). Malformed or out-of-range settings MUST fail the command with a precise error
  (F01 FR-016).

**Authorization and concurrency**

- **FR-020**: `apply` MUST require the plan identifier and the plan's full digest exactly as shown
  in the preview; no other confirmation (prompt answer, "yes" flag, terminal presence) may
  substitute for the digest.
- **FR-021**: `apply` MUST refuse the whole plan, write a refusal record with its reason, and
  signal nothing when the plan is unknown, expired, applied, interrupted, altered, not a private
  regular file, created by a different user, governed by a changed policy, or contains a category
  not in `apply` mode, when its creation record is missing from the ledger, or when the digest is
  missing or wrong.
- **FR-022**: `plan` and `apply` MUST hold an exclusive lock on the state directory for their
  whole run; when the lock is held, the second command MUST refuse immediately with a clear
  message and signal nothing. The lock MUST be released automatically when its holder ends,
  including abnormally, and MUST NEVER be broken by inference from process ids, file age or
  similar heuristics.
- **FR-023**: The tool MUST NOT acquire, test or remove locks belonging to other programs, and
  MUST NOT treat them as eligibility evidence.

**Revalidated execution**

- **FR-024**: Before signalling any member of a tree, `apply` MUST re-observe every member of
  that tree and check its identity (FR-025) and re-qualification (FR-026); if any member fails,
  no member of that tree may be signalled: the failing member is recorded with its outcome and
  the tree's other unsignalled members are recorded `skipped` (tree abandoned).
- **FR-025**: The identity check MUST compare the full identity snapshot (process id, start time,
  owner, executable path, executable name) plus the parent and process group the plan relied on;
  the only permitted difference is reparenting to init caused by a planned member's exit
  (FR-028). Any other mismatch MUST be recorded `identity_mismatch`.
- **FR-026**: Re-qualification MUST apply current policy: the member is unprotected, its
  categories are in `apply` mode, and it is idle in every sample of the apply-time window — or,
  for a runaway root, still exceeds a threshold in every such sample. A member that fails MUST be
  recorded `skipped` with its reason; an exited member, including one exited but not yet reaped,
  MUST be recorded `gone`.
- **FR-027**: For each member, the steps MUST occur in this order: start watching the member for
  exit and program replacement; durably store the intent record; perform the final identity
  check; send the signal. An exit detected before the signal MUST be recorded `gone`, and a
  program replacement or identity change MUST be recorded `identity_mismatch`; in both cases no
  signal is sent.
- **FR-028**: `apply` MUST NOT signal any process that is not a member of the plan. If a planned
  tree gains a new member, or a member's ancestry changes other than by reparenting to init
  caused by a planned member's exit, the remaining unsignalled members of that tree MUST be
  recorded `raced` and not signalled.
- **FR-029**: Every signal MUST target one process individually; the tool MUST NOT send signals to
  process groups or sessions.
- **FR-030**: A normal plan MUST send only a graceful stop request. After the signals are sent,
  the tool MUST wait, up to one shared wait bound for all signalled members, then record:
  members that exited `done`; members still present with unchanged identity `survived`; members
  whose program or identity changed during the wait `raced`. No forced termination may follow
  automatically.
- **FR-031**: A signal refused for lack of permission MUST be recorded `denied`, and any other
  failure `error`; independent trees MUST continue.
- **FR-032**: `apply` MUST print a per-member outcome summary with totals in human-readable and
  machine-readable form; it MUST exit successfully when the plan ran to completion (whatever the
  per-member outcomes) and non-zero when it was refused or stopped early.

**Escalation**

- **FR-033**: `plan --escalate <plan-id>` MUST create a separate escalation plan only from an
  `applied` (not interrupted) plan whose categories permit escalation, containing only that
  plan's `survived` members whose identity is still unchanged and whose tree had no `raced` or
  `identity_mismatch` outcome; it MUST reference the source plan and have its own identifier,
  digest and expiry.
- **FR-034**: Applying an escalation plan MUST follow FR-020…FR-032 identically, with forced
  termination as the only action and re-qualification relaxed only for idleness or runaway
  thresholds (a process handling a stop request may be busy); an escalation plan MUST NOT itself
  be escalated.

**Audit ledger**

- **FR-035**: The tool MUST keep an append-only audit ledger in its private state directory and
  MUST NEVER rewrite, truncate or delete existing records.
- **FR-036**: The ledger MUST record: plan creation, escalation-plan creation, every refusal,
  apply start, a per-member intent record before each signal, a per-member outcome, apply end,
  and interruption reconciliation. Each record MUST carry a time, a sequence number, the invoking
  user, the plan identifier, the record type, and where applicable the member identity,
  category, outcome and reason.
- **FR-037**: Per-member outcomes MUST use exactly this vocabulary: `done`, `gone`, `denied`,
  `raced`, `identity_mismatch`, `survived`, `skipped`, `error`, and `interrupted` (members with no
  outcome when reconciliation runs). Whole-plan refusals are a separate record type, not an
  outcome.
- **FR-038**: Records MUST be durably stored, and a failure to do so MUST stop the command before
  any further signal: the plan-creation record before the preview is shown; the apply-start
  record before any revalidation; each intent record before its signal; and every outcome record
  before the apply-end record.
- **FR-039**: `plan` and `apply` MUST refuse to run when the ledger is unreadable or fails an
  integrity check (malformed, truncated, duplicated or out-of-sequence records), so that a
  damaged or missing ledger can never make a consumed plan appear `pending`.
- **FR-040**: At the start of `plan` and `apply`, after acquiring the lock, every plan with a
  recorded apply start but no apply end MUST be recorded `interrupted`, listing members without
  an outcome; such a plan MUST NEVER be resumed.
- **FR-041**: `audit` MUST be read-only; it MUST list records filtered by plan, time range and
  outcome, in human-readable and machine-readable form, and MUST report every malformed,
  truncated, duplicated or out-of-sequence record, exiting non-zero when any is found; a trailing
  incomplete record while the state lock is held MUST be reported as in progress, not damage.

**Read-only guarantees, redaction, capability and scope**

- **FR-042**: `scan`, `explain`, `doctor`, `plan list`, `plan show` and `audit` MUST NOT signal
  processes or write state. `plan` MUST write only plan files and audit records in the state
  directory and MUST NOT signal processes.
- **FR-043**: Every output, plan and audit record MUST apply F01 redaction (F01 FR-022, FR-023);
  environment values outside the F01 allowlist MUST NOT be stored.
- **FR-044**: `doctor` MUST report apply capabilities — private state directory, durable record
  storage, exit and program-replacement watching, and signalling scope — and `apply` MUST refuse,
  with the same reason, when a required capability is unavailable.
- **FR-045**: Full functionality MUST be provided on macOS; on Linux, `apply` MUST either provide
  the same guarantees or refuse with a capability reason, while `plan`, `plan show`, `plan list`
  and `audit` work.
- **FR-046**: This feature MUST NOT access the network, run harness commands, post comments,
  modify files outside its state directory, or install anything; defaults MUST NOT contain host-,
  author- or machine-specific values.
- **FR-047**: Operator documentation and `doctor` MUST state the residual identity race that
  remains on platforms without an exact process handle and how the tool narrows it.

### Key Entities

- **Cleanup Category**: `orphans`, `browsers`, `dev-servers`, `runaways`; each has a mode
  (`off`/`report`/`plan`/`apply`) and an escalation permission.
- **Cleanup Plan**: identifier, creation and expiry time, invoking user, policy fingerprint, tool
  version, status (`pending`/`expired`/`applied`/`interrupted`), digest, target trees,
  report-only and excluded candidates; optionally the source plan for an escalation plan.
- **Target Tree**: category, root and members at planning time; each member has its own category,
  an Identity Snapshot, decisive reason, evidence and intended action.
- **Identity Snapshot**: process id, start time, owner, executable path, executable name, parent,
  process group — compared at apply time.
- **Runaway Measurement**: resident memory, CPU use, open file count (or "unobservable") per
  stability sample, with the thresholds exceeded.
- **Apply Run**: plan identifier, start and end, per-member outcomes, stop reason.
- **Audit Record**: time, sequence number, invoking user, plan identifier, record type, member
  identity, category, outcome, reason — redacted, append-only.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: Across the fixture suite — genuine orphans (agent helper tree, headless browser
  tree, dev server) and decoys (live-parent MCP, terminal-less gateway-like daemon, argument text
  "claude mcp", multiplexer session, service-managed process, supervised-child-marker helper with
  a live supervisor, harness-managed browser with a live harness, young helper, busy and
  intermittently busy workers, protected or unreadable descendant, process whose evidence cannot
  be established, other-user process) — 100% of genuine orphan trees are planned and 0% of decoys
  appear in any plan (AP-2).
- **SC-002**: In 100% of identity-replacement runs (process replaced between plan and apply, or
  program replaced in place before the signal), the replacement receives 0 signals and the target
  is recorded `identity_mismatch` (AP-3).
- **SC-003**: Across every apply test, 0 signals reach any process that is not a plan member,
  0 members of an abandoned tree are signalled, and 0 forced terminations occur outside an
  applied escalation plan.
- **SC-004**: For 100% of applied plans, every member has exactly one outcome record, every
  member that reached the signalling step has exactly one intent record written before its
  signal, and 100% of refusals are recorded.
- **SC-005**: 100% of altered, expired, consumed, wrong-digest, wrong-user, changed-policy and
  damaged- or missing-ledger apply attempts are refused with 0 signals sent.
- **SC-006**: After an interrupted apply, 0 members are signalled again and the plan is reported
  `interrupted` on the next `plan`/`apply`.
- **SC-007**: Of two simultaneous `apply` attempts on one state directory, exactly one proceeds.
- **SC-008**: 0 occurrences of planted fixture secrets appear in plans, audit records or any
  command output.
- **SC-009**: With default policy, 0 plans are saved and 0 signals are sent.
- **SC-010**: On a host with at least 700 processes, `plan` completes within the configured
  stability window plus 5 seconds, and applying a plan of up to 50 members completes within the
  apply re-confirmation window plus the wait bound plus 10 seconds.

## Assumptions

- Default stability window: 30 seconds with at least 3 activity samples; default apply-time
  re-confirmation: 5 seconds with at least 2 samples, taken for all members together; default
  graceful-stop wait bound: 10 seconds (1–120 seconds); default plan expiry 15 minutes. Idle uses
  the F01 threshold.
- Default runaway thresholds (configurable): resident memory 4 GiB, CPU 90% of one core
  sustained across the stability window, open files 4096. Thresholds identify candidates only;
  explicit selection is the authorization.
- The state directory is the F01/PP D-16 per-user location; ledger retention and rotation are not
  automated in this feature (the ledger is never pruned by the tool).
- Only the invoking user's own processes are ever eligible; the tool is not run with elevated
  privileges for cleanup.
- macOS offers no exact process handle without private or non-pure interfaces; the residual race
  is narrowed by executable-name checks and program-replacement watching and documented (FR-047).
- End-to-end tests use only disposable, task-owned fixture processes, an isolated state
  directory, and plans restricted to fixture process ids; they never apply plans containing
  real host processes.
- Scheduled and hook-triggered cleanup (F08/F09) and dashboard actions (F07) reuse this feature's
  plan, authorization and audit model later.
