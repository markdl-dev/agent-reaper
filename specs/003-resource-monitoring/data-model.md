# Data Model: Host Resource and Growth Monitoring (F03)

JSON uses bytes for sizes, 0–1 for ratios and seconds for durations. The only
duration exception is `loss_max_gap_ns` in private sample history, which uses
integer nanoseconds. Times are RFC 3339 UTC. Names and paths are redacted and
display-sanitized (FR-044).

## Value

A metric reading.

| Field | Type | Rule |
| --- | --- | --- |
| `value` | number or string (categorical) | present only when `availability` = `ok` |
| `availability` | enum `ok` \| `unavailable` \| `insufficient_history` \| `not_applicable` | required |
| `reason` | string | required unless `availability` = `ok` |

## Sample

One observation. `status` and `watch` both produce it. Only `watch` records it.

| Field | Type | Rule |
| --- | --- | --- |
| `time` | time | collection start |
| `boot` | string | darwin: `kern.boottime` seconds.microseconds; linux: `boot_id` |
| `platform` | string | `darwin`/`linux` + arch |
| `cpus` | int | `hw.ncpu` or the online CPU count |
| `load` | {`m1`,`m5`,`m15`} Value | FR-005 |
| `cpu_use` | Value (ratio) | FR-005, R2 |
| `memory` | {`physical`,`available`,`available_share`,`pressure` (normal\|warning\|critical),`compressed`,`wired`,`wired_share`} Value each | FR-006 |
| `swap` | {`total`,`used`,`swapouts` (cumulative count)} Value each | FR-006 |
| `filesystems[]` | {`key`, `path` (redacted), `total`,`free`,`available`,`free_share`}, each a Value. An unavailable filesystem has every Value unavailable with the same reason. | FR-007 |
| `open_files` | {`used`,`limit`,`share`} Value each | FR-008 |
| `kernel_zone` | {`count` Value, `label`: fixed hypothesis text} | FR-009 (increment B) |
| `agents` | AgentView | FR-012…FR-016 (increment B) |
| `probe` | ProbeResult or absent | FR-033…FR-036 (increment C) |
| `overrun` | bool | FR-039 |
| `budget_reasons[]` | string | the metrics cut off by the time budget |

## Derived

Derived values are computed at display and record time and are not stored in the Sample:

- **Fill rate per filesystem key**:
  - inputs: the current sample plus the oldest recorded sample with age in
    [rate_window/3, rate_window];
  - `fill_rate` = (available_then − available_now) / Δt, in bytes per second;
  - when the rate is ≤ 0 it is "not filling", and `time_to_full` is absent (state `ok`);
  - otherwise `time_to_full` = available_now / rate.
- **Swap-outs grew**: the current cumulative count is greater than that of the latest recorded
  sample from the same boot.
- **Kernel-zone rate**: Δcount / Δt, in counts per hour, against the latest recorded sample from
  the same boot. It is `insufficient_history` if there is none or if the count fell.
- **Persistent high CPU**: FR-015, over recorded `agents.entries` of the same identity.
- **Growth delta**: FR-032, over the growth series.

## AgentView (increment B)

| Field | Type | Rule |
| --- | --- | --- |
| `availability`, `reason` | Value availability (`ok` or `unavailable`) and reason | an unavailable view has no entries; never shown as empty |
| `harnesses[]` | {`harness`, `processes`, `sessions`, `rss` Value, `rss_unread` count} | FR-012; `rss` sums the readable values |
| `top_rss[]`, `top_cpu[]`, `top_files[]` | AgentEntry identity key (`<pid>:<start_us>`) | FR-013, length `monitor.top` |
| `entries[]` | AgentEntry | every process that is in a top list, flagged, or at or over the CPU threshold |
| `files_measured` | int | ≤ `monitor.fd_cap` |
| `runaways_mode` | string | the current `runaways` category mode; display-only |

The view counts every process that F01 classification marks agent-related with a recognized
harness (DR-016).

**AgentEntry** fields:

