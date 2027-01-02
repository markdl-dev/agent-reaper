# agent-reaper

> **Experimental alpha. Keep it off production hosts.** Try Agent Reaper in a
> disposable environment. Linux process observation is partial, and disk
> cleanup is still planned.
>
> Cleanup defaults to report-only. Keep that setting unless you accept the
> risk of stopping real processes. Review every plan before authorizing it.
> `apply` sends SIGTERM to eligible targets. Applying a separately authorized
> escalation plan sends SIGKILL.
>
> The software is provided "AS IS" under Apache-2.0, without warranty.

Source version [0.1.0-alpha.8](VERSION) · [Changelog](CHANGELOG.md).
This version identifies the development source. No binary release has been tagged.

Agent Reaper helps you inspect and clean up processes on hosts that run AI
agent harnesses such as OpenClaw, Hermes, Claude Code and Codex, alongside
MCP servers, headless browsers, development servers and Docker/Colima.

Scans are read-only. Some commands write local state even with cleanup disabled.
For example, `watch` records history, `watch --timeline` also records disk evidence,
and `serve` writes a login token.

Cleanup requires a previewed, explicitly authorized plan. Agent Reaper
revalidates each target immediately before acting and records actions in
an append-only audit ledger.

Agent Reaper can inspect processes, apply authorized process cleanup plans,
monitor resources and show a read-only dashboard. See the
[roadmap](docs/spec-kit-feature-roadmap.md) for the next planned feature and
verification records.

## Build

```sh
make build          # CGO_ENABLED=0 go build -o bin/agent-reaper ./cmd/agent-reaper
make test           # go test -race ./... (spawns only disposable fixture processes)
make lint           # gofmt, go vet, staticcheck
```

Requires Go 1.25. macOS is fully supported; Linux builds run with partial observation
(detached processes are reported `unknown` because service-manager membership cannot be
established there).

## Usage (read-only)

```sh
agent-reaper scan                 # agent-related processes with verdicts
agent-reaper scan --all --json    # every process, versioned JSON (schema v1)
agent-reaper explain <pid>        # evidence behind one verdict
agent-reaper doctor               # what this host lets agent-reaper observe
```

Verdicts: `protected`, `in-use`, `orphan-candidate`, `unknown`, `not-agent`. A process is
an `orphan-candidate` only when every condition holds: a worker role (subprocess, helper,
MCP server, browser, dev server) of an agent harness, owned by you, fully readable,
detached from its launching parent, not a service-manager job, idle, past the start-up
grace period, without a terminal, and with no protection applying to it or its tree. Age,
memory, missing TTY, PPID 1 or words in a command line are never enough on their own.

Optional policy file (`~/.config/agent-reaper/policy.toml`, or `--policy`): see
`specs/001-process-inventory/contracts/policy.md`. A malformed policy stops the command
(exit 4) instead of being ignored.

## Dashboard (read-only)

```sh
agent-reaper serve                # browser dashboard on http://127.0.0.1:7341/
agent-reaper serve --listen 127.0.0.1:8080
```

`serve` runs in the foreground until Ctrl-C. At each start it writes a new one-time login
token to `dashboard-token` in the private state directory (mode 0600) and prints that file's
path, never the token. The printed path is redacted like all other output, so a
secret-shaped path segment shows as `[REDACTED]`; the file is always `dashboard-token` in the
state directory. Paste the token into the login page: it works for one login within
10 minutes; restart `serve` for a new one. After login the pages live under a random
per-session path (`/s/<prefix>/`); the session cookie is `HttpOnly`, `SameSite=Strict` and
scoped to that path, so other services on `127.0.0.1` or `localhost` never receive it.
Sessions live only in memory.

