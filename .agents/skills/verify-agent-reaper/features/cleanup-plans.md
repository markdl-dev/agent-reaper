# Cleanup plans

A user previews a cleanup plan for orphaned agent processes, authorizes it by plan id and full
digest, and only revalidated, still-eligible members get one SIGTERM. Survivors need a separate
escalation plan. Every step is recorded in the append-only audit ledger.

## Sub-features

- `plan-default` plans nothing for an eligible orphan while its category is in the default
  `report` mode, and lists it as report-only.
- `plan-preview` plans only eligible orphan trees and explains every excluded pid.
- `plan-list-show` lists saved plans and shows one, read-only.
- `apply` sends one SIGTERM per revalidated member and records the outcome.
- `apply-refusals` refuses a wrong or abbreviated digest, a reused plan or a changed policy
  (exit 5), signalling nothing.
- `escalate` plans and applies SIGKILL only for unchanged survivors when the policy permits it.
- `audit` reads and verifies the ledger, with `--plan`, `--outcome`, `--since` and `--until`.

## How to get to it (user POV)

- `agent-reaper plan [--only <pid>,...] [--runaway <pid>,...] [--json]`
- `agent-reaper plan list`, `agent-reaper plan show <plan-id>`
- `agent-reaper apply <plan-id> --digest <digest> [--json]` (macOS; Linux refuses with exit 5)
- `agent-reaper plan --escalate <plan-id>`
- `agent-reaper audit [--plan <id>] [--outcome <o>,...] [--json]`

## Driving it with verify-reaper

Preconditions:

- A launched run on macOS. Fixtures `orphan`, `attached`, `daemon`, `text` and `mux` started
  6 s ago, and `ONLY` holds their pids, comma-separated.

- **Default is report-only.** Run `$V cli -- plan --json --policy @REPORT_POLICY@ --state-dir
  @STATE@ --only "$ONLY"`. `@REPORT_POLICY@` has the run's short grace period and stability
  windows, but leaves every category at its default `report` mode. Exit 0, `.plan` is `null`,
  and `.report_only[].pid` contains the `orphan` pid. (Without any policy, the default 10-minute
  grace period makes the young orphan `in-use`, which proves nothing about modes.)
- **Preview.** Run `$V cli -- plan --json --policy @APPLY_POLICY@ --state-dir @STATE@ --only
  "$ONLY"`. Exit 0. `.plan.trees[].members[].identity.pid` is exactly the `orphan` pid.
  `.excluded` explains the others: `in-use: attached to a live parent`, `unknown: detached
  session (hermes)`, `not-agent`, and `protected (class multiplexer ...)`.
- **List and show.** Run `$V cli -- plan list --state-dir @STATE@` and `$V cli -- plan show <id>
  --state-dir @STATE@`. The plan is listed as pending, with its digest and expiry. `$V state`
  before and after is unchanged.
- **Refusal.** Run `$V cli -- apply <id> --digest <first 12 characters> --json --policy
  @APPLY_POLICY@ --state-dir @STATE@`. Exit 5 and `$V signals` shows no signals anywhere.
- **Apply.** Run `$V guard-plan <id>`, which must print `guard: ok`, then `$V cli -- apply <id>
  --digest <digest> --json --policy @APPLY_POLICY@ --state-dir @STATE@`. Exit 0,
  `.completed` is `true` and the orphan's outcome is `done`.
- **Neighbors.** Run `$V signals`. `orphan` is `gone` with `signals: TERM`. Every other fixture
  is `alive` with `signals: none`.
- **Escalation.** Start `$V fixture stub stubborn`, wait 6 s, then plan, guard and apply it with
  `@ESCALATE_POLICY@`. Its outcome is `survived`. Run `$V cli -- plan --escalate <id> --json
  --policy @ESCALATE_POLICY@ --state-dir @STATE@`, guard the new plan, then apply it with its
  digest. `stub` is gone and its signal log shows `TERM` only (KILL cannot be logged).
- **Audit.** Run `$V cli -- audit --plan <id> --json --state-dir @STATE@`. The record types
  are `plan-created`, `apply-started`, `intent`, `outcome` and `apply-ended`, in that order. When
  the refusal step ran first, `plan-refused` follows `plan-created`: refusals are audited too.

## Gotchas

- The run policy only changes the `orphans` category, the grace period and the stability
  windows. Apply is never the default; always also show `plan-default`.
- `--only` takes tree roots. A listed pid inside another tree is excluded with `not a tree
  root`.
- Refusal reasons in `apply` output and the ledger are partly redacted (for example "the
  supplied digest [REDACTED] not match"). Assert on the exit code and record type, not the text.
- A plan is single-use and expires (15 min by default). Make a new plan instead of reapplying.
- Changing the policy file between plan and apply makes apply refuse (policy fingerprint).
- On Linux, apply exits 5 with a capability reason. Record that as the result; there is no
  workaround.