- `identity`: `pid`, `start_us` (start time in µs), `exe_hash` (a truncated SHA-256 of the
  executable path, never the path).
- `name`: display-sanitized.
- `harness`, `role`.
- `protected` (class or empty).
- `rss` (Value, bytes).
- `cpu_cores` (Value): CPU use in cores, where 1.0 = one full core; may exceed 1 (FR-040).
- `open_files` (Value: `ok`; `unavailable` with reason "not measured" beyond `fd_cap`; or
  `unavailable` when unreadable).
- `flags[]`: one or more of `rss`, `open_files`, `high_cpu`, `persistent_high_cpu`, each at or
  over its `cleanup.runaway` threshold. `high_cpu` alone is not a runaway flag (FR-015).
- `exceeded[]`: the threshold met for each flag, for example `rss ≥ 4096 MiB`.
- `candidate`: `runaway_candidate` | `protected` | `not_candidate`.
- `candidate_reason`.
- `suggestion`: the exact command, the harness-controls text, or empty.
- `mode_permits`: bool, for runaway candidates only.

No argv, no environment, no working directory.

**Recorded agent entry** (the history projection, FR-024): `identity`, `harness`, `protected`,
`rss`, `cpu_cores` and `open_files` only. Display-only fields are never recorded: name, role,
flags, exceeded, candidate, reason, suggestion and `mode_permits`. The recorded view keeps
`availability`, `reason`, `harnesses`, the top lists and `files_measured`, and drops
`runaways_mode`.

## ProbeResult (increment C)

Fields:

- `address`: validated and credential-free. Displayed only, never recorded.
- `timeout`: seconds. Displayed only, never recorded.
- `outcome`: `ok` or `critical`.
- `http_status`: int, or 0.
- `latency`: seconds.
- `reason`: a fixed category, one of `ok`, `http_status`, `timeout`, `refused`, `redirect` or
  `error`. A 2xx response whose body stalls past the timeout is `timeout`, and one whose body
  breaks off is `error`; `http_status` keeps the status received.

There is never a body. History records `outcome`, `http_status`, `latency` and `reason` only
(FR-036). A recorded probe carrying an address or timeout is invalid.

## GrowthTargetView (status and watch display, increment C)

Derived from the growth series at display time; never recorded. One per configured target:

- `label`, `alert_size`;
- `total`: `size` (Value), `status` (empty or a Growth record.status), `measured` (time of the
  latest measurement), `delta` (Value: growth over the FR-032 baseline, or
  `insufficient_history`), `baseline_age` (seconds);
- `subdirs[]`: the same fields per matched subdirectory of the latest measurement, plus `subdir`;
- `growers[]`: the subdirectories with the largest positive delta, at most `monitor.growers`.

## AlertRule

Built from policy and defaults (`contracts/policy.md`). Fields:

- `subject_kind` (the subject-key prefix below);
- `direction` (`higher`, `lower`, `categorical`, `compound`);
- `warning` and `critical` conditions;
- `margin` (default 0.10 of the threshold);
- `clear_samples` (default 2);
- `cooldown` (default 3600 s).

## Subject key

A stable string:

- `load`, `memory.available`, `memory.pressure`, `swap`, `memory.wired`, `open_files`,
  `kernel_zone`;
- `fs.free:<fs-key>` (share threshold, raised by absolute free-bytes thresholds when configured),
  `fs.ttf:<fs-key>`, `fs.rate:<fs-key>` (only when `fill_rate_warning` is configured);
- `agent:<pid>:<start µs>`;
- `growth:<label>[/<subdir>]` (a subdirectory is a subject only while its growth is not clear of
  the alert size or its subject is in a warning tier; at most 32 per target, warning tiers first,
  so the state recorded with each sample stays within a history line; a warning subdirectory
  missing from the latest measurement recovers through `clear_samples`, or is unreadable when the
  measurement failed);
- `probe`.

## AlertState

Per subject key:

