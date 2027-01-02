# CLI Contract: Monitoring Commands (F03)

Extends `specs/001-process-inventory/contracts/cli.md` and `specs/002-process-cleanup/contracts/cli.md`.
The global flags still apply: `--policy <path>`, `--json`, `--no-color` and `--state-dir <path>`.

## Commands

```text
agent-reaper status [--json]
agent-reaper watch  [--interval <dur>] [--count <n>] [--json]
agent-reaper doctor [--json]          # gains monitor-* checks
```

| Command | Writes | Signals | Network | Takes lock |
| --- | --- | --- | --- | --- |
| `status` | nothing, anywhere | only its own timed-out helpers | only the configured loopback probe | never |
| `watch` | `samples/` history: create and append; deletes only expired segments | only its own timed-out helpers | only the configured loopback probe | non-blocking, briefly per recorded sample |
| `doctor` | nothing | only its own timed-out helpers | never (the probe is not contacted) | never |

`--interval` accepts 10s to 1h; the default is `monitor.interval` (60s). `--count` accepts 1 to
1,000,000; when it is omitted, `watch` runs until interrupted. Both flags apply only to `watch`;
anywhere else they are a usage error (exit 2).

`watch` creates the default state directory if it is absent, as F02 commands do. It never creates
a `--state-dir` directory. `status` never creates anything. When the state directory or history
is absent or fails its checks, `status` shows history as unavailable with the reason.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | rendered (`status`); count completed or interrupted (`watch`); any alert tier |
| 1 | runtime error (for example, sampling impossible) |
| 2 | usage error |
| 4 | policy error, including an invalid `[monitor]` section or probe address |

A busy lock is never an error: the sample is shown as "not recorded".

## `status` text layout

```text
Host  <platform>  <cpus> CPUs  boot <local time>  overall: WARNING
History: 1,284 samples (last recorded 40s ago by watch) | not recorded: status never records
LOAD      1.9 / 1.6 / 1.5 (0.19 per CPU)                         ok
CPU       12%                                                     ok
MEMORY    available 2.1 GiB (13%)  pressure normal                ok
          compressed 4.9 GiB  wired 2.3 GiB (14%)                 ok
SWAP      2.7 / 4.0 GiB  swap-outs grew                           ok
DISK      ~ (/System/Volumes/Data)  free 210 GiB (23%)            ok
          filling 1.2 GiB/h  full in 7d 7h                        ok
FILES     11,371 / 122,880 (9%)                                   ok
KERNEL    kalloc.1024 in use 360,214 (+410/h)  [unverified upstream hypothesis — not a diagnosis]
AGENTS    claude-code 14 procs, 3 sessions, 3.1 GiB | codex 2 procs, 1 sessions, 410 MiB
          top memory: node (pid 4242) 5.1 GiB, …
          top cpu: …
          top files: …
          open files measured for 37 processes (monitor.fd_cap)
          flagged node (pid 4242): rss 5.1 GiB, cpu 0.02 cores, open files 210 [rss ≥ 4096 MiB]  warning
            runaway candidate: agent-reaper plan --runaway 4242
            the runaways category is in report mode; it must be in plan or apply mode for a plan to include it
            meets the runaway-candidate conditions on this sample; plan re-checks it over its own stability window
          high CPU (not persistent, not a runaway flag): node (pid 5150) 1.40 cores [cpu ≥ 90%]
GROWTH    caches  12.4 GiB  +5.6 GiB in 26h (measured 1h0m0s ago)    warning
            largest growers: node +2.0 GiB, …
          young  1.0 GiB  growth: insufficient history (measured …)   unknown
GATEWAY   loopback GET http://127.0.0.1:<port>/healthz (timeout 2s): ok, HTTP 200, 4 ms  ok
RECENT ALERTS  <time> fs.free:<fs-key> ok→warning (14.8% < 15%) …
Effective non-default monitoring settings: …
```

`unavailable` values print as `unavailable (<reason>)`, with state `unknown`. `not applicable`
values print `n/a (<reason>)` and are left out of the overall state.

## `watch` output

- **Text**: one line per sample with the time, overall state, short metric summary,
  `agents N flagged`, `growth N warning` (plus how many growth records this sample recorded)
  when growth targets are configured, `gateway ok` or `gateway critical (<reason>)` when the
  probe is configured, and `[not recorded: <reason>]` where applicable. Each recorded alert event follows on an indented
  line, marked `(suppressed)` where applicable.
- **JSON**: one object per line, `{"v":1,"type":"watch-sample","recorded":bool,"reason":…,"sample":…,"derived":…,"states":…,"events":[…]}`.

## JSON (`status --json`)

```json
{
  "v": 1,
  "time": "…", "platform": "darwin/arm64", "boot": "…",
  "overall": "ok|warning|critical|unknown",
  "recorded": false,
  "history": {"available": true, "records": 1284, "skipped": 0, "in_progress": false,
              "last_recorded": "…", "stale_state": false, "reason": ""},
  "sample": { … data-model.md Sample … },
  "derived": {"filesystems": [{"key": "…", "fill_rate": 0.0, "time_to_full": null,
                               "availability": "ok|insufficient_history"}],
              "kernel_zone_rate": {…}, "swapouts_grew": {…}},
  "states": {"<subject>": {"state": "ok|warning|critical|unknown|not_applicable",
                           "tier": "…", "value": …, "threshold": …}},
  "events": [ … the most recent recorded events within the history window (up to 20) … ],
  "settings": {"non_default": { … }},
  "growth": [{"label": "…", "alert_size": 0,
              "total": {"size": Value, "status": "…", "measured": "…", "delta": Value, "baseline_age": 0},
              "subdirs": [ … ], "growers": [ … ]}]
}
```

`growth` is present only when growth targets are configured. `sample.probe` is present only when
the probe is configured, with `address`, `timeout` (seconds), `outcome`, `http_status`, `latency`
and `reason`.

## `doctor` additions

Each check line reports `available`, `partial` or `unavailable`, with a reason.

- `monitor-metrics`: lists unavailable metrics and their reasons.
- `monitor-helper:vm_stat`, `monitor-helper:zprint`, `monitor-helper:iostat` (darwin only).
- `monitor-history`: whether the history directory exists and passes its checks. Read-only.
- `monitor-growth`: the number of configured targets, and whether each path is currently an
  existing directory and not a symlink, with one `monitor-growth:<label>` line per target. Only
  the root is inspected (lstat); nothing is walked and the path is not printed.
- `monitor-probe`: `configured <address> (timeout <t>); not contacted by doctor`, or
  `not configured (no network access)`. The probe is never contacted.

## Rapid loss alerts

See the [G watch contract](../../005-disk-requests/contracts/cli.md#increment-g)
for optional `rapid_loss_alerts` and `rapid_loss_gaps` on watch lines.
A verified crossing can include alerts with `recorded: false` after
a sample write error. Each JSON alert includes its own `alert_id`.
For counts of 2^53 bytes or more, each entry in `sample.filesystems`
includes `exact_total_bytes` for capacity or `exact_available_bytes` for
available space, or both. Use an integer decoder.
The rolling comparison runs independently of threshold transitions.

### Awake activity (#49)

Live status and watch samples add `sample.agents.entries[].activity` with `state`
(active, quiet or unknown), `awake_seconds`, `cpu_seconds` and signed `rss_delta_bytes`.
Omitted deltas mean zero only for known states. Unknown includes a reason.
`sample.agents.concurrency` includes `additional_jobs` (Value), `heavy_jobs` and an
explanation when the agent view is available. Neither addition goes into history.
