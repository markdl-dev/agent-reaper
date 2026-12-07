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
- `doctor-growth` reports `monitor-growth` (no targets, or how many are measurable now) and one
  `monitor-growth:<label>` row per target, without printing the path or walking the tree.
- `doctor-dashboard` reports `dashboard`: whether `serve` could start with the current
  settings (state directory, token files, lock, policy and the default listen address),
  ending `serve not started`.
- `doctor-probe` reports `monitor-probe`: `not configured (no network access)`, or the address
  and timeout with `not contacted by doctor`.

## How to get to it (user POV)

- `agent-reaper doctor [--json] [--state-dir <dir>] [--policy <path>]`

## Driving it with verify-reaper

Preconditions:

- A launched run.

- **Text.** Run `$V cli -- doctor --state-dir @STATE@`. Exit 0. Rows include `process-table`,
  `activity-sampling`, `durable-storage`, `cleanup-state`, `audit-ledger` and `dashboard`
  (`available … serve not started` for the run's private state directory).
- **JSON.** Run `$V cli -- doctor --json --state-dir @STATE@`. Exit 0; `jq '.capabilities |
  length'` is greater than 0 and `.schema_version` is 1.
- **After a plan.** After the cleanup flow, run `$V cli -- doctor --state-dir @STATE@`. The
  `audit-ledger` row reports the ledger as intact.
- **Growth and probe, default.** With no `--policy`, `monitor-growth` says `no growth targets
  configured` and `monitor-probe` says `not configured (no network access)`.
- **Growth and probe, configured.** Follow the growth and probe setup in
  [host-monitoring.md](./host-monitoring.md), then the "Doctor with growth and probe" step there.
- **Read-only.** `$V state before`/`after` around `doctor` are identical.

## Gotchas

- In the isolated HOME, `privacy-protected-folders` is `partial`. That is expected.
- On macOS the `privacy-protected-folders` check opens one directory in a child process with a
  5 s limit. When it does not finish, the row is `unavailable` with `Full Disk Access unknown:
  the read-only check timed out`; the child ends itself at the limit and is reaped, and
  nothing signals it.
- `apply` capability rows differ by platform: on Linux, apply is reported unavailable, by design.
