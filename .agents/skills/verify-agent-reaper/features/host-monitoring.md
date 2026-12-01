# Host monitoring

`status` shows one read-only sample of host pressure with an alert state per metric, and `watch`
samples in the foreground, recording each sample to history in the state directory. Nothing is
reclaimed, restarted or sent anywhere.

## Sub-features

- `status-text` prints the host header, a history line, and LOAD, CPU, MEMORY, SWAP, DISK and
  FILES with states.
- `status-json` emits the same data as versioned JSON.
- `status-readonly` never creates or changes the state directory.
- `watch-record` appends one record per sample under `<state>/samples/` and prints one line per
  sample.
- `watch-history` lets a later `status` report the recorded history.

## How to get to it (user POV)

- `agent-reaper status [--json] [--state-dir <dir>] [--policy <path>]`
- `agent-reaper watch [--interval <dur>] [--count <n>] [--json] [--state-dir <dir>]`

## Driving it with verify-reaper

Preconditions:

- A launched run.

- **Status.** Run `$V state before`, `$V cli -- status --state-dir @STATE@`, then `$V state
  after`. Exit 0. Output starts with `Host` and contains `overall:` and a `LOAD` line. The two
  state listings are identical.
- **Status JSON.** Run `$V cli -- status --json --state-dir @STATE@`. Exit 0 and the output
  parses with `jq`.
- **Watch.** Run `$V cli -- watch --interval 10s --count 2 --state-dir @STATE@`. Exit 0 and two
  sample lines. `$V state after-watch` now lists `./samples/` files with mode `-rw-------`.
- **History in status.** Run `$V cli -- status --state-dir @STATE@`. The `History:` line reports
  the recorded samples.

## Gotchas

- `watch --interval` is at least `10s`; `--count 2` therefore takes about 10 s.
- Metrics that cannot be read show `unavailable (<reason>)` with state `unknown`, never `ok`. On
  Linux, macOS-only metrics are `n/a`.
- Fill rate and time-to-full need recorded history older than a third of `rate_window` (20 min
  by default). A short run shows `insufficient history`, which is correct.
- A `KERNEL` line exists only on the unmerged increment B branch. See the index.
