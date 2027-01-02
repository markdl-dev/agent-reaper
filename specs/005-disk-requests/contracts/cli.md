# CLI contract

agent-reaper disk-preview [--json] accepts the status policy and state directory options.
Read current F03 filesystem tiers and transitions. Skip agent and network probes.
Show sample history quality, cooldown, operator action and unavailable providers.
Exit 0 for a produced report including degraded evidence, 2 for usage, 4 for policy.
No send, reply, persistence or cleanup command is available in A or B.

Future contact requires explicit confirmation of exact evidence and destination after
fresh validation. Use authenticated, ordered replies bound to recipient and correlation.
No fallback destination. Keep delivery unavailable until C acceptance.

Metric transitions appear in F03 order. Each entry in the JSON transitions array
has kind, from, to and suppressed. An empty array may be omitted. Text marks
suppression on each affected event. The metric-level suppressed field reflects
F03 tier entry suppression independently of availability events. Text retains
that marker unless a suppressed tier transition to the same tier already shows it.

The preview uses the ordinary F03 status history window. The timestamp and
`available_bytes` describe the current sample. Missing bytes are null.
`sample_history` describes the stream only (current, stale, incomplete or unavailable).
`f03_tiers` is always provisional. Both `persistence_evaluation` and `device_lineage`
are unavailable. Text and JSON explain that inherited tiers can reflect previous
volumes and only the integrated workflow in increment C can verify continuity and
persistence. No per-volume history verdict or sustained flag is emitted.

The JSON history_stale and history_incomplete flags are independent. When both
apply, sample_history is stale and text preserves both flags. Incomplete records
never hide that F03 discarded stale state.

## Increment E

`disk-sweep (--system | --root PATH ...) [--entries N] [--depth N] [--budget D]
[--below-bytes N | --pressure (warning | critical)]
[--interval D --count N | --review] [--json]`

Global flags may precede or follow `disk-sweep`. Output is always plain
unless `--json` is set. The sweep accepts `--no-color`, checks that
`--policy` has a nonempty path and that `--state-dir` has an absolute path,
and accesses neither through those flags. Usage errors print only the
fixed sweep help to stderr (exit 2). The CLI also uses this help for
any exit-2 error when `disk-sweep` appears as a separate argument or an
inline flag value. This covers a missing command, malformed `serve`
flags (`--listen` and `--allow-host`) and a `--sample` interval too short
for the policy. Sweep help also takes precedence for
`timeline --incident=disk-sweep`. This keeps private paths out of
diagnostics when malformed flags obscure the command. Valid commands can still use
`disk-sweep` as a flag value.

Use physical absolute paths. System scope starts at / on Linux and at
/System/Volumes/Data then / on macOS. Stay within each root mount. Skip
symlinks, special files, reserved trees and nested mounts, including Linux
bind mounts of files and directories. Reserve `/dev`, `/proc` and `/sys` and
their descendants even for explicit roots. The same names below other
directories do not trigger this exclusion. When walking from `/`, skip
`/Volumes`. Nested directories named `Volumes` and explicit volume roots
remain eligible. Linux requires statx mount IDs and
openat2 with RESOLVE_NO_XDEV. Check both even for empty roots. Missing
support makes coverage incomplete and prevents review. Scope limits
follow data-model.md Sweep.bounds. Default depth 16, budget 10s, entries
10000. Check the shared entry count before every directory read, including
after recursion and on later roots. At zero, report an `entries` gap for
each affected walk without probing for EOF, even on an exact fit.
The first sample runs immediately. Wait at least 1m between samples,
up to 1440 total. Supply `--interval` only with a count of 2–1440.
Omit it for a single sample, including `--review`. Zero is invalid.
Triggers check current available bytes or default F03 free
tier before walking. `--count`, `--entries`, `--depth` and `--below-bytes`
take positive decimal integers. Each `--below-bytes` value must be at most
9223372036854775807. Leading zeros keep their decimal meaning.
Base prefixes and digit separators are invalid. The sum of all components
of a `--budget` or `--interval` duration must fit in a signed 64-bit
nanosecond count. Each `--pressure` value must be `warning` or `critical`.
Every numeric, duration and pressure value must pass validation. An invalid
occurrence causes a usage error even if a later value is valid. Otherwise
the last value of each of these flags takes effect.
A skipped walk has incomplete coverage.

