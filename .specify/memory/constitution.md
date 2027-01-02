<!-- 1.5.0 to 1.6.0. I and II add the timeline exception. State permits only that SQLite use. No removals or deferred items. -->
# Agent Reaper Constitution

## Core Principles

### I. Observe First

Every command, page and scheduled job MUST be read-only unless it is explicitly executing an
authorized plan. The only exceptions are the plan workflow's own bookkeeping, as defined in
Principle II, the monitoring-history and timeline exceptions, the dashboard-authentication exception
and the disk request exception below. `scan`, `explain`, `status`, `report`, `doctor`, and the dashboard without
actions enabled MUST NOT send signals, delete or move files, run Git commands that change
state, fetch from remotes, or push. Read-only behaviour MUST be proven by tests, not by naming.

**Monitoring-history exception.** `watch` is an explicit, foreground monitoring command. It may
open, and when absent create, the private state directory and its state lock under the same
state-directory rules that already apply to the plan workflow. This exception does not widen
those rules. Except for the timeline below, its only other filesystem mutations are inside the dedicated monitoring-history
directory within the private state directory, where it may:

- create that directory;
- create history segment files and append complete records to them;
- delete only its own history segments that have expired under the configured retention or
  exceed the configured size cap.

These writes and deletions are host filesystem mutations and MUST be treated as such:

- The directory and segment names are allow-listed and bounded.
- Symbolic links, path escapes, unexpected owners and unexpected file types are refused, and so
  are segment files with more than one hard link, so that no file outside the directory can be
  reached.
- Ambiguous or damaged state stops recording rather than deleting.
- Recording is serialized by the state lock.

Outside the history and timeline exceptions, `watch` MUST NOT delete,
rename or truncate any file. This protects the audit ledger and plans.
Its signalling is restricted exactly as for the observe commands named above.

**Timeline exception.** Only foreground `watch --timeline` may create the
private `timeline` directory in validated state and maintain its SQLite
`events.db` and transient `events.db-journal` there. Require the state
lock, 0700 directory and 0600 files. Refuse links, unexpected entries,
owners, permissions, damaged state or low space. Bound processing time,
memory, file sizes including the journal, record count and retention.
Only timeline observations may expire or be pruned. No migration,
repair, workload actions or audit changes. Queries MUST be read-only.
Tests MUST prove isolation and failure behaviour.

**Dashboard-authentication exception.** Explicit foreground `serve` may open, and when
absent create, the private state directory and its state lock under the existing
state-directory rules. This exception does not widen those rules. Its only other filesystem
mutation is creating or replacing the fixed `dashboard-token` authentication file there, with
an owner-only directory (0700) and owner-readable/writable file (0600). Each token write MUST
be atomic, bounded and serialized by the state lock, taken without waiting and released when
the write ends; read-only page requests and authentication requests never take or probe the
lock. For that write, `serve` may create one private temporary file with the fixed name
`dashboard-token.tmp` in the state directory and must then either rename it over
`dashboard-token` or remove it. If an interrupted earlier write left a file with that exact
name, the next token write may remove it, under the lock and only after the checks below; no
other stale file may be swept. These are host filesystem mutations, not workload actions or
plan executions.

Each `serve` process MUST generate its own token and accept only that token, compared against
a digest held in its own memory; it MUST NOT accept a value it did not generate, and a token
is consumed by at most one login. When another `serve` replaces the file, the earlier
process's token becomes unavailable to the operator; that MUST fail closed, never fall back to
accepting the newer value or skipping authentication.

Symbolic links, path escapes, unexpected owners, unexpected file types and multiply linked
token files MUST be refused before writing; unsafe existing state MUST fail closed, not be
repaired by widening permissions. Tokens MUST NOT be printed, logged, rendered in pages,
placed in URLs, plans or history, or committed. Expiry and consumption MUST invalidate the
authentication value without requiring deletion of the token file. No plans, audit records,
history, neighbouring files or workloads may be modified under this exception. Tests MUST
prove these boundaries using task-owned fixtures, including hostile links and unsafe state.
All other dashboard security controls in Principles VI and VIII remain mandatory.

**Disk request exception.** Only an explicitly invoked foreground disk request workflow
may maintain its own incident, request and authenticated reply records in private state.
It MUST use the existing state directory and lock rules, owner-only files (0600), fixed
names, atomic updates and explicit limits on time, bytes, records and retention. It may
expire only its own closed records after retention and deduplication windows. It MUST
refuse links, unexpected types or owners, escapes, corrupt state and unsafe permissions.
Lock contention, storage failure or uncertain delivery MUST stop further sends and give the
operator a reason. Reports and previews MUST neither write these records nor send requests.

