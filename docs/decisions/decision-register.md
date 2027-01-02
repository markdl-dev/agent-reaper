# Decision and Blocker Register

This register holds material product, governance and workflow decisions and blockers for Agent
Reaper. It is mainly for decisions made under the owner's delegation of 2026-11-29: "go with
your suggestions … document the blockers, decisions and alternatives so I can review later".
That delegation covers project-local design and implementation choices only. It does not cover
spending, credentials or security policy, public releases or communication, real-workload
mutation, other repositories, or destructive Git reconciliation.

Architecture decision records stay in `docs/decisions/NNNN-*.md` and are linked from here, not
rewritten. This is a product and governance record, not a review ledger: reviewer findings and
resolution arguments live with each review.

**Authority values**:

- *Mark explicit*: the owner decided.
- *Recommendation approved*: the owner approved a recommended option.
- *Delegated project choice*: decided under the 2026-11-29 delegation. On 2026-12-01 the owner
  confirmed that this includes bounded, evidence-backed review-convergence choices, such as
  reopening and fixing a deferred finding when a new case is demonstrated. Such choices are
  recorded here and in the review cycle's decision files, without returning routine choices to
  the owner. Genuine non-convergence, security or permission expansion, spending and other
  out-of-scope matters are still escalated (DR-013).
- *Pre-delegation implementer choice*: made before any delegation; see its entry.

**Status** tracks the decision: proposed, approved, implementing, verified or deferred.
**Blocker** tracks whether any blocker it raised is cleared.

## Index