| Field | Type | Rule |
| --- | --- | --- |
| `tier` | `ok`\|`warning`\|`critical` | retained while unreadable (FR-021) |
| `readable` | bool | false ⇒ displayed `unknown` |
| `since` | time | when `tier` was entered |
| `recovery` | int | consecutive samples meeting the recovery condition |
| `reported_tier`, `reported_at` | tier, time | last unsuppressed tier event |
| `entry_suppressed` | bool | whether the event that entered `tier` was suppressed; the paired recovery event inherits it |
| `unreadable_at`, `readable_at` | time | last unsuppressed availability event of each kind |

The whole state carries `boot` and `interval` (seconds). It is stale when another boot recorded
it, or when its age is greater than max(`max_gap`, 2 × `interval`) (FR-023).

## AlertEvent

| Field | Type |
| --- | --- |
| `time` | time |
| `subject` | subject key |
| `kind` | `tier` \| `availability` |
| `from`, `to` | tier, or `unreadable`/`readable` |
| `value`, `threshold` | number or string, or absent |
| `suppressed` | bool |

### Transition rules (summary of FR-020…FR-022)

```text
worse condition met in one sample ─────────────────▶ enter worse tier, recovery=0, event; entry_suppressed=suppressed
in tier T, sample meets T's recovery condition ────▶ recovery++ ; when recovery ≥ clear_samples:
                                                      critical→warning unless warning recovery also met (then ok);
                                                      event, suppressed = entry_suppressed
sample does not meet recovery condition ───────────▶ recovery=0
unreadable ────────────────────────────────────────▶ readable=false (tier kept), availability event
suppression (worse): suppressed ⇔ an unsuppressed worse-tier event within the cooldown already reported ≥ `to`
suppression (availability): suppressed ⇔ an unsuppressed event of the same kind within the cooldown
```

## History record (sample series, `s-*.jsonl`)

One JSON object per line:

- `v`: 1;
- `type`: `sample`;
- `interval` (seconds, matching `state.interval` after rounding both to the nearest nanosecond);
- optional `loss_max_gap_ns`, `loss_scopes` and `loss_claims` for [rapid loss](../005-disk-requests/data-model.md#rapid-loss);
- `sample` (above);
- `events[]`;
- `state` (subject key → AlertState);
- `boot`.

A line holds at most 1 MiB; longer lines are skipped as damaged.

## Growth record (growth series, `g-*.jsonl`)

One JSON object per line:

- `v`: 1 (Growth record.v);
- `type`: `growth` (Growth record.type);
- `time`;
- `label`;
- `subdir`: present for a pattern match; absent for the target itself or its total;
- `def`: hash of path and pattern, so a redefined target starts a fresh baseline (16 hex
  characters of SHA-256);
- `size` or `status` (`absent`, `denied`, `timeout`, `error`);
- `duration`.

`time` is when the measurement started. `label` and `subdir` are stored redacted and
display-sanitized. A label changed by redaction gets `#` and the first 8 characters of `def`, so
distinct labels that redact alike stay distinct. Subdirectories whose names sanitize alike are
one record with their summed size, so a subdirectory's identity never depends on which others
exist. A pattern target writes its total and one record per matched subdirectory, all with the
same time; a failed measurement writes one record with its status. Records are validated on
read; an invalid one stops recording, as for samples.

## GrowthTarget (policy)

| Field | Rule |
| --- | --- |
| `label` | unique, matches `[A-Za-z0-9._-]{1,64}` |
| `path` | absolute or `~/…`; cleaned; no `..` components |
| `pattern` | optional; one path component; `*` is the only wildcard |
| `alert_size` | bytes, from policy key `alert_gib` × 2^30; default 5 GiB; 0.001 GiB to 102,400 GiB |

## Files (state directory, D-16)

```text
<state>/
├── lock                       # existing (F02)
├── plans/ , audit.jsonl …     # existing (F02), never touched by F03
└── samples/                   # 0700, created only by watch
    ├── s-YYYYMMDD-NNNN.jsonl  # 0600, append-only sample segments
    └── g-YYYYMMDD-NNNN.jsonl  # 0600, append-only growth segments
```