Text is default. JSON emits one object per line. Inventory events carry
report.roots in input order. Check capacity_known before interpreting
capacity_bytes, available_bytes and used_bytes. Each root records capacity_at
when the filesystem returns a valid reading, even if a trigger skips the walk.
The at field marks root scan completion. Check complete and gaps before
using file totals. A timeout discards the sample. A pending filesystem call can
outlast the timeout. Check cancellation between root path components and
metadata calls, including after the capacity read and before the mount
probe. Stop before further traversal or root revalidation on cancellation.
Close open descriptors. If cancellation coincides with the interval timer,
stop without starting another sample.
No value implies reclaimability.

Each inventory, help, version or usage write gets a separate timeout equal to
`--budget`. Help, version and usage writes default to 10 seconds until the
parser reaches `--budget`. A missing or invalid budget restores that default
even after a valid `--budget`. Interrupt or termination stops the wait for
output, including the first review prompt.
A blocked write can leave a partial event. The command starts no further
writes or scans after output failure. A broken stdout pipe counts as an
output failure (exit 1).

Review requires one explicit `--root` and one complete scan. It cannot be
combined with `--system` or repeated scans. The preview prints
the SHA-256 ID of the timestamped report. Enter one newline-terminated verb,
space and full ID per prompt. approve → requested, ack → acknowledged,
claim → completion-claimed → unresolved with independent comparison.
The completion-claimed and final unresolved events carry the same claimed_at
timestamp in UTC. It records local receipt of the valid claim. Require
preview at < claimed_at < rescan capacity_at. If the wall clock breaks
this order, report an incomparable result and exit 5.
Keep the preview directory open through review to prevent inode reuse.
After review, wait at most 100 ms for the directory to close. Exit 1 on a
close error or timeout. If the scan expires before review takes ownership,
start closing the directory without waiting for the close to finish.
Check the reopened directory against the original mount, device and inode
before reading capacity or entries. Refuse a replacement without scanning it.
A timely refuse ends review with exit 5. All prompts share one deadline,
one hour after preview scan completion. This deadline includes review output.
If input expires, the command allows up to 100 ms to report unresolved and
exits 1 without accepting a late reply. If output stalls until expiry, it
exits 1 without attempting another write. No transport or store.
comparison.verified stays false. The free-space tier is a fresh observation
without history. Exit 0 for a report or completed comparison, 1 on timeout
or output failure, 2 on usage error, 5 on refused or incomparable review.

## Increment F

`disk-sweep (--system | --root PATH ...) --incremental --json [--resume]
[--dir-timeout D] [--throttle D] [--depth N] [--entries N] [--budget D]`

One foreground slice. E's scope, protections and numeric rules apply.
No pressure or byte trigger, interval, repeated scan or review. Without
`--resume` the command ignores stdin. With it, read one checkpoint string
without JSON quotes, optionally followed by LF, then EOF. Limit input to
13 MiB including LF. Reject malformed, damaged or mismatched input with
fixed help and exit 2. Keep tokens private and accept only your own.
Checksums cannot authenticate input. Supply the same scope mode, ordered
roots and depth. Other limits can change.

The single JSON object has stage `incremental`, `roots` in argument order,
`timed_out`, `checkpoint` and `action`. Never sum reports or overlapping
roots. Each root's inventory, groups and ranking cover this call alone.
Only a gap-free walk started and finished in one call can set `complete`.
Capacity requires a fresh reading. Check `capacity_known`.

- `attempted` counts charged entry reads, including abandoned pages.
  `entries` counts retained observations. An exact fit needs another
  turn to check EOF.
- `pending` counts unfinished directories and queued children. It cannot
  count undiscovered descendants. `skipped` counts gap events other than
  pending. One event can hide a subtree. `permission`, `errors` and
  `timeouts` count subsets of these events. See `gaps` for reasons.
- `historical_pass` holds cumulative entries, files, logical and allocated
  bytes and skipped events since `started_at`. These figures may be stale.
  `exhausted` means no work remains in this pass, even if some reads failed.
  The next funded turn for that root starts new totals. At exhaustion,
  `compared` indicates a prior digest was available. When true,
  `changed_since_previous_pass` reports a difference in the sequence of
  metadata observations. Changes in order, page sizes or gaps can also
  cause differences. Matching digests cannot prove freshness. If the
  first page fails, retries keep the last pass digest for comparison.

