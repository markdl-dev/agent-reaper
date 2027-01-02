# Host monitoring

`status` shows one read-only sample of host pressure and agent processes, with an alert state
per subject, the last recorded growth of configured directories and, when configured, a loopback
gateway health check, and `watch` samples in the foreground, recording each sample to history in the
state directory. Nothing is reclaimed, restarted, planned or sent anywhere, and no host
workload is signalled. No network connection is made unless a probe is configured. The only
signals go to the command's own read-only helper children:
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
- `growth` (`[[monitor.growth]]`): only `watch` measures a target, at most once per
  `growth_interval`, in the background. `status` shows the last recorded size per target as a
  `GROWTH` line (and `.growth` in JSON) and never walks a directory. Growth needs a baseline at
  least 3 h old, so a fresh run shows the size with state `unknown`. Symbolic links are not
  followed. History keeps labels, subdirectory names, sizes and durations, never the path.
- `gateway-probe` (`[monitor.openclaw] health_url`): `status` and `watch` send one GET per
  sample to a loopback address and show a `GATEWAY` line (`.sample.probe` in JSON). A 2xx is
  `ok`; anything else is `critical` with a reason. History keeps only outcome, status code,
  latency and reason, never the address.
- `probe-address-validation`: any address other than `http` to exactly `127.0.0.1`, `[::1]` or
  `localhost` with an explicit port and path `/healthz` or `/readyz` is refused when the policy
  loads (exit 4), without repeating credentials and without any request.

## How to get to it (user POV)

- `agent-reaper status [--json] [--state-dir <dir>] [--policy <path>]`
- `agent-reaper watch [--interval <dur>] [--count <n>] [--json] [--state-dir <dir>]`
- Growth targets and the probe are set in the policy file (`--policy`), under `[monitor]`,
  `[[monitor.growth]]` and `[monitor.openclaw]`.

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

- **Growth and probe setup.** Start a `healthz` fixture (`$V fixture gw healthz`), build a
  growth tree under the run directory and write the policies there:

  ```sh
  EV=$($V evidence); RD=$(dirname "$(dirname "$EV")")/runs/$(basename "$EV"); P=$($V port gw)
  mkdir -p "$RD/growth/a" "$RD/growth/b" "$RD/outside"
  dd if=/dev/zero of="$RD/growth/a/f" bs=1048576 count=4 2>/dev/null
  dd if=/dev/zero of="$RD/growth/b/f" bs=1048576 count=1 2>/dev/null
  dd if=/dev/zero of="$RD/outside/big" bs=1048576 count=16 2>/dev/null
  ln -s "$RD/outside" "$RD/growth/link"
  g() { printf 'version = 1\n[monitor]\ngrowth_interval = "1h"\n[[monitor.growth]]\nlabel = "fx"\npath = "%s"\npattern = "*"\nalert_gib = 1\n[monitor.openclaw]\nhealth_url = "%s"\ntimeout = "2s"\n' "$RD/growth" "$1"; }
  g "http://127.0.0.1:$P/healthz" >"$RD/c.toml"
  g "http://127.0.0.1:$P/readyz"  >"$RD/c-bad.toml"
  g "http://127.0.0.2:$P/healthz" >"$RD/c-host.toml"
  g "http://user:hunter2@127.0.0.1:$P/healthz" >"$RD/c-cred.toml"
  ```

- **Doctor with growth and probe.** `$V cli -- doctor --policy @RUN_DIR@/c.toml --state-dir
  @STATE@`. Exit 0; `monitor-growth` reports 1 target and `monitor-growth:fx` the directory;
  `monitor-probe` says `configured` and `not contacted by doctor`. `gw.requests` in the evidence
  is still empty.
- **Probe in status.** Around `$V state before`/`after`, run `$V cli -- status --policy
  @RUN_DIR@/c.toml --state-dir @STATE@`: a `GATEWAY` line `loopback GET
  http://127.0.0.1:<port>/healthz (timeout 2s): ok, HTTP 200`, and a `GROWTH` line for `fx`
  (`unavailable (not measured yet ...)`, state `unknown`). The state listings are identical.
  With `@RUN_DIR@/c-bad.toml` the line ends `critical (http_status 503)`. `gw.requests` lists one `GET` per command, and
  its header names never include `Authorization`, `Cookie` or `Proxy-Authorization`.
- **Refused addresses.** `$V cli -- status --policy @RUN_DIR@/c-host.toml --state-dir @STATE@`
  and the same with `c-cred.toml` exit 4. Neither `.out` nor `.err` contains `hunter2`, and
  `gw.requests` gains no line.
- **Growth recorded by watch.** `$V cli -- watch --interval 10s --count 2 --policy
  @RUN_DIR@/c.toml --state-dir @STATE@`. Exit 0; each sample line contains `growth ...` and
  ends with `gateway ok`. One of the two lines says `3 measurement record(s) recorded`:
  the walk runs in the background and is recorded with the first sample taken after it
  completes, which is usually the first line but may be the second. `$V state after-growth`
  lists a `g-` segment under `./samples/` with mode `-rw-------`. Its records hold the label `fx`, the total and the
  subdirectories `a` and `b` (not `link`), and no path or probe address (`grep -r "$RD"` and
  `grep -r 127.0.0.1` over the state directory find nothing). The sample records hold `probe`
  with outcome, status, latency and reason only.
- **Growth in status.** `$V cli -- status --json --policy @RUN_DIR@/c.toml --state-dir @STATE@`:
  `.growth[0].label` is `fx`, `.growth[0].total.size.value` is 5 MiB of allocated storage (the
  16 MiB behind the symlink is not counted), `.growth[0].subdirs` names `a` and `b`, and
  `.growth[0].total.delta.availability` is `insufficient_history`. `.sample.probe` holds the
  address, timeout, outcome, status, latency and reason. The text form shows `GROWTH    fx  5 MiB
  growth: insufficient history`.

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
- A growth delta and its alert need a baseline at least 3 h old, so a verifier run cannot show
  them through the CLI. The e2e test `TestGrowthFixture` seeds a 25 h baseline in the history
  format and proves the ±1% delta and the `warning`; cite it instead of waiting.
- `retention` must be at least twice `growth_interval` when growth targets are set (the default
  retention allows `growth_interval` up to its maximum, 168h).
- A probe address with another IPv6 loopback spelling (`[0::1]`, `[::0:1]`) is refused like any
  other host.
- Persistent high CPU needs recorded history spanning `monitor.persistence` (15 min by
  default), so a short run shows `high CPU` only.

### Awake activity and CPU advice

Check `sample.agents.entries[].activity` and `sample.agents.concurrency` on live samples.
Quiet means no measured change, not abandoned. For sleep, clock jumps and PID reuse,
use the F03 quickstart tests rather than changing the host clock or suspending the host.