Only explicit operator authorization and a configured, authenticated destination for the
freshly verified owner may enable a bounded, redacted review request. Recheck identity,
activity, protection and route before sending. Require durable deduplication before dispatch,
audit under Principle VII and authenticate replies against the request and recipient.
Uncertain evidence MUST yield operator-only reporting. No commands, session input, issue
comments or cleanup authority may travel through this exception. A request or reply MUST
never authorize workload changes. Tests MUST prove isolation, crash safety and refusal on
ambiguous evidence. This exception lets operators track follow-up across restarts while
preserving all deletion safeguards.

Every other command, page and scheduled job remains bound by the rule above. Tests MUST prove
that neighbouring files, plans, audit records and targets outside the directory can be neither
deleted nor modified, including through symbolic or hard links. Whether a scheduled job may run `watch` is decided by the scheduler feature, under this
principle.

Rationale: the tool runs on hosts with live agent services; observation is the core value and
must never carry hidden side effects. Bounded monitoring history keeps unattended observation
useful without unbounded disk growth, and the exception is kept narrow, explicit and tested.

### II. Preview Equals Execution

Except for the bounded operations below, every mutation MUST execute a persisted plan
that lists exact targets, identity snapshots, reasons, evidence and the policy digest.
The operator MUST authorize that plan by identifier and digest. Execution may only skip
targets and MUST NOT add, broaden or substitute them.

Five exceptions apply under Principle I:

- the bookkeeping that the plan workflow itself requires: persisting plans, appending audit
  records, and atomically writing or replacing the tool's own integrity metadata (such as the
  audit anchor), including removing a temporary file that the same write just created;
- the bounded monitoring-history maintenance permitted by Principle I;
- the optional timeline maintenance permitted by Principle I;
- the bounded dashboard-authentication bookkeeping permitted by Principle I, and
- only the bounded disk records and explicit review requests permitted by Principle I.

None may touch workloads, user data or any file the tool does not own. Outside plan execution,
plans and audit records are never deleted. Only timeline observations, monitoring-history segments and expired closed disk records
may be discarded under their respective Principle I limits.

Rationale: a confirmation that differs from what runs is not consent.

### III. Revalidate and Fail Closed

Target identity (process: pid, start time, uid, executable; path: device, inode, type) MUST be
revalidated immediately before each action; any mismatch skips the target. Missing evidence,
permission errors, timeouts or helper failures MUST classify a resource as `unknown`, which is
never actionable. Age, memory use, absence of a TTY, a command-line substring, or PPID 1 alone
MUST NOT be treated as proof of abandonment.

Rationale: PID reuse, races and partial visibility are normal on busy hosts.

### IV. Protect Live Services and Data

Built-in protected classes — agent gateways and their live descendants, MCP servers with live
parents, harness-managed browsers, virtual machines and containers, terminal multiplexers,
the tool's own processes, backups and local snapshots, and Git work that is dirty, untracked
or unpushed — MUST NOT be targetable by any plan. Configuration may add protection; removing
a built-in protection requires a named override that appears in every report. Process groups
MUST NOT be signalled unless every member is itself an eligible target. Defaults MUST NOT
contain host-, author- or machine-specific PIDs, paths, hosts or projects.

Rationale: losing a live service, a restore point or unpublished work is worse than leaving
garbage behind.

### V. Explicit, Bounded Side Effects

Network access, remote providers, scheduler and hook installation, and pushes MUST require
explicit flags or named configuration, MUST be bounded by timeouts, and MUST be visible in
output. Installation MUST back up what it changes, be idempotent, read back its result, and
have an exact uninstall. Background modes MUST NOT promote themselves. There is no telemetry.

Rationale: authority must be granted deliberately and be reversible.

### VI. Secrets Never Leak

Process arguments, environment values, URLs with credentials and secret-bearing paths MUST be
redacted in every output, plan, audit record, log, dashboard page, issue and commit.
Only environment variable names of other processes may be inspected, except that values of
an explicit allowlist of non-secret identifier keys (such as a service-manager label) may be
read; no other environment value may be read into output or storage. Any export or push of files MUST screen for secrets and show the file list first.

Rationale: agent command lines and worktrees routinely contain credentials.

### VII. Auditable Actions

Every executed or skipped action MUST append a record (who/what/when, target identity,
reason, outcome) to an append-only audit ledger with restrictive permissions. Concurrent runs
from the CLI, dashboard and scheduler MUST serialize on a state lock.

Rationale: operators must be able to reconstruct exactly what happened.

### VIII. Secure Remote Surface