The starting root rotates. Only roots that can get an entry attempt
share the remaining time. With `--entries 1`, the first root gets the
whole time budget. A throttled turn gets at least twice the delay if
the slice has that much time left. Later roots wait for another call
if the remaining time cannot cover one delay.

Each page stops at the root's remaining entry share or 32 subdirectories.
Visit children before continuing the parent.
A root gets at most 512 pages or its share plus one, whichever is smaller.
Opening a page also checks the root and up to 63 descendant components.
These checks and name-only reads are separate from the entry allowance.
A restart finds hashed components in pinned parents and verifies opened
inodes and mounts. Continuing a page skips names in that directory and
checks their order and the directory timestamps. It never stats a prefix
of previously measured files.

A changed root identity clears its pass. If the final root check times
out, the sweep discards the slice and keeps the prior position for retry.
The timeout counts toward this call's `skipped` and `timeouts`. The
root's `historical_pass` stays unchanged.
When a directory changes during a page read, discard file sizes and the
remaining tail. Count observed lookup failures and recheck each queued
child. After visiting the last child of an exhausted directory, check
the parent's timestamps again. A mismatch adds a `changed` gap. A failed
check also leaves coverage incomplete. These checks cannot provide an
atomic snapshot. F excludes all multiply linked files. It counts
each file inode once per root per pass, so a move or inode reuse can
undercount. The next pass remeasures files even if directory times match.

The per-page deadline defaults to 2s, maximum 60s. A short turn can cut
it further. Optional positive `--throttle` up to 1s delays each new entry
lookup. Leave enough time in both `--budget` and `--dir-timeout` for
the delay and the lookup. A timeout discards the page. Other directories
can proceed.
Eight blocked traversal workers cause a `workers_busy` gap. One extra
slot is available only for final root checks. If the check succeeds,
the checkpoint retains progress past the stalled directories. Resume
in a new process to reach pending siblings.

Each directory stops at two million entries. Each root gets four million
extra name reads per call to locate ancestors and check page positions.
When that allowance runs out, resume with the next token. The checkpoint
holds up to 524,288 inode ranges divided evenly among roots. Each new
file reserves one slot until adjacent numbers merge at slice end. A
`limit` gap means the walker skipped a directory tail, an overlong
lookup or a file it could no longer track. Narrow the scope and restart.

Input, traversal and output each get a separate `--budget`. Bounded
checkpoint conversion adds CPU time outside traversal. Exit 0 for a
report including local gaps. Global expiry or I/O timeout exits 1.
A scan that exhausts the global budget can still emit partial results.
Never reuse partial JSON. The CLI writes no checkpoint file and grants
no authority to contact owners, remove files or close incidents.

## Increment G

A `watch` sample can print a `RAPID LOSS` block per monitored device.
In JSON, consume each member of the optional `rapid_loss_alerts` array
on the existing watch line. No new tier, transition, exit code,
notification or request follows.

A sample append error leaves `recorded` false and includes the reason.
Watch can return the crossing alerts on that line only if it reads back
the exact complete record with its alert IDs under the lock. Watch skips
pruning on failure. An absent, ambiguous or unreadable write returns
no alerts. If no sample landed, any watcher can report the next qualifying
crossing. A claim cannot confirm a durable flush or successful output.

Optional `rapid_loss_gaps`
on any recorded line lists missing baselines and sampling failures.
Read each line independently. An omitted array means that sample has
no entries for that field.
A failed filesystem reading appears even on the first sample or after
a stale baseline.
When an alert fires, the text summary shows the device number beside
each readable disk key. Watch redacts each key separately so the device
number and sampling gaps stay visible. Status never walks scopes or
replays the alert.

| Field | Meaning |
|---|---|
| `alert_id` | Random 128-bit ID for this device crossing, written as 32 lowercase hexadecimal digits |
| `device`, `start`, `end`, `lost_bytes` | Device number, peak and current sample times, positive fall in available bytes |
| `host_swap_used_delta_bytes` | Signed change in host swap use, null if either reading is missing |
| `directory_changes` | Complete pairs with one-based `scope`, policy `kind` and signed `allocated_delta_bytes` |
| `estimated_scope`, `unattributed_bytes` | Optional largest positive scope and remaining loss after its capped estimate |
| `matching_agent_identities` | Count of sampled agents with matching PID, start time, executable hash and harness at both ends |
| `gaps`, `interpretation`, `advice` | Missing evidence, limits on inference and operator checks |

