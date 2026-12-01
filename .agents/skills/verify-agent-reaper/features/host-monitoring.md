# Host monitoring

`status` shows one read-only sample of host pressure and agent processes, with an alert state
per subject, and `watch` samples in the foreground, recording each sample to history in the
state directory. Nothing is reclaimed, restarted, planned or sent anywhere, and no host
workload is signalled. The only signals go to the command's own read-only helper children:
when one exceeds its time limit or output cap, or when the command is interrupted while
sampling.

## Sub-features

- `status-text` prints the host header, a history line, and LOAD, CPU, MEMORY, SWAP, DISK and
  FILES with states, then KERNEL and AGENTS.
- `status-json` emits the same data as versioned JSON; the agent view is `sample.agents`.
- `status-readonly` never creates or changes the state directory.
- `kernel-zone` (macOS) shows the in-use count of the 1 KiB kernel allocation zone, its hourly
  rate once history exists, and the label "unverified upstream hypothesis — not a diagnosis".
  It alerts only when a `[monitor.thresholds]` kernel-zone threshold is set. On Linux it is
  `n/a`.
- `agents-view` shows per-harness process, session and memory totals, the top processes by
  memory, CPU and open files (`monitor.top`), and how many processes had their open files
  counted (at most `monitor.fd_cap`).
- `agents-flags` flags a process at or over a `[cleanup.runaway]` memory or open-file
  threshold, or over the CPU threshold throughout `monitor.persistence`. Each flagged process
  shows the exact `agent-reaper plan --runaway <pid>` command and the `runaways` mode note (a
  busy runaway candidate), its protection and the harness-controls advice (protected), or why
  it is not a candidate. CPU without persistence is shown as "high CPU", never as a runaway.
- `watch-record` appends one record per sample under `<state>/samples/` and prints one line per
  sample, including `agents N flagged`.
- `watch-history` lets a later `status` report the recorded history.

## How to get to it (user POV)

- `agent-reaper status [--json] [--state-dir <dir>] [--policy <path>]`
- `agent-reaper watch [--interval <dur>] [--count <n>] [--json] [--state-dir <dir>]`

## Driving it with verify-reaper

Preconditions:

- A launched run.
- For agent flags: macOS (on Linux the fixtures are not runaway candidates, as for the
  orphan-candidate e2e tests, so skip this recipe and report it with that reason), a `hog`
  fixture and an `orphan` fixture, 6 s old, and a run policy that lowers the runaway
  thresholds, written under the run directory:

  ```sh
  EV=$($V evidence); RD=$(dirname "$(dirname "$EV")")/runs/$(basename "$EV")
  printf 'version = 1\n[classify]\ngrace_period = "5s"\n[cleanup.runaway]\nrss_mib = 64\ncpu_percent = 10.0\n' >"$RD/agents.toml"
  ```

  The run directory is `.verify/runs/<run>` next to `.verify/evidence/<run>`. In `$V cli`
  arguments the same file is `@RUN_DIR@/agents.toml`.

- **Status.** Run `$V state before`, `$V cli -- status --state-dir @STATE@`, then `$V state
  after`. Exit 0. Output starts with `Host`, contains `overall:`, a `LOAD` line, a `KERNEL` line
  with the hypothesis label (macOS), and an `AGENTS` line followed by `open files measured for
  N processes (monitor.fd_cap)`. The two state listings are identical.
- **Status JSON.** Run `$V cli -- status --json --state-dir @STATE@`. Exit 0, the output parses
  with `jq`, `.sample.agents.availability` is `ok`, `.sample.agents.runaways_mode` is `report`,
  and `.sample.agents.files_measured` is at most 100.
- **Agent flags.** With the `hog` and `orphan` fixtures and the policy above, run `$V cli --
  status --json --policy @RUN_DIR@/agents.toml --state-dir @STATE@`. The `hog` entry has flags
  `rss` and `high_cpu`, `exceeded` contains `rss ≥ 64 MiB` and `cpu ≥ 10%`, `candidate` is
  `runaway_candidate`, `suggestion` is `agent-reaper plan --runaway <hog pid>` and
  `mode_permits` is false. In the text form the same command appears, with "the runaways
  category is in report mode". No entry other than a runaway candidate carries a plan command.
  `$V signals` shows every fixture alive with `signals: none`.
- **Watch.** Run `$V cli -- watch --interval 10s --count 2 --state-dir @STATE@`. Exit 0 and two
  sample lines, each with `agents N flagged`. `$V state after-watch` lists `./samples/` files
  with mode `-rw-------`, and no `plans` or `audit.jsonl`. The history records hold
  `"agents"` with identities, harness, protection (when protected), RSS, CPU and open files
  only, never `suggestion`, `candidate_reason`, `name` or `runaways_mode`.
- **History in status.** Run `$V cli -- status --state-dir @STATE@`. The `History:` line reports
  the recorded samples.

## Gotchas

- `watch --interval` is at least `10s`; `--count 2` therefore takes about 10 s.
- Metrics that cannot be read show `unavailable (<reason>)` with state `unknown`, never `ok`. On
  Linux, macOS-only metrics are `n/a`. An unreadable kernel-zone counter makes the overall state
  `unknown`.
- Fill rate and time-to-full need recorded history older than a third of `rate_window` (20 min
  by default). A short run shows `insufficient history`, which is correct.
- The agent view covers every agent process on the host, not only fixtures. `$V cli` reduces
  what it stores and prints to this run's fixtures: JSON entries, top lists, `agent:<pid>`
  states and events; in text, other processes' lines are dropped and a top list that names one
  shows `[withheld: includes processes outside this run]`. Harness totals are host-wide counts
  without identities and stay. Assert on fixture pids only.
- An idle orphan over a threshold is reported as planned in the `orphans` category, with no
  `--runaway` command; only a busy process (the `hog` kind) is a runaway candidate.
- Lowering thresholds flags many real host processes too and adds `agent:<pid>:<start>`
  transitions to the output. That is expected; it changes nothing on the host.
- Persistent high CPU needs recorded history spanning `monitor.persistence` (15 min by
  default), so a short run shows `high CPU` only.
