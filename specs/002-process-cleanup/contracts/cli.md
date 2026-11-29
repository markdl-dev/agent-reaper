# CLI Contract: Cleanup Commands (F02)

Extends `specs/001-process-inventory/contracts/cli.md`.

Global flags still apply: `--policy <path>`, `--json`, `--no-color`.

New global flag: `--state-dir <path>`. It must be absolute. Like the default location, it must be
an existing directory with mode 0700, owned by the invoking user, and not a symlink. `plan`
creates the default state directory (mode 0700) if it does not exist; it never creates a
directory given with `--state-dir`.

## Commands

```text
agent-reaper plan [--only <pid>[,<pid>...]] [--runaway <pid>[,<pid>...]] [--json]
agent-reaper plan --escalate <plan-id> [--json]            # increment C
agent-reaper plan list [--json]
agent-reaper plan show <plan-id> [--json]
agent-reaper apply <plan-id> --digest <hex64> [--json]     # increment B
agent-reaper audit [--plan <plan-id>] [--since <RFC3339>] [--until <RFC3339>]
                   [--outcome <o>[,<o>...]] [--json]
```

| Command | Writes | Signals | Takes lock |
| --- | --- | --- | --- |
| `plan` | plan file and audit records | never | exclusive |
| `plan --escalate` | plan file and audit records | never | exclusive |
| `plan list`, `plan show` | nothing | never | no |
| `apply` | audit records | only plan members, individually | exclusive |
| `audit` | nothing | never | probe only (shared, non-blocking) |

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | success; for `apply`, the plan ran to completion, whatever the per-member outcomes |
| 1 | runtime error |
| 2 | usage error |
| 3 | not found (`plan show` with an unknown or invalid id) |
| 4 | policy error |
| 5 | refused (plan or authorization refused; capability unavailable); a `plan-refused` record is written |
| 6 | busy (the state lock is held by another command); nothing is written |
| 7 | ledger damaged, or a record could not be stored durably |

When nothing is eligible, `plan` exits 0 with `"plan": null` in JSON.

## `plan` output

The human-readable output contains:

1. A header: plan id, digest (all 64 hex characters), expiry (local time and UTC), policy
   source and active overrides.
2. Trees: for each tree, its category and each member, with pid, name, decisive reason and
   key evidence.
3. Runaway candidates that were not selected, with their measurements.
4. Report-only candidates (categories in `report` mode).
5. Excluded candidates, each with its verdict and reason.
6. The exact apply command, `agent-reaper apply <id> --digest <digest>`, printed only when every
   category in the plan is in `apply` mode; otherwise a line naming the categories that are not
   in `apply` mode.

JSON (`--json`):

```json
{"schema":"agent-reaper/plan-result/v1","plan":{"id":"…","digest":"…","expires":"…","status":"pending","trees":[…]},
 "report_only":[…],"excluded":[…],"runaway_candidates":[…],"overrides":[…]}
```

## `apply` output

The human-readable output lists one line per member (`pid name category outcome reason`), then
the totals per outcome.

JSON:

```json
{"schema":"agent-reaper/apply-result/v1","plan":"…","completed":true,
 "members":[{"pid":1,"name":"…","category":"orphans","outcome":"done","reason":"…"}],
 "counts":{"done":1}}
```

A refusal prints `refused: <reason>` (JSON `{"schema":"agent-reaper/apply-result/v1","plan":"…","refused":"<reason>"}`)
and exits 5.

## `audit` output

Records are listed in sequence order, filtered as requested. Any integrity problem appears as
`ledger: line <n>: <problem>` and makes the exit code 7. A trailing incomplete record written
while another command holds the lock is reported as `ledger: line <n>: write in progress` and
does not change the exit code.

JSON: `{"schema":"agent-reaper/audit/v1","records":[…],"problems":[…],"in_progress":false}`.

## Redaction

Every command applies F01 redaction to names, paths, evidence and reasons. Raw executable paths
are stored only as hashes. Environment values outside the F01 allowlist are never stored.
