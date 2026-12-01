# Doctor

`doctor` reports what this host lets Agent Reaper observe and do: process table, details,
activity sampling, service manager, policy, state directory, durable storage, ledger, apply
capability and monitoring sources. It never writes.

## Sub-features

- `doctor-text` prints one row per capability: `available`, `partial` or `unavailable`, with a
  reason.
- `doctor-json` emits `{schema_version, capabilities}`.
- `doctor-state` reports the state directory, plans and ledger given with `--state-dir`.
- `doctor-monitor` reports monitoring metrics, helpers (`vm_stat`, `iostat`, `zprint` on
  macOS) and history.

## How to get to it (user POV)

- `agent-reaper doctor [--json] [--state-dir <dir>] [--policy <path>]`

## Driving it with verify-reaper

Preconditions:

- A launched run.

- **Text.** Run `$V cli -- doctor --state-dir @STATE@`. Exit 0. Rows include `process-table`,
  `activity-sampling`, `durable-storage`, `cleanup-state` and `audit-ledger`.
- **JSON.** Run `$V cli -- doctor --json --state-dir @STATE@`. Exit 0; `jq '.capabilities |
  length'` is greater than 0 and `.schema_version` is 1.
- **After a plan.** After the cleanup flow, run `$V cli -- doctor --state-dir @STATE@`. The
  `audit-ledger` row reports the ledger as intact.
- **Read-only.** `$V state before`/`after` around `doctor` are identical.

## Gotchas

- In the isolated HOME, `privacy-protected-folders` is `partial`. That is expected.
- `apply` capability rows differ by platform: on Linux, apply is reported unavailable, by design.
