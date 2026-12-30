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
inline flag value. This includes a missing command, malformed `serve`
flags (`--listen` and `--allow-host`) and a `--sample` interval too short
for the policy. This keeps private paths out of diagnostics even
when malformed flags obscure the command. Valid commands can still use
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