For host swap and each paired scope, `interpretation` describes a temporary
rise if an intermediate reading exceeded baseline and the final reading
returned to baseline or below. Growth persisted through the alert if every
reading after baseline stayed above it. Both conclusions require at least
one intermediate reading and a complete, comparable series. Otherwise
persistence is unknown. Neither conclusion predicts future use.

The alert lists each intermediate walk failure once per scope number,
kind and reason in `gaps`, even if the scope disappeared before the alert.
Eight positions, eight kinds and four reasons allow at most 256 walk failures.
The alert reports missing intermediate swap readings once. It flags scopes
that disappear or appear only between endpoints. Watch compares successive
kinds and checks identity and device across successive complete readings,
even for scopes absent at both endpoints. Each reason appears once per
scope number. For the first kind change at each position, the alert names
the old and new kinds.
Together these gaps add at most 41 entries, regardless of sample count.
Matching complete endpoints still supply the signed change and estimate.

Each optional `[[monitor.loss]]` requires a `path` (absolute or starting
with `~/`, no parent traversal) and a `kind` of `directory`, `cache`, `build`,
`emulator`, `project`, `agent`, `temp` or `worktree`. Supply at most eight.
Watch starts eligible walks concurrently after host collection and returns
the results in policy order before waiting for the health probe.
The probe has its own timeout. All scopes share 2,048 entries and at most
250 ms of remaining sample time. The walker stops at depth 16 and reads
no file contents. Scope gaps identify why a measurement is missing.

- `budget_exhausted` skips this sample. Watch retries on the next sample.
- `timeout` means the walk timed out. Retry this scope after the worker returns.
- `disabled_after_timeout` is readable in legacy records.
- `incomplete` means the walk could not establish a complete total.

If directory sampling uses up the host budget, watch reports a sample
overrun. A walk can time out at 250 ms while the host still has time.
In that case watch reports only the scope timeout. Each recovered slot
appears once in `rapid_loss_recovered_scopes` at the next host output,
including recovery during an intermediate pass.

Alert gaps distinguish baseline and current scope failures. When a scope
changes kind, the alert names both kinds and reports any baseline failure
under the original kind. If the operator removes a scope, the alert keeps
its baseline failure even when the new list is empty. Neither case
contributes an allocation estimate.
Scope settings show only position and kind. The hourly growth series and
manual sweep checkpoints stay separate.

## Increment H

History v1 records `temp` and `worktree` as `directory`. The timeline,
live changes and current alert gaps retain the configured kind. Earlier
failures use the label stored in history. A different classification
or a change in state subtree exclusion breaks the allocation comparison.
If the stamps differ and history calls the scope `directory`, show
that baseline label alongside the current `temp` or `worktree` label.

`watch --timeline [--task-file ABSOLUTE]` adds timeline health to
watch output. Read private task declarations as described in the README.
`timeline [--incident ID] [--json]` reads existing frames without creating
state. Take the ID from `alert_id=` on the text alert or
`rapid_loss_alerts[].alert_id` in JSON. Both commands accept `--state-dir`.
One two-second deadline covers state lookup, snapshot validation,
incident selection and output. Query errors, including a closed stdout
pipe, return 1. Diagnostics are generic and stop at the deadline.

Malformed timeline arguments return 2 without echoing paths or IDs.
This applies to both single and double dashes, even when another flag
consumes the task file argument as its value.

Scope workers retry after return. Only old history can say
`disabled_after_timeout`. A timeout affects one slot.

`timeline-task` emits a declaration array to stdout. Each object has
`trigger`, `task`, `session`, `actor`, `project`, `pid`, `start_us` and
optionally `root` with its own PID and start. Read only the five
allowlisted IDs from the command's own environment. Declarations confer
no authority. Require exact lowercase ASCII field names, including in
`root`. Refuse duplicates after decoding escapes. A declared root must
be a distinct ancestor of the worker. If several declarations share
the same `pid` and `start_us`, watch reports `ambiguous` and gives
that process no file links. This holds even if only one descriptor
check succeeds. If distinct declared processes hold the same file
open for writing, watch reports `ambiguous`. The change has no
`task_link` and its `writer_evidence` is `unknown`. The incident
reference omits `task` and reports `process_to_file` as `unknown`.
Watch checks the task file's owner, mode 0600 and single link before
and after reading. A failed check gives `task_unavailable`.