The dashboard shows the process inventory and per-process explanations, host resources with
alert states and history, and the audit ledger: the same data as `scan`, `explain`, `status`
and `audit`. It offers no actions: it sends no signals, creates no plans and
changes no file other than its token file (plus the state directory and its lock when
they did not exist). It listens only on a loopback address, or on an exact Tailscale
address assigned to this host; wildcard, LAN, link-local and public addresses and host names
are refused at start (exit 5). Every request passes a Host check, every form an Origin and
CSRF check, and every response carries a restrictive content security policy. A busy state
lock at start (for example during `apply`) exits 6 without writing a token. Remote use through
`tailscale serve`, refused exposures and the full rules: [docs/dashboard.md](docs/dashboard.md).

## Disk pressure preview

Run `agent-reaper disk-preview` or `agent-reaper disk-preview --json` to inspect
available bytes, free-space and time-to-full alerts, and configured fill-rate alerts.
The preview uses the same thresholds and history window as `status`. It skips
agent collection and the optional gateway probe. Available bytes come from
the current sample. F03 tiers and transitions are provisional. A tier can carry
over from a previous volume at the same path, even after a downgrade to warning.
Sample history quality describes the recording stream only. This preview cannot
verify device continuity, sustained pressure or incident recovery.
Missing history can leave time-to-full unknown. Use `watch` to collect history.

Follow up manually. The preview cannot inventory artifacts, identify owners, record
incidents, contact agents, verify cleanup or delete anything. It writes no state.

## Disk inventory and local review

Use `agent-reaper disk-sweep --help` for limits. Start with a small physical
directory you control. Each root must be absolute and free of symlink components.

```sh
agent-reaper disk-sweep --root "$dir" --depth 8 --entries 5000 --budget 5s --json
agent-reaper disk-sweep --root "$dir" --interval 1h --count 6 --pressure warning
agent-reaper disk-sweep --root "$dir" --review
```

Global flags can go before or after `disk-sweep`. For example,
`agent-reaper --json disk-sweep --root "$dir"` prints one JSON object per line.
The sweep checks the syntax of `--policy` and `--state-dir` but never opens
either path through those flags. Usage errors print fixed help without
repeating your arguments.

For broader coverage, `--system` selects the root filesystem and, on macOS,
the Data volume first. The sweep skips the system trees `/dev`, `/proc` and
`/sys`, including their descendants. Ordinary directories such as
`~/dev/project` remain in scope. A walk from `/` skips `/Volumes` but includes
ordinary nested directories named `Volumes`. Other mounts require explicit roots. Linux skips bind
mounts of files and directories even on the same device. If the kernel cannot
check mount boundaries, coverage is incomplete. Repeat `--root`
up to 16 times in place of `--system`. Results follow argument order.
Roots share a 10,000-entry and 10-second default budget, with depth 16.
Avoid overlapping roots and never add volume totals across roots.
Ordinary sweeps stop reading names at the entry limit, even to check
for the end of a directory. The current walk and later walks report an `entries`
gap even if no files remain.
Check `complete` and `gaps` before interpreting sizes. Narrow the scope to
investigate incomplete results. A stalled syscall can outlive the deadline.
The command stops polling on timeout. The worker checks for cancellation
between root path components and before reopening the root after traversal.
Each inventory, help, version or usage write
gets a separate time limit equal to `--budget`. Help, version and usage default to
10 seconds if the budget is invalid or hasn't been parsed yet.
Interrupting the command also stops the wait
for blocked output. If the reader closes the stdout pipe, the next write
fails and the sweep exits 1.

The report includes filesystem usage and available bytes, observed logical
and allocated regular-file bytes, usage groups and up to ten large files.
For each root, `capacity_at` records when the filesystem returned capacity
and `at` records when the scan finished. The two readings can be seconds apart.
Ordinary sweeps count each multiply linked file once per root. Root and
file IDs are hexadecimal device and inode pairs. Match them locally with
file metadata. No paths or contents appear. Ordinary files count alongside
agent-related files. Directory names are hints. Agent, project and session
remain unknown without fresh corroboration.
Snapshots, shared storage and open deleted files complicate accounting.