The dashboard MUST bind to loopback by default and MUST refuse public, wildcard or LAN binds;
remote use is through the documented Tailscale route. Every request MUST be authenticated
(one-time token exchanged for an HttpOnly, SameSite=Strict session), Host-allowlisted, and
state changes MUST pass Origin and CSRF checks. Actions MUST be disabled unless explicitly
enabled at start, and MUST accept only typed references to server-side plans and scan items,
never commands, arbitrary paths or raw PIDs.

Rationale: a remote process killer without these controls is an attack surface.

### IX. Test-First Safety (NON-NEGOTIABLE)

Each safety rule and each audited upstream hazard MUST have a behavioural test written before
or with its implementation, using disposable task-owned fixtures (child processes, temporary
Git repositories, temporary directories). Tests MUST include negative assertions that
protected and ambiguous resources remain untouched. Tests MUST NOT act on real user workloads,
real LaunchAgents, real harness configuration or real backups.

Rationale: mocked success does not prove safe cleanup.

### X. Simplicity

The product is a Go command-line program with an embedded server-rendered dashboard. Prefer
the standard library; every dependency needs a stated reason. No separate Node toolchain, no
speculative plugin framework. Collection, classification, policy, planning, execution and
audit remain separately testable packages.

Rationale: a small, auditable codebase is part of the safety story.

## Technology and Platform Constraints

- Language: Go (version pinned in `go.mod`, compatible with the toolchain in CI).
- Primary platform: macOS (darwin/arm64 and darwin/amd64). Linux builds and collectors exist
  for CI and partial support; unsupported collectors report `unknown`, never guessed data.
- State: plain files under the per-user application-support directory with 0700/0600
  permissions. The only database dependency permitted is optional local SQLite
  for the timeline under Principle I.
- Dashboard: `net/http`, `html/template`, `embed`; minimal hand-written JavaScript only where
  progressive enhancement needs it.
- Third-party source reuse MUST keep license, copyright and attribution obligations and be
  recorded with pinned provenance.

## Development Workflow and Quality Gates

- Work is planned as Spec Kit features. Each feature is one cohesive feature tracked by one
  parent issue and delivered through one or more independently safe, reviewable pull requests;
  small features stay one pull request.
- When a feature is delivered through more than one pull request, its `plan.md` and `tasks.md`
  MUST define the increments before implementation: scope, requirement and task IDs,
  dependencies and base branch, tests, independent acceptance, rollback, and the final
  whole-feature acceptance.
- No safety half-measures: every safety control an effect depends on MUST be merged before or
  together with the pull request that enables that effect. Each merged increment MUST leave the
  system usable and safe if later increments never land.
- The parent issue closes only after aggregate whole-feature acceptance passes; merging an
  individual increment does not close it.
- Every plan MUST include a Constitution Check against Principles I–X; violations require a
  documented justification in the plan's complexity tracking.
- Required CI on the exact pull-request head: `gofmt` clean, `go vet`, `staticcheck`,
  `go test -race ./...`, and builds for darwin/arm64, darwin/amd64 and linux/amd64. Skipped or
  absent required checks are failures.
- Every pull request, including each increment of a multi-PR feature, merges only after required
  CI passes on its exact head and an independent full review of that pull request is complete
  against the current head; any later change requires fresh verification.
- Tasks are marked complete only after their implementation and verification succeed.

### Documentation after a merge

After every pull request merges, the person or agent completing the delivery MUST verify the
merge and check the affected documentation against what landed. This includes documentation-only
pull requests. Check user instructions, configuration and safety rules, feature/task status,
and decision records where the change affects them. A merged increment is not a completed feature.

Documentation changes known before merge belong in the same pull request. If the post-merge
check finds a gap, correct it through the normal reviewed pull-request workflow before declaring
the delivery complete. Never push a correction directly to the protected branch or waive review
or CI because the change is prose.

Record the pull request, merge commit, documents checked, corrections and remaining gaps in the
existing delivery or acceptance evidence. A task-private handoff may hold this receipt when no
versioned record fits. If no edit is needed, record why; do not create a documentation pull
request just to record another documentation check.

Write plain, factual prose. Preserve command names, defaults, units and safety requirements.
Keep planned, implemented, verified and released states distinct. The working checklist is in
`CLAUDE.md`.

## Governance

This constitution supersedes conflicting practices in this repository. Amendments are made by
pull request that states the rationale and impact, updates this file, and bumps the version:
MAJOR for removing or redefining a principle, MINOR for adding a principle or materially
expanding guidance, PATCH for clarifications. Reviews of every specification, plan and pull
request MUST check compliance with these principles; deviations must be justified in writing
or rejected.

**Version**: 1.6.0 | **Ratified**: 2026-11-28 | **Last Amended**: 2027-01-02