Frame `at` anchors host comparisons. Each file ID appears at most once
in the frame's changes. If a file grows while moving between comparable
scopes, watch reports the difference and checks writable access at the
destination. Overlapping walks share the latest measured baseline for
each file. If the latest readings tie in time but differ in bytes,
watch reports `partial`, skips that file's change and waits for a
fresh baseline. A sighting in a recovering scope prevents a disappearance
claim even when that scope lacks a baseline. A hard link can rule out
disappearance or creation without contributing an allocation reading.
On timeout, only device and inode pairs seen before the deadline can
supply that evidence. Late results cannot supply a new baseline.
Change `observed_at` records the start of the file metadata
check, or pass completion for disappearance.
Task `descriptor_at` records when the descriptor read attempt ended.
Watch checks the boot ID and lineage on both sides of the read and
keeps verified tasks even if the descriptor buffer fills or a vnode
lookup fails. A missing or changed boot ID leaves the task unverified
(`identity_unverified`).
If any declaration fails identity checks or any descriptor scan is
incomplete (`descriptor_gap`), the entire frame has unknown writers.
This includes a vnode lookup that fails after watch finds a match.
Queries omit the links in both frames and incident references, even
for earlier recordings with either gap.
A task that started after the file observation gets no link. Watch reports
`timing_unverified` for a match that fails this check.

Watch includes `timeline.status`, a change count and optional gaps.
Each host frame keeps at most 64 readable devices after combining
aliases. `volumes_capped` means watch omitted devices. It keeps the
devices for the first 64 alerts, then fills remaining slots in target
order. `alerts_capped` means additional IDs appear only in the rapid
loss output and history. Watch includes each applicable marker in
`timeline.gaps` and the recorded frame. A frame over 32 KiB gives `frame_limit` and
stores no IDs for that sample.
`timeline.recovered_scopes` lists each resumed slot once at the next
host sample. A worktree with only protected entries excluded can
recover here while its ordinary rapid loss scope stays incomplete.
Watch excludes state and its `timeline` and `samples` directories even
through bind mounts. It checks their identities before and after each
walk and discards the result on replacement. Missing state or boot identity,
including a stale boot ID on a file-only pass, gives `identity_unavailable`.
An outstanding recorder gives `blocked`. After either skip the next
recorded frame carries `sample_gap` and starts a new file baseline
without changes. Reads and appends reject changes on such a frame,
reused incident IDs and crossings at or below 2 GiB. They also reject
a slot whose changed files together claim more `after_bytes` than its
`allocated_bytes`.
When both endpoints identify the same boot, device and volume, reads
and appends reject a `lost_bytes` value that differs from the drop in
`available_bytes`. A missing baseline leaves the incident partial.
Timeline failures leave the history append result intact. Host samples
carry the retained G claims.

Linux checks mount IDs for the lock,
database and journal against their parent directories. A file mount
crossing or missing mount ID stops the operation. The timeline directory
can use another filesystem. A same-device bind there fails the check.

A file-only observation can record intermediate changes, task arrivals
and exits, and changes in coverage. Query returns
`confidence`, `frames`, `incidents` and `truncated`. Frame task references
start at one. Each incident includes up to 64 references for the same
device in frames after the baseline through the crossing. Reference
`at` uses the file observation time. `evidence_capped` covers both the
64-change frame limit and the incident limit. A later boot or volume
break invalidates the references even after truncation. The default
view sets `truncated` only when it omits frames beyond 100 or incidents
beyond 16.

Use the first host reading no more than one minute after each horizon.
Check host intervals starting at the loss baseline. File-only frames
do not count as host readings. A gap over two minutes through the
crossing invalidates file references and marks all allocation readings
partial. Available space uses the crossing as its baseline. After the
crossing a different boot, volume key, capacity or gap over two minutes
leaves recovery unknown. A missing scope endpoint or any scope gap
through the reading sets `partial` to true. Check for added, missing
and changed slots, including aliases, even on file-only frames.
The query detects slot changes and `protected_excluded` even when
the frame omits the summary marker.
On measured scopes, `id` checks continuity within a slot,
including the mount. The optional `root_id` identifies the physical
directory across slots. Both are opaque. Use the first comparable
slot for each directory, even across Linux bind mounts.
Never infer pressure closure.