| ID | Date | Feature / increment | Decision | Authority | Status | Blocker |
| --- | --- | --- | --- | --- | --- | --- |
| DR-001 | 2026-11-28 | governance | One feature, one or more independently safe PRs | Mark explicit | verified | cleared |
| DR-002 | 2026-11-28 | review workflow | Reviewer model for project reviews | Mark explicit | verified | cleared |
| DR-003 | 2026-11-28 | F02 | Deliver F02 in three increments | Pre-delegation implementer choice (within DR-001) | verified | n/a |
| DR-004 | 2026-11-29 | F02 acceptance | Close an SC-001 evidence gap with a test-only task (T067) | Pre-delegation implementer choice | verified | cleared |
| DR-005 | 2026-11-29 | F03 / governance | `watch` may prune its own expired monitoring history (constitution v1.2.0, Principles I and II) | Recommendation approved | verified | cleared (PR #21 merged) |
| DR-006 | 2026-11-29 | F03 | `status` and `doctor` write nothing; only `watch` records | Delegated project choice | verified | n/a |
| DR-007 | 2026-11-29 | F03 | Generic, relative default alert thresholds | Delegated project choice | verified (host metrics); implementing (later increments) | n/a |
| DR-008 | 2026-11-29 | F03 | Deliver F03 in three increments (A host + history, B agents + kernel zone, C growth + probe) | Delegated project choice | verified (PRs #22, #28, #30; T056 on `b6a5119`) | n/a |
| DR-009 | 2026-11-29 | F03 | Growth measurements in a separate, retention-only series | Delegated project choice | verified (PR #30) | n/a |
| DR-011 | 2026-11-29 | state (F02 code, reused by F03) | Harden default state-path ancestor creation against symlinked ancestors | Delegated project choice | proposed | open (non-blocking) |
| DR-012 | 2026-12-01 | F03 increment A | Bounded history recovery: look back at most one more day for still-fresh alert state | Recommendation approved | verified | n/a |
| DR-013 | 2026-12-01 | review workflow | Bounded review-convergence choices are delegated project decisions | Mark explicit | approved | n/a |
| DR-010 | 2026-11-29 | governance | Proposal: state in Principle I that stopping a command's own timed-out helper is not a signal to a host workload | Needs Mark explicit (security policy is outside the delegation) | proposed; deferred to owner review | open (non-blocking) |
| DR-014 | 2026-12-01 | governance | Binding documentation check after every pull-request merge (constitution v1.3.0) | Mark explicit | approved | n/a |
| DR-015 | 2026-12-01 | verification | Project verification skill `verify-agent-reaper`, checked after every merge | Mark explicit | verified (PR #26) | n/a |
| DR-016 | 2026-12-02 | F03 increment B | Agent-process view: membership, threshold comparison, alerting and what is recorded | Delegated project choice | verified (PR #28) | n/a |
| DR-017 | 2026-12-02 | F03 increment C | Growth targets and the loopback probe: what is recorded, when, and how addresses are checked | Delegated project choice (exact loopback spellings: Recommendation approved) | verified (PR #30) | n/a |
| DR-018 | 2026-12-04 | doctor (F01 code; found in F03 T056) | Bounded macOS privacy-permission check: a child process with a time limit; a timeout reports access unknown | Recommendation approved | verified (PR #32) | n/a |
| DR-019 | 2026-12-05 | F04 / governance | Narrow private dashboard-authentication write exception (constitution v1.4.0) | Recommendation approved | approved; amendment merged (PR #34); implemented in F04 increment A (PR #36) | cleared |
| DR-020 | 2026-12-05 | F04 increment A | Dashboard request-head limits: 16 KiB parsed in the handler, 68 KiB raw backstop in the Go standard library | Owner choice (review convergence stop) | implemented (PR #36) | n/a |
| DR-021 | 2026-12-05 | F04 increment A | Session cookie scoped to a secret per-session path so other local services never receive it | Delegated pre-v1 security-contract choice | implemented (PR #36) | n/a |
| DR-022 | 2026-12-07 | F04 increment B | Lock-free audit page shows unchanged anchor problems as unconfirmed, every problem listed, with the locked `audit` as the definitive check | Owner choice (review convergence stop) | implemented (PR #38) | cleared |
| DR-023 | 2026-12-18 | roadmap documentation | Keep one roadmap and link it from the README | Recommendation approved | approved | n/a |
| DR-024 | 2026-12-30 | F12 governance | Bounded records and explicit review requests | Recommendation approved | implementing | Delivery blocked on provider acceptance |
| DR-025 | 2026-12-30 | State directory fixture | Compare ancestor modes under the inherited umask | Delegated project choice | verified locally | Full suite pending |
| DR-026 | 2026-12-30 | F12 preview | Keep provisional F03 display separate from incident verification | Delegated project choice | implementing | Continuity and recovery required in C |

## Entries

### DR-001 — One cohesive feature, one or more independently safe PRs

- **Trigger and evidence:** F01 shipped as one PR. Its independent review needed the full
  user-set budget of 30 passes.
- **Decision and rationale:** Each feature keeps one spec and one parent issue, and is delivered
  through one or more independently safe PRs. Each PR needs exact-head CI and an independent
  full review. The parent issue closes only after aggregate acceptance. Smaller PRs make review
  converge faster without fragmenting specifications.
- **Alternatives:** One PR per feature was the previous rule; rejected because review is slow
  and costly. Splitting work into many tiny features was rejected because it fragments
  acceptance.
- **Trade-offs:** More PRs and CI runs. Increments must each be safe alone.
- **Authority:** Mark explicit (2026-11-28).
- **Status:** verified. Constitution v1.1.0, PR #15 (merged as `097d3d0`),
  [ADR 0001](0001-multi-pr-delivery.md).
- **Revisit if:** increments start splitting safety controls from the effects they guard, or the
  PR overhead outweighs the review savings.

### DR-002 — Reviewer model for project reviews

- **Trigger and evidence:** the review tool's default reviewer model was not available for the
  account in use. Reviews blocked: F02 PR #16, first pass on 2026-11-28.
- **Decision and rationale:** use `gpt-5.6-sol` with high reasoning effort for Agent Reaper
  project reviews only. Global and shared defaults stay unchanged, and if that model fails there
  is no silent fallback.
- **Earlier history:** before this approval, the F01 review cycle and the PR #15 review cycle
  ran on the same model, chosen by the implementer when the default was unavailable. This was
  disclosed to the owner. The exact start of that use is recorded only in the private decision
  log.
- **Alternatives:** waiting for the default model to become available; rejected because it
  blocked all merges. Choosing a model per cycle; rejected because the implementer must not pick
  the reviewer.
- **Trade-offs:** reviews depend on one model's availability. A model failure blocks the
  workflow by design.
- **Authority:** Mark explicit (2026-11-28).
- **Status:** verified. Used for PRs #16, #17, #18 and #19.
- **Revisit if:** the model becomes unavailable, its cost changes, or the default model becomes
  available again.

### DR-003 — Deliver F02 in three increments

- **Decision and rationale:** three increments, each merged with its safety controls:
  - A: read-only plans, ledger and audit;
  - B: revalidated graceful apply;
  - C: escalation.

  No signalling code existed before its controls landed.
- **Alternatives:** a single PR; rejected on DR-001 grounds.
- **Authority:** pre-delegation implementer choice. It falls within DR-001 and the authorized
  whole-project workflow.
- **Status:** verified. PRs #16 (`eaf9bed`), #17 (`260358e`) and #18 (`51f7ccf`). Aggregate
  acceptance is in PR #19 (`68e9fa6`), and issue #2 is closed.
- **Revisit if:** a later feature reuses the engine in a way that needs a different split.

### DR-004 — Close an SC-001 evidence gap with a test-only task (T067)

- **Trigger and evidence:** the aggregate acceptance walk found that no test planned a
  headless-browser tree.
- **Decision and rationale:** add a unit test inside the acceptance PR instead of reopening an
  increment. The behaviour already existed; only the evidence was missing.
- **Alternatives:** a separate fix PR before acceptance, which adds overhead for a test-only
  change. Accepting the gap was rejected: the success criterion would not be evidenced.
- **Authority:** pre-delegation implementer choice.
- **Status:** verified. PR #19; `specs/002-process-cleanup/verification.md`.
- **Revisit if:** acceptance PRs start carrying runtime changes.

### DR-005 — `watch` may prune its own expired monitoring history

- **Trigger and evidence:** F03's bounded history (default 14 days, 64 MiB) needs retention.
  Principle I forbade deleting files outside plan execution. The independent analysis of the
  F03 artifacts (2026-11-29) rated relying on an interpretation as CRITICAL.
- **Decision and rationale:** a narrow constitution amendment, v1.2.0, to Principles I and II. It
  is MINOR because it expands what one command may do; see
  [ADR 0002](0002-monitoring-history-retention.md).
  - Only `watch` may append its own history.
  - It may delete only its own expired or over-cap segments, inside the dedicated history
    directory.
  - Names are allow-listed. Symlinks, path escapes, odd owners and odd file types are refused.
    Damaged state stops recording.
  - Recording is serialized by the state lock.
  - The audit ledger, plans and anything else are never deleted.
  - The exception is treated as a host filesystem mutation.
- **Alternatives:**
  - Never delete: stop recording at the cap and prune by hand. Rejected because unattended
    monitoring would stop after about 9 days. It stays the fallback.
  - A written per-feature deviation: rejected; the rule should be permanent and explicit.
  - Calling tool files "not host state": rejected as inaccurate.
- **Trade-offs:** automatic deletion of tool-owned files, bounded by allow-lists, static guards
  and tests, in exchange for unattended, bounded monitoring.
- **Authority:** recommendation approved by Mark (2026-11-29).
- **Status:** verified. Governance PR #21 merged. Implemented in F03 increment A, merged in
  PR #22 after independent full review and exact-head CI.
- **Verification:**
  - static guard: deletion only in `internal/history/prune.go`;
  - tests proving neighbouring files, plans, audit records and outside targets survive;
  - F03 PR 1 review and CI.
- **Revisit if:** pruning ever touches a file outside the history directory, if history needs to
  be kept for audit purposes, or if a scheduler wants to run `watch` unattended (F08).

### DR-006 — `status` and `doctor` write nothing; only `watch` records

- **Trigger:** the first independent spec review flagged that recording from `status` conflicts
  with Principle I, and that concurrent recorders race.
- **Decision and rationale:** `status` and `doctor` take no lock and write nothing, so they are
  provably non-mutating. Only `watch` records, under the state lock, and re-reads the alert state
  while holding it.
- **Alternatives:** `status` records by default, or `status --record`; rejected for Principle I
  and for simplicity.
- **Trade-offs:** without `watch`, derived values show "insufficient history".
- **Authority:** delegated project choice.
- **Status:** verified (F03 increment A, PR #22).
- **Revisit if:** operators need history without running `watch`.

### DR-007 — Generic, relative default alert thresholds

- **Decision and rationale:** defaults use capacity fractions, multiples of the CPU count and
  time-to-full. Upstream's absolute gigabyte thresholds are machine-specific (CC-9) and are
  available only as opt-in settings.
- **Alternatives:** copying upstream's numbers; rejected because they are host-specific.
- **Authority:** delegated project choice.
- **Status:** implementing.
- **Revisit if:** real-host use shows the defaults are too noisy or too quiet.

### DR-008 — Deliver F03 in three increments

- **Decision and rationale:**
  - A: host metrics, alert state, history, `status`, `watch` and doctor checks;
  - B: the agent-process view and the kernel-zone counter;
  - C: growth targets and the loopback OpenClaw probe, whose address validation lands with the
    client.

  Each increment is safe alone, and increment A has no network code.
- **Alternatives:** a single PR; rejected on DR-001 grounds.
- **Authority:** delegated project choice.
- **Status:** verified. Increments merged: A in PR #22 (`9bdd125`), B in PR #28 (`c990c14`) and
  C in PR #30 (`44fe966`). A clean rerun on `4c80ef8` failed (DR-018); after PR #32, aggregate
  acceptance (T056) passed on a clean checkout of `b6a5119`
  (`specs/003-resource-monitoring/verification.md`). `specs/003-resource-monitoring/plan.md` lists
  the delivery breakdown.
- **Revisit if:** review shows an increment is too large or depends on a later one.

### DR-009 — Growth measurements in a separate, retention-only series

- **Decision and rationale:** growth baselines (measurements at least 24 hours old) must survive
  the history size cap. A small separate series is pruned by age only.
- **Alternatives:** protecting every segment that holds a growth measurement; rejected because
  it would defeat the cap. Carrying baselines forward inside every record; rejected because it
  inflates records.
- **Authority:** delegated project choice.
- **Status:** verified. PR #30 (`44fe966`): growth records live in their own `g-` segments,
  pruned by retention only; `specs/003-resource-monitoring/verification.md` (increment C).
- **Revisit if:** growth history becomes large enough to need its own cap.

### DR-010 — Proposal: stopping a command's own timed-out helper is not a signal to a host workload

- **Trigger:** the F03 analysis noted a conflict with the letter of "MUST NOT send signals":
  every bounded read-only helper has been stopped on timeout since F01, through the trusted helper
  runner's time limit.
- **Proposal:** state this existing practice explicitly in Principle I. It would cover only
  helpers the command itself started, on timeout or interrupt.
- **Why it is not decided here:** changing binding security policy is outside the 2026-11-29
  delegation. A draft was left out of the v1.2.0 amendment, at the independent review's
  suggestion, so that amendment contains only what the owner approved.
- **Current behaviour:** unchanged. Helpers keep their time limits, as accepted in the F01 and F02
  reviews. F03 specifications describe this behaviour without relying on new governance text.
- **Alternatives:**
  - leaving the text implicit (the current state);
  - removing helper time limits; rejected as unsafe, because a hung helper would hang the tool.
- **Authority needed:** Mark explicit.
- **Status:** proposed; deferred to owner review. The blocker is open but blocks nothing.
- **Revisit:** at the owner's next governance review.

### DR-011 — Harden default state-path ancestor creation

- **Trigger and evidence:** the independent review of the v1.2.0 amendment observed something
  about the existing F02 state code (`internal/state/dir.go`). It creates missing ancestors of
  the default state path with plain `Mkdir`, which follows a symbolic link at an existing
  ancestor. `Open` then validates only the final directory: private, owned, not a link.
- **Current position:** the amendment does not widen the state-directory rules. `watch` uses
  them exactly as `plan` does. A symlinked ancestor is the user's own home layout, so this is a
  hardening item, not a known exploit.
- **Proposal:** validate each existing ancestor and create only the missing tail. Decide
  explicitly whether symlinked ancestors are allowed, since some home layouts use them
  legitimately, and test both cases with fixtures.
- **Alternatives:**
  - refuse any symlinked ancestor; rejected for now because it may break legitimate layouts;
  - leaving it as is (the current state).
- **Authority:** delegated project choice. No permission is expanded.
- **Status:** proposed. Planned as a small state-hardening change, in F03 increment A or a
  follow-up PR.
- **Revisit if:** the state directory is ever shared or reachable by another user.

### DR-012 — Bounded history recovery for alert continuity

- **Trigger and evidence:** during the F03 increment-A review, a case was demonstrated:
  - with a `watch` interval of 33 minutes or more, recorded alert state stays fresh for up to
    twice the interval (2 hours at a 1-hour interval);
  - history was read back only about 65 minutes at the defaults;
  - a crash just after the UTC day boundary can leave the newest history segment with only a
    partial line.

  In that case the still-fresh state in the previous day's segment was ignored. Hysteresis and
  cooldown restarted, and a duplicate alert event could be emitted.
- **Decision and rationale:** when the normal read window holds no valid record, history reading
  looks back at most one more day for the latest valid record. Whether that state is stale is
  still decided by the usual staleness rule. Alert continuity survives a crash at the day
  boundary at the cost of one bounded extra read, which happens only in that case.
- **Alternatives:** keep the earlier deferral and document the limitation (a one-time continuity
  reset after a crash at the day boundary with long intervals). Rejected: the fix is small and
  local, and the limitation would be visible as duplicate alerts.
- **Trade-offs:** reads at most one extra day of history, and only when no valid record is in
  the window. No effect on safety, deletion or recording rules.
- **Regression evidence:** tests for recovering the previous day's state after a boundary crash,
  for recording continuing after a crash remnant is rolled over, and for read-time cutoffs. The
  remaining evidence is a fresh full-scope review and exact-head CI.
- **Authority:** recommendation approved by the owner (2026-12-01).
- **Status:** verified. Merged in PR #22, with the regression tests, a fresh full-scope review
  and exact-head CI.
- **Revisit if:** history retention or segment rollover changes, or very long intervals
  (beyond 1 hour) are allowed.

### DR-013 — Bounded review-convergence choices are delegated

- **Trigger:** review convergence stops in the F03 increment-A review. A deferred finding was
  reopened on a newly demonstrated case, and a spec-alignment correction reversed an earlier fix.
- **Decision:** the implementing agent may select a supported, evidence-backed, bounded resolution
  under the existing delegation:
  - reopen and fix a finding with a demonstrated new case;
  - accept a reversal that realigns code with the specification.

  It records the decision here and in the review cycle's decision file, and resumes through the
  review tool's supported route.
- **Not delegated:**
  - genuine non-convergence (the same issue failing again without progress);
  - security or permission expansion, spending, and anything else outside the delegation.

  These are escalated to the owner. Review guards, issue history, reviewer settings, exact-head
  CI and independent full review are never relaxed.
- **Authority:** Mark explicit (owner clarification, 2026-12-01).
- **Status:** approved.
- **Revisit if:** delegated convergence choices start to repeat for the same issue.

### DR-014 — Documentation check after every pull-request merge

- **Trigger:** delivered increments can leave documentation behind the merged result: user
  instructions, safety notes, task and feature status, and decision records.
- **Decision:** after every pull request merges, including documentation-only ones, the
  person or agent completing the delivery:
  - verifies the merge;
  - checks the affected documentation against what landed;
  - records the result in the existing delivery or acceptance evidence.

  Known documentation changes go in the original pull request. Corrections found afterwards go
  through a reviewed follow-up pull request with exact-head CI. When nothing needs to change,
  the reason is recorded and no pull request is opened. Prose follows plain-writing rules that
  never weaken identifiers or safety requirements. Constitution v1.3.0 (MINOR: adds mandatory
  workflow guidance) and the working checklist in `CLAUDE.md`.
- **Alternatives:**
  - a periodic documentation sweep, rejected because drift would accumulate between sweeps;
  - a documentation pull request after every merge, rejected because it would produce
    recursive, empty pull requests.
- **Trade-offs:** a short check per merge in exchange for documentation that matches each
  merged result.
- **Authority:** Mark explicit (2026-12-01).
- **Status:** approved. The rule takes effect when the pull request that adds this entry merges.
  Its own post-merge documentation check is the first application.
- **Revisit if:** the check routinely finds nothing, or its cost blocks small changes.

### DR-015 — Project verification skill, checked after every merge

- **Trigger:** the owner asked for a scripted way to drive the real CLI and keep proof
  (2026-12-01), generated with the `create-verification-skill` skill and maintained with
  `maintain-verification-skill`.
- **Decision:** the canonical skill lives in `.agents/skills/verify-agent-reaper/` (instructions,
  the `scripts/verify-reaper` helper and a feature map under `features/`). Claude Code reaches
  it through the relative symlink `.claude/skills/verify-agent-reaper`; there is no second copy.
  The helper:
  - builds the binary and the fixture program with the repository's own `make build` from one
    checkout, chosen in one place (`VERIFY_CHECKOUT`, default: the checkout holding the skill);
  - accepts only checkouts of this repository, builds with `GOFLAGS=-mod=readonly GOWORK=off`
    and metadata pinned to the recorded head, and refuses a build during which the working
    tree changed;
  - records checkout, branch, head, clean or dirty state, a tree fingerprint, and whether head
    is on `main`, so branch-local work is never reported as merged or released;
  - runs every command with an isolated HOME, policy and 0700 state directory;
  - drives only fixtures it started: creating a cleanup plan needs `--only` pids that are live
    fixtures with their recorded identity (`plan list`, `plan show` and `plan --escalate` are
    exempt; an escalation plan holds only survivors of an earlier plan), and every `apply`
    first runs `guard-plan`, which confirms every planned member is an unchanged fixture of the
    run;
  - in `cleanup`, stops fixtures only after an identity match, never by name and never close
    to their own TTL exit (a plan's `apply` signals through agent-reaper's own revalidation
    after `guard-plan`, without that deadline rule);
  - keeps owner-only evidence under `.verify/evidence/<run>/` (git-ignored) after cleanup, and
    reduces host-wide `scan` output to the run's fixtures before it is kept as evidence (the
    raw output in run scratch is deleted right after).

  After every merge, the post-merge check in `CLAUDE.md` decides whether the merged change
  could make the verifier stale (commands, options, output, defaults, policy, safety behavior,
  features, build or checkout paths, fixtures, harness assumptions). If so, run
  `maintain-verification-skill` on the canonical skill, editing only the skill, map and helper,
  and report product regressions separately. If not, record the reason and leave it unchanged.
- **Alternatives:**
  - relying on the Go end-to-end tests only, rejected because they do not leave per-run proof
    of a named checkout and head for reviewers;
  - a hand-written runbook, rejected because the owner asked for the generator's skill and
    its proof standards.
- **Implications:** the helper sends real signals, but only to fixtures it started, guarded by
  plan membership and identity. Signals still go by pid after an identity check, so the
  residual window in `docs/safety/process-identity.md` applies to fixtures ended by something
  else. The run policies raise only the `orphans` category inside the run; report-only
  behavior is proven in the same recipe with a policy that leaves every category in `report`
  mode. Requires bash, Go and `jq`; installs nothing.
- **Proof:** on 2026-12-01, on the reviewed head, the default run (cleanup plans flow with
  report-only, escalation, read-only status) passed 21 of 21 assertions with no fixture left
  running, and a disposable-worktree run with a marker passed 11 of 11. Evidence stays local
  under `.verify/evidence/`; it is not committed. Independent review (`review-loop --final`,
  20 passes) finished with no findings on head 74599dd; exact-head CI run 46644049732 passed.
- **Authority:** Mark explicit (2026-12-01).
- **Status:** verified. PR #26 merged as 0903b05 (identical to the reviewed head 74599dd).
- **Revisit if:** the helper's bash or `jq` needs fail on Linux CI hosts, or the map drifts
  from the CLI between merges.

### DR-016 — Agent-process view choices (F03 increment B)

- **Trigger and evidence:** implementing FR-012…FR-016 and FR-024 (tasks T033–T038) left
  choices the spec does not settle.
- **Decision and rationale:**
  - Membership: the view counts every process the F01 classification marks agent-related with a
    recognized harness. This includes multiplexers, browsers and terminal apps, with their own
    harness names. A process that only an operator protection rule makes agent-related has no
    harness and is left out. It adds no second rule set (research R12, Principle X).
  - Runaway candidacy matches F02: the `plan --runaway` command is suggested only when activity
    is the only thing keeping the process from being an orphan candidate. An idle orphan
    candidate over a threshold is reported as planned in the `orphans` category instead.
  - Open-file counts on macOS stream the `lsof` output and count it line by line, so a process
    with very many descriptors cannot make a sample buffer unbounded output.
  - Threshold comparison: memory, open-file and CPU flags use "at or over" the
    `cleanup.runaway` thresholds, as FR-015 states. F02 planning uses "over". A process exactly
    at a threshold can be flagged here and then not planned; the suggestion text already says
    that `plan` re-checks it over its own stability window.
  - High CPU without recorded persistence is shown as "high CPU" and is not a runaway flag. It
    raises no alert, and the text output gives it no plan command. The JSON entry still carries
    its candidacy as data.
  - Alerting: each listed process is its own subject, `agent:<pid>:<start>`. Memory, open-file
    and persistent-CPU flags are warnings (FR-018). Agent subjects and the agent-view
    availability subject (`agents`) are not host metrics, so they never make the overall state
    unknown. A subject in a warning tier keeps its tier and shows as unknown while the evidence
    is missing: the view is unavailable, or the process is still running with an unreadable
    memory, CPU or open-file reading, listed or not. It recovers through the usual
    `clear_samples` only on readings below every threshold, or when the process has exited.
    Subjects at `ok` that leave the view are dropped. The text output names every retained
    warning.
  - Collection: the agent view is its own group within the sample time budget. It uses the F01
    collector with the policy sampling window. A failed or cut-off collection makes the view
    unavailable with the reason, never empty.
  - Recording: history stores only the data-model.md projection (identity with an executable
    hash instead of the path, harness, protection, RSS, CPU and open files), plus the totals and
    top lists. Names, roles, flags, reasons, suggestions and mode text are never recorded.
- **Alternatives:** count only the four agent harnesses (rejected: it hides MCP servers, browsers
  and multiplexers that FR-012 calls recognized harnesses); use F02's strict "over" (rejected:
  FR-015 says "at or over"); drop a warned subject as soon as its process leaves the view
  (rejected in review: it bypasses retained tiers and `clear_samples`).
- **Trade-offs:** the per-process subjects can produce many events when thresholds are lowered
  far below defaults. Status and watch remain read-only towards processes: no plan, no ledger
  record, no signal (FR-016, SC-009).
- **Authority:** delegated project choice (2026-11-29 delegation).
- **Status:** verified. Merged in PR #28 (`c990c14`) with its regression tests, a full-scope
  independent review and exact-head CI.
- **Revisit if:** F02 changes its threshold comparison, or operators find per-process subjects
  too noisy.

### DR-017 — Growth targets and the loopback probe (F03 increment C)

- **Trigger and evidence:** implementing FR-031…FR-036 (tasks T043–T054) left choices the spec
  does not settle.
- **Decision and rationale:**
  - Growth records: a pattern target records its total and one record per matching immediate
    subdirectory, all with the measurement's start time. A hard-linked file shared by two
    subdirectories counts once, in the first one walked. A failed measurement is one record with
    its status and no size. Records hold a definition hash of path and pattern, never the path.
  - Scheduling: one goroutine in `watch` measures due targets one at a time, never-measured
    first and then oldest first. A measurement is due when its last one, of any status, is at
    least `growth_interval` old, so a failing target is not retried at every sample. Completed
    measurements wait until the next recorded sample; if that sample is not recorded (for
    example a busy lock), they wait for the one after. Growth lines are appended before the
    sample line in the same locked step.
  - Validation: growth lines are validated on read like sample records. An invalid or damaged
    growth line stops recording until it is inspected, as for samples (constitution Principle
    I).
  - Alerting: each target is a `growth:` subject, warning at or over the alert size. A matched
    subdirectory is a subject only while its growth is not clear of the alert size or it is
    already in a warning tier (so it still recovers through `clear_samples`), at most 32 per
    target with warning tiers first. Every observed subject is stored in the state recorded
    with each sample, and a pattern can match thousands of directories; without a bound one
    sample could exceed the 1 MiB history line limit and stop recording. A warning
    subdirectory missing from the latest successful measurement gets a recovery observation, so
    it clears through `clear_samples` with a recovery event; when the target's latest
    measurement failed it is unreadable and keeps its tier, like agent subjects. Stale alert
    state (FR-023) is not used to choose or carry growth subjects.
  - Recording: a sample or growth line longer than the history line limit is refused before
    anything is written, so growth is never recorded without its sample and stays pending. A
    step's growth lines are appended as one batch, with one write and one flush per segment, so
    a pattern matching thousands of subdirectories does not hold the state lock for thousands
    of flushes. Baselines are looked up per series from an index built once per view. If the
    sample append fails after its growth lines were written (for example an I/O error), the
    growth stays recorded and is evaluated with the next recorded sample; it is not requeued,
    which would duplicate it. Two appends to two files cannot be made atomic without a journal
    or a single combined series, left as a follow-up if such failures are seen.
  - Retention: with growth targets configured, `retention` must be at least twice
    `growth_interval`. The latest measurement's baseline is the previous one, up to
    2 × `growth_interval` old when the next replaces it; shorter retention would prune it and
    drop the growth reading (and any warning) without recovery. Alternative rejected: keeping
    growth segments past retention, which would break the retention promise.
  - Identities: a label changed by redaction gets `#` and 8 characters of the definition hash
    (never derived from the label itself). Subdirectories whose names sanitize alike are merged
    into one record with their summed size; a numbered suffix would move to another directory
    when one disappears, and a hash of the raw name would let a guess be confirmed.
  - Time limit: each walk runs in its own goroutine. At the target's time limit the runner
    records `timeout` and moves on even when a filesystem call is blocked in the kernel (for
    example on an unresponsive network filesystem), which no context can interrupt. While that
    walk has not returned, the target records `timeout` again without starting a second walk,
    so at most one abandoned walk exists per target. A walk that returns only after its limit
    is a timeout too, never a size. Growth and the gateway probe are not host metrics, so neither makes the
    overall state unknown. The probe is one categorical subject, `probe`, critical when not
    healthy.
  - Display: status JSON gains a `growth` array (label, alert size, total, subdirectories and
    the largest growers). Text status also lists a subdirectory kept in a warning tier that is
    not in the latest measurement ("not in the latest measurement"), and the watch line counts
    a target when its total or any subdirectory warns. `history.in_progress` covers the growth
    series too. `sample.probe` shows the address and timeout; history drops both.
  - Probe addresses: the scheme must be written exactly `http://`; a percent-encoded path and
    any host not spelled exactly `127.0.0.1`, `[::1]` or lower-case `localhost` are rejected,
    including other spellings of the IPv6 loopback (`[0:0:0:0:0:0:0:1]`), IPv4-mapped and zoned
    addresses. The probe runs beside the sample, outside the sample time budget, bounded by its
    own timeout, which also covers reading the first 4 KiB of the body: a 2xx response whose
    body stalls is a `timeout`, not healthy.
  - Testing: other-filesystem exclusion is proven with a stat seam that reports a different
    device for one directory; a real mount point is tested only when the environment names one
    (`AGENT_REAPER_TEST_MOUNT`), because tests cannot mount filesystems without privileges. The
    growth e2e test runs `watch --count 2`, not 1, so the background measurement is always
    recorded.
- **Alternatives:** measure growth inside the sample budget (rejected: FR-032 forbids delaying
  sampling); retry failed measurements every sample (rejected: a denied target would be walked
  continuously); record the probe address (rejected: FR-036).
- **Trade-offs:** a target redefined in policy starts a new baseline, so its growth is
  `insufficient history` for at least 3 hours. A measurement finishing just after the final
  sample of a counted `watch` run is discarded.
- **Authority:** delegated project choice (2026-11-29 delegation). Mark approved the
  exact-spelling loopback restriction on 2026-12-03.
- **Status:** verified. PR #30, merged as `44fe966` after an independent full review (pass 7)
  and exact-head CI (run 47120314539); `specs/003-resource-monitoring/verification.md`
  (increment C and aggregate acceptance). The deferred follow-up stays open: growth already
  appended is kept when the following sample append fails (see Recording above).
- **Revisit if:** operators need growth for targets on network filesystems, or a gateway needs
  authenticated health checks (out of scope by D-19).

### DR-018 — Bounded macOS privacy-permission check in `doctor`

- **Trigger and evidence:** the clean T056 rerun on `4c80ef8` (2026-12-04,
  `specs/003-resource-monitoring/verification.md`). `doctor` checks Full Disk Access by opening
  `~/Library/Application Support/com.apple.TCC`. The code assumed this open never blocks, but
  it stayed blocked in `open(2)` for over 9 minutes on macOS 26.5, so `doctor` hung. The cause
  was not proven; a pending privacy prompt for a new binary is the likely one.
- **Decision and rationale:** the check stays, with the same path and meaning, but the open runs
  in a child process of the same binary (`internal/proc/self_unix.go`, `RunSelf`). The child
  gets only two environment variables, the path and a 5 s limit. It opens and closes the path
  and exits with a status for opened, denied, missing or another error; if the open has not
  returned by the limit, the child exits by itself, which also ends the blocked open. Nothing
  signals it. `doctor` waits for it by polling `wait4` with `WNOHANG`, with no goroutine and no
  blocked thread, and reads its error output from a pipe only after reaping it. On timeout
  `privacy-protected-folders` is `unavailable` with "Full Disk Access unknown: the read-only
  check timed out".
- **Bound on blocked work:** `doctor` waits at most the limit plus 1 s in every case. If the
  child has not exited by then (it could not complete its own exit), `doctor` closes its end of
  the pipe and stops waiting. Nothing of the child remains in `doctor`'s process except its
  process-table entry: no goroutine, thread or descriptor. The child is re-parented to the
  system and collected when it ends. No user-space call can end a process whose exit the kernel
  is holding, so this is the strongest bound available; the earlier `exec.CommandContext`
  version would instead have left two goroutines and a thread blocked in `wait4`.
- **Alternatives:**
  - an in-process open with a timeout: rejected. A goroutine blocked in `open(2)` cannot be
    stopped, so it would be abandoned with its thread and descriptor.
  - `exec.CommandContext` with a kill at the limit: rejected after review. If the child does
    not exit, its `Wait` and context goroutines stay blocked for good.
  - running a fixed system program (for example `head -c 0`): rejected. Denied and missing
    would have to be told apart by parsing its error text.
  - skipping the check or reporting it unknown without trying: rejected. It would hide a real
    limit of scheduled jobs, and the owner asked to keep it.
- **Safety and resources:** no permission is requested or added, and no signal is sent. The
  child is the running binary, not a program found on `PATH`. A new lint check allows a direct
  process start (`os.StartProcess`, `syscall.ForkExec`, `syscall.Exec`) only in `self_unix.go`;
  it previously covered only `os/exec`. One extra short-lived process per `doctor` on macOS;
  none on Linux, which has no such check.
- **Tests:** `internal/doctor/privacy_test.go`. Opened, denied (mode 000), missing and nested
  refusal. A FIFO with no writer as an open that never returns: the child ends itself at the
  limit and is reaped (`kill(pid, 0)` is `ESRCH`), and no goroutine or descriptor remains. A
  child that ignores its limit, standing in for one that cannot exit: the probe returns at the
  hard bound with no goroutine or descriptor added, the child is still alive at that point, and
  it later exits normally (never signalled). A timeout reports `unavailable` and "unknown". No
  test opens anything under the real home directory; the `internal/cli` tests run with a
  private `HOME`.
- **Authority:** Mark approved the recommendation on 2026-12-04 (bounded check, timeout
  reported as unknown, no permission change and no skipped check).
- **Status:** verified. PR #32 (`b6a5119`); CI runs 47283052584 (head) and 47285333090
  (merge); the clean T056 run passed `TestDoctorStateDirFlag` and the privacy tests.
- **Revisit if:** a child is seen not to exit after its limit, or macOS offers a
  non-blocking way to check Full Disk Access.

### DR-019 — Private dashboard-authentication bookkeeping

- **Trigger:** F04 proposes an owner-only `dashboard-token`, but constitution v1.3.0
  Principles I and II authorize only plan bookkeeping and monitoring history. The plan's
  unconditional compliance pass was incorrect.
- **Decision:** add a narrowly bounded dashboard-authentication exception in v1.4.0 (MINOR,
  following the bounded state-write precedent in DR-005). Explicit foreground `serve` may
  create its private state directory and state lock under existing rules and create or
  replace only the fixed token file. Directory mode is 0700; token-file mode is 0600. Each
  write is atomic, bounded and serialized by the existing non-blocking state lock, held only
  for that write (Principle VII); read-only page and authentication requests never take or
  probe the lock. The write may create one private temporary file with the fixed name
  `dashboard-token.tmp`, which it renames over the token file or removes; a leftover file
  with that exact name from an interrupted write may be removed by the next locked write
  after the same checks. No other stale-file sweep or token-file deletion is authorized.
  Each `serve` accepts only the token it generated (digest in its own memory), each token
  serves at most one login, and a token replaced by another `serve` fails closed for the
  earlier process.
- **Safety:** refuse hostile links, path escapes, unexpected owners/types and multiply linked
  token files; fail closed on unsafe existing state. Never print, log, render or commit the
  token, or put it in URLs, plans or history. Consumption and expiry invalidate it without
  deleting the file. No workload, neighbouring file, plan, audit or history write is added.
  Existing binding restrictions, Host checks, one-time-token exchange, session protections,
  Origin and CSRF checks remain mandatory. This decision grants no broader bind permission.
- **Alternatives:** print a token (rejected: secret-output requirement); silently treat the
  token file as read-only (rejected: it is a host filesystem mutation); defer all security to
  review (rejected: review is a backstop, not a guarantee).
- **Trade-offs:** one private authentication artifact and filesystem/concurrency tests, in
  exchange for login without putting credentials in terminal output. No new dependency,
  installed service, spending or host permission expansion.
- **Authority:** recommendation approved by the owner; bounded product-security design may
  be decided during pre-v1 development, with material security risks escalated. This does not
  waive review, CI, acceptance or access controls. Private operational authority stays outside
  the repository.
- **Status:** approved. The amendment merged in PR #34 (`d768e95`) after an independent full
  review (clean final pass) and required CI on the exact reviewed head; the merged tree matches
  that head; post-merge CI on `d768e95` passed. This clears the F04 implementation gate.
  F04 increment A implements the write (`internal/dashboard/auth.go`, `WriteTokenFile`) with
  the hostile-file, busy-lock, flush-failure and read-only proofs recorded in
  `specs/004-secure-dashboard/verification.md`. It merged in PR #36 (`bcf8c48`); not
  released. F04 aggregate acceptance (T047) is still required.
- **Post-merge check (PR #34):**
  - The constitution, product plan (§2, SC-1, SC-2) and roadmap (CC-1, CC-2) were read back
    on `main` and match v1.4.0; no change needed.
  - This register's DR-019 row and status were stale ("merge pending"); corrected here.
  - `README.md` still describes `watch`'s v1.2.0 exception correctly and documents no
    `serve`, so no change is needed until F04 ships.
  - ADR 0002 is the historical v1.2.0 record and is left unchanged.
  - The verification skill (`SKILL.md`, `features/`, `scripts/verify-reaper`) is still
    accurate because no command, option, default or output changed.
  - The F04 spec and plan are not on `main` yet; their constitution check goes with F04
    increment A.
  - Remaining gaps: the F04 implementation and its token-file proofs.
- **Verification required:** independent full review, exact-head required CI, normal protected
  merge and post-merge documentation check. F04 must additionally prove hostile-file refusal,
  token secrecy, bounded serialized writes and unchanged neighbouring files using fixtures.
- **Revisit if:** implementation needs more filesystem authority, a material vulnerability is
  found, authentication can be bypassed, exposure broadens, or before v1 readiness.

### DR-020 — Dashboard request-head limits

- **Trigger:** the F04 increment A review loop stopped (pass 2, convergence). Pass 1 found
  that the Go standard library's own 431 for an oversized request head carries none of the
  dashboard's security headers, so the 16 KiB limit moved into the dashboard's handler.
  Pass 2 found that the handler sees headers only as parsed (whitespace trimmed), so raw
  heads up to the library's backstop were accepted while the contract said 16 KiB.
- **Decision (option A):** keep the behaviour and state it precisely. The handler limits the
  request line and headers, as parsed, to 16 KiB and answers 431 with the security headers.
  The library's `MaxHeaderBytes` (64 KiB plus its fixed 4 KiB allowance, 68 KiB raw) is the
  raw backstop. Responses the library generates itself before any dashboard code runs (raw
  head over 68 KiB, malformed request) are a documented exception to the security-header
  guarantee; they carry no content.
- **Alternatives:** a 16 KiB raw limit in the library (exact bound, but that refusal loses the
  security headers again); a per-connection wrapper with custom request-head parsing (exact
  on both, rejected: more code and risk than it removes); leaving the loop stopped.
- **Implications:** header size stays bounded (FR-052), at 68 KiB raw rather than 16 KiB; the
  exception responses have no body content, so nothing can be framed or sniffed from them.
  No exposure, permission or dependency change.
- **Authority:** owner choice after the convergence stop; comparable bounded pre-v1 review
  dispositions are delegated and recorded here.
- **Verification:** `TestRequestLimitsOverTheWire` (17 KiB and many-header heads get 431 with
  security headers; a whitespace-padded 20 KiB head is served; a 70 KiB head gets the
  library's own 431 without them); `contracts/serve.md`, research R8; fresh independent full
  review and exact-head CI before merge.
- **Revisit if:** the standard library offers a hook for its own error responses, or the raw
  backstop is shown to allow a material resource problem.

### DR-021 — Session cookie scoped to a secret per-session path

- **Trigger:** F04 increment A review pass 6 (P1). Browsers match cookies by host name and
  ignore the port, so the dashboard's `Path=/` session cookie would also be sent to any other
  service the user opens on `127.0.0.1` or `localhost` (for example an agent's dev server),
  which could replay it with an allowed Host and read the dashboard.
- **Decision:** each session gets a second random value, its path prefix (32 bytes,
  base64url). Login redirects to `/s/<prefix>/`; the cookie is `Path=/s/<prefix>/`; every
  authenticated page and logout live under that prefix, and a session is accepted only there
  (constant-time comparison). `/` and other paths are unauthenticated (login page, 401).
- **Alternatives:** `__Host-` cookie prefix (requires `Secure`, unusable on plain loopback
  HTTP); a per-port cookie name (still sent to every port); a distinct loopback address per
  dashboard (not portable: macOS configures only `127.0.0.1` by default); a token in the URL
  without a cookie (rejected earlier: history and logs would hold a full credential).
- **Implications:** a sibling service never receives the cookie because the browser only
  sends it for the secret path, which never leaves the dashboard (no other-origin links,
  `Referrer-Policy: no-referrer`). The prefix is visible in the address bar and history but is
  not a credential on its own. Bookmarks of authenticated pages stop working after the session
  ends. No exposure, permission or dependency change; increment B's pages use the same prefix.
- **Authority:** delegated bounded pre-v1 security-contract choice (narrows exposure); recorded
  here.
- **Verification:** `TestSessionBoundToSecretPrefix`, AP-5 "cookie outside prefix" (e2e), the
  existing session and CSRF tests under the prefix; fresh independent full review and
  exact-head CI before merge.
- **Revisit if:** the dashboard gains TLS on loopback (then `__Host-` with `Secure` is
  possible), or browsers start scoping cookies by port.

### DR-022 — Unconfirmed anchor problems on the lock-free audit page

- **Trigger:** F04 increment B review pass 12 stopped on a conflict. Earlier passes required
  anchor problems that persist on an unchanged ledger to be reported, never hidden; pass 12
  showed that the same state could be a write that has not yet updated its anchor. The
  dashboard must not take or probe the state lock (FR-021, FR-046), and without the lock the
  two cannot be told apart.
- **Decision:** the dashboard re-reads the ledger briefly. Anchor problems of the kind a
  concurrent append can cause (a missing or stale anchor) that do not change across the
  re-reads are shown as unconfirmed: every problem stays listed, the page says they are
  possibly damage or possibly an unfinished write, and it points to `agent-reaper audit`,
  which takes the lock, for the definitive check. Growth between re-reads still means a write
  in progress; a ledger that gets smaller, and every other problem, remain damage.
- **Alternatives:** report the state as damage (false alarm while a write stalls before its
  anchor update); retry for longer before deciding (narrows the window, still a guess, and
  holds page requests longer); probe the lock (rejected: page loads could make a CLI `plan` or
  `apply` fail with "state lock busy").
- **Implications:** nothing is hidden and nothing is claimed beyond what a lock-free read can
  show. The CLI `audit` output and its JSON are unchanged; the flag exists only on the
  dashboard page. No exposure, permission, dependency or resource change.
- **Authority:** owner choice after the review convergence stop; recorded here.
- **Verification:** `TestViewWithoutLockStableTransientUnconfirmed`,
  `TestViewWithoutLockPersistentAnchorDamage`, `TestAuditUnconfirmedTransientState`; fresh
  independent full review and exact-head CI before merge.
- **Revisit if:** the dashboard gains a lock-free way to see whether a writer is active, or
  the ledger format records an append's progress.

### DR-023 — Keep one roadmap and link it from the README

- **Trigger and evidence:** after PR #41, the roadmap's closing table still marked F03
  increments pending and its starting invocation pointed to F03. The feature records already
  recorded F03 and F04 aggregate acceptance. The README linked the roadmap only through the
  word "planned" in the disk-cleanup warning.
- **Decision and rationale:** keep `docs/spec-kit-feature-roadmap.md` as the canonical roadmap.
  Put its single feature-status table first, link each created feature to its native
  verification record, identify F05 as next in sequence and add a named README link. Keep
  detailed scope, ordering, dependencies and safety gates in that document.
- **Alternatives:** rename the README link only (leaves stale roadmap instructions); add
  `ROADMAP.md` (a duplicate can drift and a pointer adds a hop); create a project board or
  external tracker (no demonstrated coordination need justifies another maintained view).
- **Implications:** documentation only. No commands, configuration, permissions, feature
  scope, implementation order, runtime actions or release state change. Roadmap delivery
  status does not change historical spec or decision status. G3 remains a cloud
  live-verification condition; G4 remains separate real-host rollout approval.
- **Authority:** Recommendation approved (2026-12-18).
- **Status:** approved. Implementation must pass independent full current-head review and
  required exact-head CI before merge. This entry records the decision, not a CI receipt.
- **Verification and maintenance:** check feature rows against merged PRs and native
  verification records, resolve relative links and preserve the alpha warning. The PR author
  includes status changes with the relevant feature; after every merge the delivery reviewer
  checks the actual merged diff under DR-014 and `CLAUDE.md`, updating the row for new
  increments, acceptance, failed reruns, blockers, scope or release evidence. Record the
  post-merge check in existing delivery evidence or a private handoff, not a receipt-only PR.
- **Revisit if:** readers still cannot find the roadmap, a consumer requires `ROADMAP.md`, or
  parallel delivery repeatedly obscures ownership or blockers. Any future board should derive
  its view from issues rather than replace the repository's evidence-backed roadmap.

### DR-024 — Disk request authority

Principles I and II previously allowed no independent record of a reply. Using monitoring
history for that purpose would mix delivery state with samples that can expire. The
v1.5.0 proposal permits only bounded private incident, request and reply records and
explicitly authorized review messages. It leaves all deletion and audit safeguards intact.
A full store stops contact. Reports stay read-only. No route, credentials or new service
ships with the preview. See [the delivery plan](../../specs/005-disk-requests/plan.md)
and [fixture checks](../../specs/005-disk-requests/quickstart.md). Revisit before enabling
delivery once provider identity, audit and crash tests pass.

### DR-025 — State directory fixture under restrictive umasks

The baseline TestCreateFlushesEveryNewLevel assumed that requesting 0755 always
created 0755 ancestors. An inherited umask of 077 yields 0700. The test now compares
both ancestors with a 0755 control directory created in the same fixture. It rejects
group or other writes, checks the final directory is 0700 and retains every parent
flush assertion. This avoids changing a process-wide umask or widening runtime
permissions. The original assertion failed locally under 077 and the revised race
test passed. Revisit if the ancestor creation policy changes. See
[issue 43 verification](../../specs/005-disk-requests/verification.md).

### DR-026 — Provisional disk pressure display

A replacement volume at 16% free can inherit a critical tier and step down to
warning without crossing the 15% warning threshold. F03 then resets the tier
start time. Following that timestamp through bounded samples can lose the remount.
Extending the preview window cannot guarantee the original identity survives.
Increment A therefore uses ordinary status history, reports available bytes and
labels F03 tiers provisional. It makes no persistence or device lineage decision
and has no effects. Revisit in C when durable incident evidence can establish
continuity. FR-001 and FR-009 remain mandatory before contact is enabled.
See [the regression traces](../../specs/005-disk-requests/verification.md).

## DR-027 — Foreground disk inventory and operator review

2026-12-30. Recommendation approved for #43. The CLI shape and limits are
delegated project choices under review. Keep deep traversal out of the F03
watch loop. A separate explicit sweep can check capacity before walking,
bound the cost across roots and show coverage gaps. Use the existing x/sys
directory operations and F03 default free-space evaluation. Inventory all
regular-file usage in scope. Names alone cannot establish ownership.

Keep approval, local acknowledgement and independent comparison in one
foreground process. This avoids storing unauthenticated responses or
mistaking a local statement for an owner reply. Restart loses the review.
A measured gain can coexist with unrelated writes or moves. Revisit storage,
delivery and verification when F05, F06, F08 and F09 and the C safety gates
are accepted. See [fixture evidence](../../specs/005-disk-requests/verification.md).

## DR-028. Operator custody of incremental sweeps

2026-12-30. The owner requested read-only resumption for #43. The CLI and
limits are delegated choices under review. A private on-disk cache would
require write authority. Instead the operator carries a bounded token via
JSON output and stdin. A checksum detects damage. It cannot prove origin.
The token contains hashed components, inode ranges and historical totals.
It supplies no path to open and cannot authorize review or cleanup.

Rechecking every earlier file made later calls too expensive. F resumes
one directory page at a time and bounds the stack by depth. A restart
may reread names in a wide directory. It checks component identities and
mounts under the supplied root. The next pass measures files again because
a nested edit need not change any directory timestamp. Keep prior bytes
out of current observations even when no change is visible.

Rotate root shares. Allow eight traversal workers and reserve one extra
slot for final root checks. Without that slot, eight stalled opens could
force every restart to repeat the same timeouts. A stalled final check
still costs the current slice. Recheck exhausted parents after descent
because a new sibling can appear after the last directory read.

Limit the token to 13 MiB. Skip files the inode table cannot track. Revisit
directory offsets and storage costs if name reads or sparse inode numbers
regularly exhaust these limits. See the [contract](../../specs/005-disk-requests/contracts/cli.md#increment-f)
and [fixture evidence](../../specs/005-disk-requests/verification.md).

## DR-029. Watch reports rapid disk loss

2026-12-31. The owner requested an independent #43 increment for drops
above 2 GiB within 15 minutes at any capacity. The sampling limits and
accounting rule are delegated choices pending review.

Under the watch lock, compare each device with its highest fresh reading.
A fixed baseline misses a rise inside the window. At the owner's request,
store each sample's effective `max_gap` without an active marker. Suppress
a repeat only when the previous drop qualifies under both its recorded
setting and the current one. A looser setting alone could turn a stale
reading into a crossing that never fired. A tighter setting can break
continuity with an earlier alert.

2027-01-01. The owner requested unique alert identities across watchers.
For G, reserve each alert with a random ID and device in the existing
sample line. A timestamp can identify another writer's sample, and a
local retry can outlive its baseline. Instead, on append error, reopen
sample history read-only while holding the lock. Return alerts only
for an exact, validated readback. This costs an extra read on a failed
crossing and adds no files or services. Keep the error and skip pruning.

The claim covers the recorder's return to watch. A failed readback,
crash or output failure can lose an alert. Revisit if consumers need
acknowledgements or durable replay. Focused synthetic tests passed
locally. Independent review and CI remain open.

Keep `loss_max_gap_ns` in integer nanoseconds so restarts recover the exact
policy limit. This is the only duration exception in private sample history.
Round the watch interval in seconds to the nearest nanosecond on read.
Truncation can mark a sample stale at exactly twice the interval.

Keep this signal separate from pressure tiers so it cannot close an
incident or trigger contact.

A mount can change between two path lookups. Read capacity and device
number through one descriptor to keep both readings on the same volume.
Requiring a directory would break existing file targets and refusing
links would exclude symlinked homes. Linux uses `O_PATH`. macOS opens
directories for search only. For a regular file, macOS opens its resolved
parent and checks the file's type, inode and device relative to that
descriptor. The devices must match. This avoids opening a device if it
replaces the file during lookup.

When the pressure window is shorter than 30 minutes, watch reads sample
history separately under the lock. The extra 15 minutes let it check the
previous sample's peak. Only the last 15 minutes feed the current loss
comparison. The extra read leaves pressure and swap evaluation unchanged.
`status` and `doctor` check the same sample segments for damage so they
can explain why recording stopped, even across midnight UTC.

Describe a rise as temporary or sustained only when intermediate readings support
that conclusion. Two endpoints alone cannot show how long it lasted.

The growth schedule allows at most one walk per hour. Operators can
select up to eight small directories for paired measurements instead.
They share 2,048 entries and 250 ms within the host sample budget.
Only complete totals and opaque identities enter comparisons. One
timeout stops these walks for the session to bound stalled workers.
No paths or file names enter the new records.

Counting only the largest positive allocation change can understate
growth across separate trees. Summing them can count nested trees twice.
Host swap use cannot establish disk allocation on a particular volume.
Revisit the estimate if independent extent or writer evidence becomes
available. See the [contract](../../specs/005-disk-requests/contracts/cli.md#increment-g)
and [fixture results](../../specs/005-disk-requests/verification.md).

### Awake comparisons and CPU advice (#49, 2027-01-02)

Delegated project choice, proposed for F03. Compare monotonic readings in one process
rather than subtracting wall times or persisting host counters. This costs one previous
window per recognized process and resets on restart. Use the largest demand signal
instead of adding overlapping measurements. Reserve one CPU for other work.
The estimate cannot authorize actions. Revisit the reserve if workload measurements
show systematic overestimates. See the F03 quickstart for regression tests.

## DR-030. Private disk timeline

2027-01-02. The owner approved opt-in SQLite evidence for #43 H.
[ADR 0003](0003-local-timeline.md) records the proposed custody rules,
costs, alternatives and review conditions. The proposed Go driver keeps
SQLite off state paths and enforces a hard heap limit. Every build gains
the pinned dependencies in go.mod. Supersede DR-029's permanent
timeout stop with one outstanding walk per scope. A slow mount should
not silence every other scope. No delivery, cleanup or migration.

The loss detector can accept a baseline older than the timeline's
two-minute limit between host samples. Keep the alert, mark allocation
coverage partial and omit incident links across that gap. Available
space changes since the crossing still use comparable host readings.
The [CLI contract](../../specs/005-disk-requests/contracts/cli.md#increment-h)
defines both windows. Revisit the limit if the host cadence changes.

For H review, pair file observations before counting disappearances.
Taking the first scope in policy order lost growth when an open file
moved out of a nested directory. Use the latest measured allocation
as the file's next baseline. Otherwise a change in walk order can
count growth twice. Prefer a continuing scope when it saw the same
allocation as the latest comparable walk. A sighting during recovery
can rule out disappearance even when the slot cannot supply a delta.
The indexes use the existing bounded samples. A matching descriptor
still proves access alone. Revisit pairing if the sampler gains
evidence of inode reuse between passes.

Linux bind mounts can give one directory several mount IDs. Keep the
mount in the comparison for each slot. Add an opaque physical root ID
to measured timeline scopes so the incident counts that directory once.
This costs one extra field per measured scope within the same frame
limit. Earlier frames remain readable. If both endpoints lack the field,
distinct bind mounts cannot be identified as aliases. Revisit this
choice if the walker can distinguish independent views of a directory.
See the [fixture results](../../specs/005-disk-requests/verification.md#h-review-of-3b429ef-2027-01-02).

A sync can leave the expected inode in place with the wrong bytes.
Compare the journal with the old image before overwriting the database,
then check both images before removing the journal. This adds bounded
reads through the open descriptors within the same append deadline.
Recheck space on both mounts after SQLite builds the image. Revisit
the cost if these reads interrupt sampling. The
[review fixtures](../../specs/005-disk-requests/verification.md#h-review-of-e379aa2-2027-01-02)
also cover changes in file visibility, competing task declarations
and the loss calculation before pruning.

A stalled walk can see a moved file before the deadline. Keep those
device and inode pairs in memory so another slot cannot report a false
disappearance. The shared entry limit bounds the extra list. Late
results supply no measurements. Check the identities of `timeline` and
`samples` separately because a bind mount can hide their parent.
Derive partial coverage from scope gaps so older frames remain readable
without a summary marker. Revisit the identity checks if the recorder
adds another directory. See the
[review fixtures](../../specs/005-disk-requests/verification.md#h-review-of-1617ff5-2027-01-02).

When two walks report 4 KiB and 8 KiB for the same inode at the
same time, choosing the first can invent 4 KiB of growth on the
next pass. If the latest readings tie and disagree, keep the sighting
and discard the size. Keep other files' baselines. Compare each
frame's slots with the loss baseline before combining aliases so a
new alias cannot hide a coverage gap. Both checks use the existing
bounded observations. Revisit the tie rule if the walker gains a
reliable order for simultaneous readings. See the
[review fixtures](../../specs/005-disk-requests/verification.md#h-review-of-9c2a23a-2027-01-02).

A Linux file bind can expose another database with its original
device, inode and single link. Compare the mount IDs of the open
file, directory entry and parent for the state lock, database and
journal. This adds three Linux metadata calls per attachment check.
Commands that open the state lock now need `statx` mount IDs. Keep
support for a dedicated timeline filesystem. Reject a same-device
bind of the directory. Revisit that distinction if state gains a
persistent identifier that can tie a separate volume to its lock.

A failed vnode lookup can hide a second writer. Withhold links
for the whole frame when any declaration lacks coverage. This can
hide a valid match on an unrelated file. If the lookup succeeds
and only the link count differs, the device and inode still tell us
which file to exclude. Queries apply the coverage rule to older
frames without changing stored bytes.

Keep the existing limit of 64 devices per frame. Taking the first
64 targets could drop the only alert. Reserve slots for alerts first
and report both device and alert omissions. The rapid loss output
keeps every ID. Revisit this limit if operators need more simultaneous
incidents within the 32 KiB frame budget. These choices are part of
the H proposal under review. See the
[review fixtures](../../specs/005-disk-requests/verification.md#h-review-of-7e07d06-2027-01-02).
