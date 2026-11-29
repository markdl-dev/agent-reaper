# 0002 — Bounded monitoring history: `watch` may prune its own expired history

- Status: accepted (2026-11-29)
- Decider: project owner (Mark). He approved the recommended narrow amendment, which was
  presented with its alternatives.
- Amends: constitution Principles I and II (v1.1.0 → v1.2.0, MINOR: it materially expands what
  one command may do). Nothing else is changed.

## Context

F03 (`specs/003-resource-monitoring`, issue #3) adds two commands:

- `status`, a one-shot host pressure view;
- `watch`, a foreground monitor that records a bounded history.

History lets `watch` compute fill rates and time-to-full, keep alert hysteresis and cooldown,
and give a later notifier deduplicated events.

Principle I required every command to be read-only unless it executes an authorized plan, and
forbade the named observe commands from deleting or moving files. The F03 spec already kept
`status` and `doctor` entirely non-writing. But history needs retention, or it grows without
bound on the hosts whose disk pressure the tool exists to watch. An independent analysis judged
that deleting expired history was not covered by the earlier precedent, which only covered
writing the tool's own plan and ledger files.

## Decision

1. `watch` may mutate the host filesystem only in the dedicated monitoring-history directory
   inside the private state directory. There it may create the directory, create and append to
   its own segment files, and delete only its own segments that have expired under retention or
   exceed the size cap. Beyond that, it may open, and when absent create, the private state directory
   and its state lock under the state-directory rules that already apply to the plan workflow.
   This exception does not widen those rules. Hardening how those rules create missing ancestors
   is tracked separately (register DR-011). Recording needs the state
   lock.
2. This is treated as a host filesystem mutation, not explained away as "private state":
   - names and paths are allow-listed and bounded;
   - symbolic links, path escapes, unexpected owners, unexpected file types and multiply-linked
     segment files are refused;
   - ambiguous or damaged state stops recording rather than deleting;
   - recording is serialized by the state lock;
   - nothing is renamed, rewritten or truncated.
3. Nothing else may be deleted. That covers the audit ledger, plans, other state files and
   anything outside the history directory. Every other observe command remains non-writing.
4. Tests must prove that neighbouring files, plans, audit records and outside targets can be
   neither deleted nor modified, including through symbolic or hard links. Destructive tests use
   disposable fixtures only.
5. Principle II ("every mutation executes a persisted plan") now states two kinds of write that
   are not plan executions:
   - the plan workflow's bookkeeping: persisting plans, appending audit records, and atomically
     writing or replacing the tool's own integrity metadata (such as the audit anchor);
   - this monitoring-history maintenance.

   Neither may touch workloads, user data or files the tool does not own. Outside plan
   execution, plans and audit records are never deleted, and history segments are the only
   recorded data that may be deleted. Principle I's opening rule names the same two exceptions.
   The product plan's §2 value loop, its safety contracts
   SC-1 and SC-2, and the roadmap's CC-1 and CC-2 are updated in the same change.
6. Whether a scheduled job may run `watch` is decided by the scheduler feature (F08), under this
   principle.

## Alternatives considered

- **Never delete; stop recording when retention or the cap is reached**, with a clear
  "history full" message and manual pruning. This needs no file deletion, but unattended
  monitoring stops after about 9 days at the defaults, or needs ongoing manual care. Rejected
  for usability. It remains the fallback if the exception ever proves unsafe.
- **Record a written deviation without amending the constitution.** Rejected: a permanent
  behaviour should live in the principle, not in per-feature exceptions.
- **Treat tool-owned files as "not host state".** Rejected: they are host files. The exception
  has to be explicit and auditable.

## Consequences

- F03 increment A may implement history pruning. The pruning is confined by static guards to one
  file and by tests to the history directory.
- The F03 spec, plan and tasks reference Principle I v1.2.0 instead of the earlier
  interpretation.
- The decision is recorded in `docs/decisions/decision-register.md`.