The first check runs immediately. Repeats wait at least one minute after
each check. Omit `--interval` for a single check, including `--review`.
An explicit zero interval is invalid. Choose either `--below-bytes N` for strictly less than N available
bytes or `--pressure warning` (includes critical) or `--pressure critical`.
`--below-bytes`, `--count`, `--entries` and `--depth` take positive decimal
integers. Leading zeros are allowed, so `--count 010` means ten checks.
If you repeat a numeric, duration or `--pressure` flag, every value must
be valid. The last value takes effect. Both triggers use current capacity. Pressure uses built-in
F03 defaults without history or local policy overrides. The command stays in
the foreground. See [rapid loss](#rapid-loss) for watch sampling.

Use `--review` with one explicit `--root` and a single scan. It cannot be
combined with `--system` or repeated scans. After a complete scan, the
command displays an exact report ID. Type
`approve ID`, then `ack ID`, then `claim ID`, using the printed ID each time.
Use `refuse ID` to stop. The local request lasts at most one hour in memory.
Review keeps the original directory open. A claim triggers a fresh scan even
if pressure has fallen. Review records the local receipt time as `claimed_at`.
If the claim falls at or before preview completion, or the next capacity
reading falls at or before the claim, review refuses the comparison (exit 5).
If the path no longer identifies the original root,
review stops before scanning the replacement. Compare signed
allocation and available-space changes and the provisional free-space tier.
A gain cannot prove removal or incident recovery. Check `disk-preview` again.
The review stays unresolved. Nothing is sent, persisted or deleted.
When review ends, the command waits up to 100 ms for the directory to
close. A close error or timeout causes exit 1.
[CLI details and exit codes](specs/005-disk-requests/contracts/cli.md).

### Resume a large inventory

For a large root, run one slice at a time. This example uses `jq` and
keeps the checkpoint in your shell. Turn off shell tracing first.

```sh
report=$(agent-reaper disk-sweep --root "$dir" --incremental --json)
printf '%s\n' "$report" | jq '.roots'
next=$(printf '%s\n' "$report" | jq -er '.checkpoint' |
  agent-reaper disk-sweep --root "$dir" --incremental --json --resume)
printf '%s\n' "$next" | jq '.roots'
```

Keep the latest checkpoint private. Its hashes can reveal guessed names.
The checksum catches copying errors. Anyone can make a token, so resume
only your own output. Agent Reaper saves nothing. Drop the token to start
over. Repeat the ordered roots or `--system` and the same depth. Leave
triggers, repeats and review off.

Incremental sweeps skip files with more than one hard link and report a
`hardlink` gap for each name encountered. The root's `identity` is a
SHA-256 digest of its device, inode and mount ID, truncated to 32
hexadecimal digits. File IDs still show the device and inode numbers.

Read `files` and byte counts as observations from this call. For progress
across calls, check each root's `historical_pass`. Its totals can include
files that have since changed or disappeared. Never add reports together.
When `exhausted` is true, check `skipped` for gaps. The next turn starts
a fresh pass for that root and rereads files, including nested edits.
A pass across calls always leaves `complete` false. A `changed` gap can
mean that a parent directory changed while the sweep visited its children.
Check that directory again on the next pass. If you see `workers_busy`,
resume with the latest checkpoint in a new process.

Roots share up to 10,000 entry attempts per call. The first turn rotates.
A directory page gets up to 2 seconds by default. Adjust `--dir-timeout`
for slow storage or add `--throttle 1ms` to delay each new entry lookup.
Restarting a wide directory costs name reads. At a `limit` gap, narrow
the scope. See the [slice contract](specs/005-disk-requests/contracts/cli.md#increment-f)
for counters and caps. No slice grants cleanup authority.

## Host monitoring

```sh
agent-reaper status               # current host pressure with alert states (writes nothing)
agent-reaper status --json        # versioned JSON (schema v1), base units
agent-reaper watch                # foreground: sample every 60 s and record history
agent-reaper watch --interval 30s --count 10
```

Both commands show:

- load per CPU and CPU use;
- available memory and the kernel's memory-pressure level;
- compressed and wired memory;
- swap and swap-out activity;
- free space, fill rate and time-to-full of the filesystem holding your home directory, plus any
  `[[monitor.filesystem]]` you add. Use a directory, a regular file or a
  symbolic link to either. The collector reads no file contents.
- host-wide open files;
- on macOS, the in-use count of the 1 KiB kernel allocation zone and its hourly rate. This is an
  unverified upstream hypothesis, not a diagnosis, and it raises an alert only when you configure
  a threshold;
- agent processes by harness: process and session counts and total memory, the top processes by
  memory, CPU and open files (`monitor.top`, default 5; open files are counted for at most
  `monitor.fd_cap` processes, default 100, largest memory first).

For each listed agent, `status` compares CPU time and resident memory across its
sampling window. Within one `watch` run, later samples compare consecutive endpoints.
Sleep and wall-clock changes don't count. A change in either counter means `active`.
`quiet` means neither changed at the available resolution. It doesn't prove abandonment.
A changed identity or missing counters make the comparison `unknown`.

The CPU estimate reserves one logical CPU, then subtracts the largest of one-minute
load, busy cores and the number of recognized agents averaging at least 0.9 cores.
It rounds demand up and never suggests fewer than zero additional one-core jobs.
For example, eight CPUs with three heavy agents and lower host readings leave four
jobs. Missing inputs mean no estimate. This advice ignores memory and I/O limits.
It never changes scheduling, cleanup decisions or alert thresholds.

A process at or over a `[cleanup.runaway]` memory or open-file threshold, or over the CPU
threshold throughout `monitor.persistence`, is flagged. Each flagged process shows one of: the
`agent-reaper plan --runaway <pid>` command and whether the `runaways` mode permits it, when it
is a runaway candidate; its protection and the advice to use its harness's own controls; or why
it is not a candidate. Flagging never creates a plan, writes the audit ledger or sends a signal.

Each metric has an alert state: `ok`, `warning`, `critical` or `unknown`. A metric that cannot be
read is `unavailable` with a reason, and never shows as `ok`. On Linux, macOS-only metrics are
`n/a`.

- `status` never writes, never takes the state lock and signals nothing (constitution
  Principle I).
- `watch` stays in the foreground. It records each sample as append-only history under
  `<state>/samples/`, with owner-only permissions. Alert states use hysteresis, and repeated
  alerts use a cooldown. Derived values such as the fill rate need that history.
- History pruning defaults to 14 days and a 64 MiB cap. It covers only the
  recorder's own history segments
  (`docs/decisions/0002-monitoring-history-retention.md`). The audit ledger and plans are never
  touched. Damaged or invalid history records stop recording, and so pruning, until the damaged
  segment is inspected or removed. `doctor` reports this.
- Nothing is reclaimed or restarted and no notification is sent. No network connection is made
  unless you configure the optional gateway probe below.

### Rapid loss

`watch` reports a drop of **more than 2 GiB** in available space within
15 minutes, even with hundreds of GiB free. It compares each recorded
sample with the highest fresh reading in that window. Exactly 15 minutes
counts. Exactly 2 GiB does not. A reboot, stale gap or changed volume
breaks the comparison. Keep the sample interval below 15 minutes.

Read `RAPID LOSS` in the terminal or consume `rapid_loss_alerts` on each
`watch --json` line. Check `rapid_loss_gaps` for missing baselines,
failed filesystem readings and incomplete walks. Watch suppresses a repeat
on the same device only if the previous drop qualifies under both the
recorded and current `max_gap` settings. Older records without that setting
can supply a baseline but cannot suppress an alert. Watch can alert again
after the rolling drop falls to 2 GiB or less.

Each JSON alert has a unique `alert_id`. If a write fails, watch keeps
`recorded` false and shows the error. It can still report the drop if it
reads back the exact, complete sample under the state lock. Another watcher
can report a still-qualifying drop if the first write left no sample.

A readable line can still be lost after a failed flush. If watch cannot
verify the line or stops before printing, you may miss the alert. Check
the write error even if an alert appears.

Watch rejects a sample if two filesystem readings share a key. Different
keys can still refer to the same device.

Match the device number in the alert to the disk summary
above it. The 15-minute comparison leaves the pressure alert window
unchanged.

Directory measurements are optional. Pick small output directories on a
monitored volume. For example, add this entry to the policy file.

```toml
[[monitor.loss]]
path = "~/example/build"
kind = "build"
```

Use up to eight entries. Choose `directory`, `cache`, `build`, `emulator`,
`project`, `agent`, `temp` or `worktree`. The number in the report starts at 1 in policy order.
Watch divides 2,048 entries evenly across the directories. Walks run
concurrently for up to 250 ms within the remaining sample budget.
`budget_exhausted` skips a sample. A `timeout` affects one scope.
Watch discards late results and retries once the old worker returns.
`rapid_loss_recovered_scopes` lists scopes that resume reporting.

The report shows signed changes in host swap use and complete directory
allocations. With intermediate readings, it can show whether a rise
reversed or stayed above baseline through the alert. With only two
readings, persistence is unknown. Check `gaps` for missing swap readings,
failed walks and scopes that changed or disappeared between samples.
Matching endpoints still give a signed change even when a gap leaves
persistence unknown.

A label describes the directory. An agent seen at both ends
may have been idle. Neither identifies a writer. Since directories can
overlap, the estimate subtracts only the largest increase from the loss,
down to zero. Swap use has no known location and gets no credit. Recheck
after work finishes to see what persists. See the [alert contract](specs/005-disk-requests/contracts/cli.md#increment-g)
for gaps and private history fields.

### Local disk timeline

To investigate a rapid loss, start recording before the work begins.
Use small, explicit `[[monitor.loss]]` directories on the volume of
interest. For example, give a build output directory the kind `build`
and a dedicated scratch directory the kind `temp`.

```sh
agent-reaper watch --timeline --interval 30s
```

In another terminal, run `agent-reaper timeline` for the latest 100
frames and up to 16 incidents. To inspect one loss window and its
follow-up readings, copy the `alert_id=...` assignment from the
`RAPID LOSS` line into that shell, then run the query.

```sh
agent-reaper timeline --incident "$alert_id" --json
```

Use the same `--state-dir` as watch. Queries never create it
and have two seconds to read and print the report. A closed output
pipe gives exit 1. Ordinary watch never opens the timeline.

Each host frame keeps up to 64 devices. If more are readable, watch
reports `volumes_capped` in `timeline.gaps`. It reserves space for
devices with rapid loss alerts and fills the rest in target order.
If more than 64 devices alert at once, watch still shows every alert.
Only the first 64 IDs are queryable for that sample. Watch reports
`alerts_capped` when it omits IDs. A device missing at the start of
the window has no allocation baseline for that incident.

At the crossing and again after 5 and 15 minutes, compare allocated
bytes with the start of the loss window. Retained growth is the positive
difference still present. Temporary growth is the rest of the observed
rise to peak. A temporary file can come and go between polls. A negative
file delta may also mean the file moved out of scope. If a file moves
between two watched directories and grows from 4 KiB to 12 KiB, watch
reports 8 KiB of growth when both walks are comparable. A move alone
adds no file change. If the destination just recovered after a timeout,
watch can see that the file is still present. It waits for another
measurement there before reporting growth. If watch spots the file
before a walk times out, it keeps the device and inode in memory.
Watch won't report a disappearance on that pass or a creation if
the file moves back on the next pass. That sighting supplies no size
or writer evidence. The same applies to hard links. If overlapping
walks see different sizes, the latest measurement becomes the next
baseline. If the latest readings have the same timestamp but disagree
on size, watch marks the pass partial and skips that file's change.
The next clear measurement starts a new baseline for that file.

The signed change in available space uses the crossing as its baseline.
A missing comparable reading shows as unknown. If host readings are
more than two minutes apart before the crossing, the allocation figures
are partial and the incident has no file links. File samples alone
cannot fill that gap.
If several slots point to the same directory, including through Linux
bind mounts, the report uses the first slot with comparable readings at
both ends. A different mount in that slot breaks the comparison. If
both readings predate `root_id`, separate bind mounts can appear twice.
Never add scope or volume figures. Roots can overlap and APFS volumes
can share storage.

Watch samples file metadata again roughly every two seconds between
host readings when time permits. Each extra pass gets 100 ms. Watch
with `--timeline` checks the state directory and its `timeline` and
`samples` directories before and after each walk. It skips them even
through bind mounts. A replacement during the walk invalidates the
measurement. A change in what watch excludes starts a new baseline
for that root, including when you switch recording on or off.
Neither mode reads workload file contents. A worktree with only
protected entries excluded can supply a partial timeline baseline.
Its ordinary rapid loss estimate stays incomplete. A gap in any slot
makes the allocation figures partial for that reading and later readings
in the same incident. This includes a slot added after the baseline,
a missing alias and protected entries skipped between host samples.
The report still shows comparable slots.

A restart starts a new file baseline. Stored readings remain queryable.
Watch reports a recovered scope at the next host sample, even when
the retry succeeded between samples. If only the visible part of a
worktree recovers, its slot appears in `timeline.recovered_scopes`
alone. If watch loses the boot ID or the recorder is still busy,
the next recorded frame reports `sample_gap`. Watch starts a new
file baseline and reports no disappearances across the gap.

The timeline and current alert details keep the `temp` and `worktree`
labels, even for a timeout. Monitoring history records both as
`directory` with distinct identity stamps. If you relabel a measured
`directory` as `temp`, the alert shows `baseline directory, current temp`
and gives that scope no credit for the loss. To revert to
a build that predates the timeline, remove the new policy entries or
change their kinds to `directory`. Leave the history files in place.

#### Connect a cooperating macOS task

Have the launcher supply five opaque, non-secret IDs. Each must be
32 lowercase hexadecimal characters. The variable names are
`AGENT_REAPER_TRIGGER_ID`, `AGENT_REAPER_TASK_ID`,
`AGENT_REAPER_SESSION_ID`, `AGENT_REAPER_ACTOR_ID` and
`AGENT_REAPER_PROJECT_ID`. Use random identifiers. Never use credentials,
names, paths or prompts.

Run `agent-reaper timeline-task` as a direct child of the worker, or
of a launcher that will exec the worker in the same process. It prints
a JSON array with the parent PID and kernel start time. The launcher
can publish that array atomically in a private 0600 file outside the
observed roots. Pass its absolute path to
`watch --timeline --task-file "$file"`. Watch checks that the file
belongs to the current user, has mode 0600 and has only one link.
It repeats those checks after reading the file. The launcher should
replace the file when task ownership changes. A supervisor can combine up to
eight entries in 4 KiB and supply a `root` object with `pid` and
`start_us` to require an ancestor match. The worker cannot be its own
root. Register the actual writer once. If two entries claim the same
PID and start time, watch reports `ambiguous` and leaves that process
unlinked, even if it closes the file between checks. If two declared
processes both hold the same file open for writing, watch reports
`ambiguous` and leaves that file unlinked. This holds even if the
file gains a hard link between scans.

Watch checks the boot ID, process and any declared lineage before and
after reading the descriptors, even if a scan fails. If any declaration
fails those checks (`identity_unverified`) or a scan falls short
(`descriptor_gap`), watch keeps the verified tasks and leaves every
file in that frame unlinked. A missing handle could
belong to a second writer. Queries also hide links in older frames with
either gap. A process that started after the file
observation gets no link, even if it has the file open when watch checks.
A writable handle on the same device and inode shows access. It cannot prove who
issued the write. Missing or conflicting evidence leaves the writer
unknown. Task IDs are claims.
No contact, deletion or incident closure follows. Linux only reports
allocation and volume evidence.

#### Storage and gaps

The extra store is `<state>/timeline/events.db`. The binary includes
SQLite. The 1.5-second append budget includes state checks and locking.
Watch checks every stored frame before pruning observations older
than 24 hours. It keeps up to 4,096 frames or 3 MiB of payload,
whichever fits. A frame over 32 KiB is skipped (`frame_limit`).
Allow 8 MiB for the database and another 8 MiB for
a temporary copy of the previous image. SQLite has a 32 MiB heap limit.
Go also holds the file images and decoded frames in memory.

Watch requires at least 64 MiB available on both the state and timeline
filesystems. It checks both again after building the new image. If
either falls short, watch skips the write and retries on later samples.
Check the `timeline` field for failures and coverage gaps.

On Linux, the state lock, database and journal must each share their
parent directory's mount. Watch and queries refuse a same-device bind
mount at the `timeline` directory. If you mount a separate filesystem
there, dedicate it to one state directory. Two state locks cannot
coordinate writes to a shared database. Linux needs `statx` mount IDs
for these checks, including when other commands open the state lock.

Watch reads back the synced journal before overwriting the database.
It checks both files byte for byte before removing the journal and
rechecks the state lock before each change. A failed check
can leave the journal in place for inspection. Unsafe permissions,
damaged records or a leftover journal stop reads and writes. Watch
rejects page count mismatches, repeated file changes within one frame,
duplicate incident IDs and file changes in a frame marked `sample_gap`.
When both readings survive for the same boot and volume, the reported
loss must equal the drop in available bytes.
Watch never repairs or migrates the database. Legacy history and audit
retain their own formats and limits.

### Growth targets

You can name directories whose growth `watch` measures. There are none by default:

```toml
[monitor]
growth_interval = "6h"   # how often each target is measured (1h..168h; retention must be at least twice this)
growth_timeout  = "60s"  # time limit per target (1s..15m)
growers         = 3      # largest growing subdirectories shown (1..20)

[[monitor.growth]]
label = "caches"         # unique, [A-Za-z0-9._-]{1,64}
path = "~/Library/Caches"
pattern = "*"            # optional: also measure each matching subdirectory ("*" only wildcard)
alert_gib = 5            # warning when it grew by this much over its baseline
```

- Only `watch` measures, one target at a time, in the background, so sampling is never delayed. A
  measurement still running when `watch` stops is discarded. `status` shows the last recorded
  values and never walks a directory.
- The size is the allocated storage of the tree, like `du -skx`. Hard-linked files count once.
  Symbolic links are never followed, a symlinked target is an error, other filesystems are
  skipped and no file is opened. An unreadable subdirectory makes the measurement `denied`; a
  partial size is never reported.
- Growth is compared with the newest measurement at least 24 hours old, or else the oldest at
  least 3 hours old. Until then it is `insufficient history`. Changing a target's path or pattern
  starts a new baseline.
- History keeps the label, subdirectory name, size or failure status, and duration, never the
  path. Labels and names are redacted and sanitized.

### Gateway health probe

An optional loopback health check for a local OpenClaw gateway. It is off by default:

```toml
[monitor.openclaw]
health_url = "http://127.0.0.1:18789/healthz"   # http, 127.0.0.1, [::1] or localhost, explicit port, /healthz or /readyz
timeout = "2s"                                  # 100ms..10s
```

- Any other address (https, another host, a missing port, credentials, a query, a fragment or
  another path) is rejected when the policy loads (exit 4). The error never repeats credentials.
- `status` and `watch` send one GET per sample, with no credentials, cookies or proxy, follow no
  redirect, read at most 4 KiB and discard it. A 2xx status is `ok`; anything else is `critical`
  with a reason (`http_status`, `timeout`, `refused`, `redirect` or `error`).
- Output names the address and timeout. History keeps only the outcome, status code, latency and
  reason. `doctor` reports the probe's configuration and never contacts it.

Settings live in the `[monitor]` section of the policy file
(`specs/003-resource-monitoring/contracts/policy.md`). Default thresholds are relative (shares
of capacity, multiples of the CPU count, time-to-full), never host-specific sizes.

## Cleanup plans

```sh
agent-reaper plan [--only <pid>,...] [--runaway <pid>,...]   # build and save a cleanup plan
agent-reaper plan list                                       # saved plans and their status
agent-reaper plan show <plan-id>                             # one saved plan
agent-reaper audit [--plan <id>] [--outcome <o>,...]         # append-only audit ledger
```

`plan` observes the host several times across a stability window and saves a plan of
eligible orphan trees: agent subprocesses, helpers and MCP servers (`orphans`), headless
or automation browsers (`browsers`) and dev servers (`dev-servers`). Each plan member has
its identity snapshot, reason and evidence. The preview also lists:

- **Report-only candidates**: eligible, but their category is in `report` mode.
- **Excluded processes**: shown with the reason they were left alone.
- **Runaway candidates**: busy detached workers over a memory, CPU or open-file threshold
  in every sample. They are planned only when named with `--runaway`.

Every plan has an id, a full SHA-256 digest and an expiry, and is recorded in the audit
ledger.

`plan` itself never signals anything. It writes only its plan file and audit records under
the private state directory: `~/Library/Application Support/agent-reaper` on macOS, or
`--state-dir`. The directory is mode 0700, and its files are 0600.

## Applying a plan

```sh
agent-reaper apply <plan-id> --digest <digest>    # the exact command is printed by `plan`
```

`apply` refuses the whole plan, records why, and signals nothing in any of these cases:

- the digest is missing, abbreviated or wrong;
- the plan is expired, already applied or interrupted;
- the plan file was altered, or was created by another user;
- the policy changed since the plan was created;
- a category in the plan is not in `apply` mode;
- the audit ledger is damaged;
- the host cannot watch processes for exit and program replacement (Linux).

Otherwise `apply` observes the host again and handles each tree as follows:

- A tree is stopped only if every member is still the same process (same pid, start time,
  owner, executable and command name) and still eligible.
- Each member is watched for exit, program replacement and new children before its final
  check.
- Each member receives one graceful stop request (SIGTERM), never a group signal.
- After one bounded wait, members are recorded `done`, `survived` (still running; never
  forcibly killed by this apply) or `raced`.

Every intent and outcome is durably recorded before the next step. A crashed apply is recorded
as `interrupted` by the next `plan` or `apply` and is never resumed.

### Escalating survivors

```sh
agent-reaper plan --escalate <applied-plan-id>   # separate plan: forced termination of survivors
agent-reaper apply <escalation-plan-id> --digest <its digest>
```

Forced termination (SIGKILL) only ever happens through a separate escalation plan, authorized with
its own id and digest. Escalation is refused unless all of these hold:

- the source plan completed an apply;
- every category involved has `escalation = true` in the policy (the default is `false`).

It includes only members recorded `survived` whose identity is unchanged and whose tree had no
`raced` or `identity_mismatch` outcome. Applying it re-checks every member exactly like a normal
apply. Re-qualification is relaxed only for activity, because a process handling a stop request
may be busy. An escalation plan cannot itself be escalated. The residual identity race
that remains on macOS is explained in `docs/safety/process-identity.md`; `doctor` reports it as
`identity-check`.

Each category has a mode in the policy file's `[cleanup]` section: `off`, `report`, `plan`
or `apply`. Every category defaults to `report`, so out of the box no plan is ever saved.
The tool never raises a mode on its own. See `specs/002-process-cleanup/contracts/policy.md`.

Exit codes:

| Code | Meaning |
| --- | --- |
| 5 | Refused: an unsafe state directory, or a refused `apply` (recorded in the ledger) |
| 6 | Another `plan` or `apply` holds the state lock |
| 7 | The audit ledger is damaged or could not be stored durably |

`audit` reports every malformed, truncated, reordered or edited record. `agent-reaper doctor`
reports the state directory, ledger integrity, file system and durable-flush method.

- Product plan: `docs/plans/agent-reaper-product-plan.md`
- Upstream inventory and audited hazards: `docs/research/upstream-inventory.md`
- Governance: `.specify/memory/constitution.md`

License: Apache-2.0. See `LICENSE` and `NOTICE`.
