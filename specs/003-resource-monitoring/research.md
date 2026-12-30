# Research: Host Resource and Growth Monitoring (F03)

Date: 2026-11-29. All host probes for this research were read-only and run on the development
host: sysctl reads and the read-only helpers `vm_stat`, `zprint` and `iostat`.

## R1 — macOS host metric sources (pure Go, no cgo, no root)

**Decision**:

- Read these with `unix.SysctlRaw` or `unix.SysctlUint64`:
  - `vm.loadavg` (`struct loadavg`: three fixed-point values and `fscale`);
  - `hw.ncpu`, `hw.memsize`, `hw.pagesize`;
  - `vm.swapusage` (`struct xsw_usage`: total, avail, used);
  - `kern.memorystatus_vm_pressure_level` (1 = normal, 2 = warning, 4 = critical);
  - `kern.num_files` and `kern.maxfiles`;
  - `kern.boottime` (`struct timeval`, the boot identity);
  - `vm.compressor_bytes_used`.
- Read page counts from the trusted helper `/usr/bin/vm_stat`: free, inactive, speculative, wired
  down, occupied by compressor, and the cumulative "Swapouts". The page size comes from the
  header line, which is cross-checked against `hw.pagesize`.

**Rationale**: Wired, inactive and speculative page counts are not exposed through sysctl. The
Mach `host_statistics64` call needs cgo, so `vm_stat` is the only pure-Go route. Every other
value is a sysctl, which is cheaper and parses deterministically. The development host confirms
all of these are readable without root:

```text
kern.memorystatus_vm_pressure_level: 1
vm.compressor_bytes_used: 5218229888
vm_stat: "Pages wired down: 149756."
```

**Alternatives considered**:

- Parsing `top -l 1`: slow, and its text format is unstable.
- `memory_pressure`: it runs an active pressure test, which is not purely read-only.
- cgo `libproc` or Mach calls: rejected by D-1.

## R2 — Host CPU use

**Decision**:

- **macOS**: run `/usr/sbin/iostat -n 0 -c 2 -w 1` as a trusted helper and use the second report
  line's `us`, `sy` and `id`. CPU use = (us + sy) / (us + sy + id). The helper costs about one
  second, which runs alongside the other collectors.
- **Linux**: read `/proc/stat` twice, one second apart. CPU use = the fraction of non-idle jiffies
  (idle + iowait count as idle).

**Rationale**: Host-wide CPU without cgo needs either a helper or a sum over processes. A sum over
per-process CPU deltas misses kernel time and processes that exit mid-window. `iostat` reports
the kernel's own host counters.

**Alternatives considered**:

- Summing F01 sampler deltas: undercounts.
- `top -l 2`: slower, with a heavier format.

## R3 — Kernel-zone counter (U22, H26)

**Decision**: Run `/usr/bin/zprint kalloc.1024` as a trusted helper. Parse the rows named
`data.kalloc.1024` and `data_shared.kalloc.1024`, take the "cur inuse" column (7th field) of
each, and report the larger. If neither row exists, the metric is `unavailable` with "zone not
present". Every output carries the label: unverified upstream hypothesis (nested-shebang
launches were reported upstream to grow this zone); not a diagnosis.

**Rationale**: Without root, zprint prints sizes as `0K` but still prints element counts. This
was confirmed on the development host (`data.kalloc.1024 … 360214`). Upstream used the same
column.

**Alternatives considered**: No pure-Go zone API exists. Using the size columns would need root.

## R4 — Filesystems and open files

**Decision**:

- `unix.Statfs` on each monitored path:
  - multiply `Blocks`, `Bfree` and `Bavail` by `Frsize` on Linux or `Bsize` on macOS
    to obtain total, free and available bytes respectively,
  - free share = available / total;
  - the key is fsid plus mount-on name;
  - the default path is the invoking user's home.
- Open files: `kern.num_files` and `kern.maxfiles` on darwin; `/proc/sys/fs/file-nr` on Linux.

**Rationale**: `Statfs` is a direct syscall. Using `Bavail`, the space available to the user, is
what matters for agents. The home default avoids host-specific paths (CC-9).

## R5 — Linux sources

**Decision**:

- `/proc/loadavg`, `/proc/stat` (R2) and `/proc/meminfo` (`MemTotal`, `MemAvailable`, `SwapTotal`,
  `SwapFree`).
- Swap-out count from `/proc/vmstat` `pswpout`.
- `/proc/sys/fs/file-nr`, `/proc/sys/kernel/random/boot_id`, and `statfs`.
- Kernel pressure level, compressor, wired and kernel zone are `not applicable`.

**Rationale**: These are cheap, stable kernel interfaces. Pressure-stall information exists, but
its semantics differ from macOS pressure levels; it is left out to keep the meaning identical
across platforms.

## R6 — Trusted helper runner for monitoring

**Decision**:

- Add `vm_stat`, `zprint` and `iostat` to the existing trusted-helper allowlist in
  `internal/proc/helper_darwin.go`.
- Add an exported, bounded variant: `RunTrustedHelper(ctx, name, timeout, maxOutput, args...)`.
  - It uses a fixed absolute path, never PATH, with `LC_ALL=C`.
  - It applies a per-call timeout.
  - It caps output, failing with `output too large` when exceeded.
  - On timeout, `exec.CommandContext` kills only that helper child. FR-001 and FR-002 allow
    this.
- No helper performs name resolution: `vm_stat`, `zprint` and `iostat` never do.

**Rationale**: This reuses the audited runner and the `test/lint` exec allowlist, which already
permits os/exec only in `helper_darwin.go`. Nothing new needs to be allowed.

## R7 — Alert engine (FR-017…FR-023)

**Decision**: Use a pure package, `internal/alert`, with a single entry point:

`Evaluate(rules, prev State, obs []Observation, now, recorded bool) (State, []Event)`.

- Each Observation carries a subject key, a kind (numeric, categorical or compound), a value or
  unavailability, and the rule.
- Hysteresis follows the rule direction (FR-020).
- A move to a worse tier is suppressed when an unsuppressed event within the cooldown already
  reported the same or a higher tier.
- A move to a better tier inherits the suppression of the event that entered the tier being left
  (`entry_suppressed`), so entries and recoveries stay paired (FR-022).
- Availability events are suppressed per kind (unreadable or readable) within the cooldown
  (FR-021).
- A critical subject that recovers moves to warning unless it also meets the warning recovery
  condition (FR-020).
- Stale state is detected before evaluation (FR-023): another boot, or an age greater than
  max(max_gap, 2 × the recorded interval). Stale state becomes empty.
- Subjects absent from `obs` are dropped from the new state.
- No I/O happens in this package.

**Rationale**: Table-driven tests can prove SC-005 exhaustively. `status` and `watch` share
exactly one evaluator; only `watch` persists its result.

**Alternatives considered**: Per-metric state machines spread across collectors were rejected as
harder to verify and likely to drift.

## R8 — History store (FR-024…FR-030, D-16)

**Decision**: Use a package `internal/history` under `<state>/samples/`, with two series:

- `s-YYYYMMDD-NNNN.jsonl`: sample records.
- `g-YYYYMMDD-NNNN.jsonl`: growth measurements.

Each segment holds records from a single UTC day. It rolls over when the day changes, when it
passes 4 MiB, or when its tail is not newline-terminated (crash guard).

Opening and writing:

- The history directory is opened with `O_DIRECTORY|O_NOFOLLOW` relative to the validated state
  directory. It must be owned by the user and mode 0700.
- Segment files are opened with `openat(dirfd, name, O_WRONLY|O_APPEND|O_CREAT|O_NOFOLLOW|O_CLOEXEC, 0600)`
  and checked with `fstat`: regular file, owner, mode 0600, link count 1.
- Each record is one `write(2)` of a complete line no larger than 1 MiB, followed by `fsync`.
  Full flush is not required: losing the last record in a crash is harmless.
- Readers accept only newline-terminated lines that parse.
- `status` reads without the lock. An incomplete final line in the newest segment counts as "in
  progress"; anywhere else it counts as damaged.

Pruning, which only `watch` does, under the lock:

- The directory is listed via its fd.
- Only names matching `^[sg]-\d{8}-\d{4}\.jsonl$` are considered.
- A sample segment expires when the end of its UTC day plus retention is in the past. Growth
  segments follow the same rule.
- The size cap applies to sample segments only. It deletes the oldest first and never touches
  the newest segment or any segment whose UTC day ended less than 48 h ago.
- Deletion is `unlinkat(dirfd, name, 0)` after `fstatat(dirfd, name, AT_SYMLINK_NOFOLLOW)`
  confirms a regular file with link count 1.

**Rationale**:

- Appending with `O_APPEND` and a single write needs no rename, rewrite or truncation (FR-002).
- Per-day segments let expiry be decided from the file name, without reading.
- Opening relative to the directory fd defeats symlink swaps.
- The separate growth series keeps baselines out of reach of the size cap.

**Alternatives considered**:

- One rolling file with rewrite: needs rename or truncation.
- SQLite: rejected by D-16.

## R9 — Recording protocol and the lock (FR-030)

**Decision**: `watch` records each sample as follows:

1. Collect and evaluate the provisional display, outside the lock.
2. Call `state.Dir.Lock()`, which is non-blocking. On `ErrBusy`, mark the sample "not recorded"
   and continue.
3. Under the lock:
   - open history with its checks;
   - read the latest valid sample record (newest segment first, scanning back from the tail);
   - re-evaluate with that state;
   - append the sample record and any growth records;
   - prune;
   - release.

The work under the lock is bounded: a tail read of at most 1 MiB, one append, and at most 64
unlinks per call. `status` never takes the lock.

**Rationale**: Transitions computed from the state re-read under the lock cannot double-count,
even with concurrent `watch` runs. The short hold keeps collisions with F02 `plan`/`apply` rare.

## R10 — Growth walker (FR-031, FR-032)

**Decision**:

- Walk with `openat`/`fstatat` using `AT_SYMLINK_NOFOLLOW`, via `unix.Openat(…, O_DIRECTORY|O_NOFOLLOW)`
  and `unix.Getdents` (or `os.File.ReadDir` on the fd).
- Skip entries whose `Dev` differs from the root's.
- Size = Σ `Blocks × 512`. Files with `Nlink > 1` are deduplicated by (dev, ino).
- No file is opened for reading content.
- The target root must be a directory, checked with `Lstat`: a symbolic link gives `error`, a
  missing root gives `absent`, and `EACCES` on the root gives `denied`.
- Unreadable subdirectories below the root are counted as `partial`, which makes the whole
  measurement `denied`, so a partial count is never reported as a size. Entries that vanish
  mid-walk are skipped.
- The walk checks a context deadline per directory; exceeding it gives `timeout`.
- A pattern matches a single path component in which `*` matches any run of characters. No other
  wildcard is supported, and `?`, `[` and `\` are rejected at policy load.
- One goroutine in `watch` measures due targets one at a time, oldest first. Results go to a
  channel that the recording step drains.

**Rationale**: This matches upstream `du -skx` semantics (allocated size, one filesystem, no
symlinks) and stays race-safe under concurrent changes.

## R11 — Loopback probe (FR-033…FR-036, D-19)

**Decision**:

- Validate at policy load with `net/url`:
  - scheme `http`;
  - host `127.0.0.1`, `[::1]` or `localhost`, where `localhost` is rewritten to `127.0.0.1`;
  - an explicit port from 1 to 65535;
  - path exactly `/healthz` or `/readyz`;
  - no userinfo, query or fragment.

  Errors print a credential-free form of the URL.
- Probe with an `http.Client`:
  - its `Transport` has `Proxy: nil`;
  - `DialContext` refuses any address other than `127.0.0.1` or `::1`, as defence in depth;
  - `DisableKeepAlives`;
  - `CheckRedirect` returns an error;
  - no cookie jar;
  - the timeout comes from policy.
- Read the body through a 4 KiB `io.LimitReader` and discard it.
- The result is `ok` for 2xx and `critical` otherwise. Latency is measured.
- The only network-capable file is `internal/monitor/probe.go`. Increment C amends the existing
  `test/lint` `TestNoNetworkImports` guard to allow `net` and `net/http` there only.
- Address validation in `internal/policy/monitor.go` uses `net/url` and `net/netip`, which only
  parse. The guard allows exactly those two imports in exactly that file.
- History records the outcome, status, latency and a fixed reason category. It never records the
  address or free-form error text (FR-036).

**Rationale**: This follows D-19 and §4 (OpenClaw's unauthenticated loopback health endpoints)
with defence in depth against configuration mistakes.

## R12 — Agent-process view (FR-012…FR-016)

**Decision**: Reuse the F01 collector and `classify.Classify` on one snapshot, with the policy
sampling window, plus a second classification with `Options{IgnoreActivity: true}` for
runaway-candidate status. That is the same pair of passes as F02 `plan/runaway.go`, but on one
sample.

- Per-harness totals come from the classified items.
- Open files: `proc.OpenFiles` (trusted `lsof` batch on darwin, `/proc/<pid>/fd` on Linux) for at
  most `fd_cap` agent processes, largest RSS first.
- Persistent high CPU uses recorded agent entries (FR-015).
- Suggestions follow FR-016, with the `runaways` mode read from the policy.

**Rationale**: This avoids a second rule set (Principle X) and keeps F02's candidate meaning.

## R13 — Policy section and fingerprint (FR-043)

**Decision**:

- Add a `[monitor]` section, with sub-tables `thresholds`, `filesystem` (array), `growth` (array)
  and `openclaw`, to the strict loader in `internal/policy`. It has its own struct and bounds
  (`contracts/policy.md`).
- `Policy.Fingerprint()` keeps hashing its explicit field list, which does not include
  `Monitor`. A regression test asserts that changing any monitor key leaves the fingerprint
  unchanged.
- The stale sentence in `specs/002-process-cleanup/contracts/policy.md` ("Any change to any
  setting changes the policy fingerprint") is corrected to "any change to a cleanup, protection,
  sampling or override setting", noting that `[monitor]` is excluded.

## R14 — Proving read-only, no network and no signals (SC-002, SC-003)

**Decision**:

- **Static** (`test/lint`):
  - `net` and `net/http` imports are allowed only in `internal/monitor/probe.go`;
  - `os.Remove*` and `unix.Unlinkat` in monitor, alert and history are allowed only in
    `internal/history/prune.go`;
  - the existing kill and exec allowlists stay unchanged.
- **Dynamic** (e2e on the built binary):
  - before/after tree snapshots (path, mode, size, mtime) of the state directory and a sentinel
    home tree for `status`, `doctor` and `watch`;
  - fixture processes with signal logs stay alive and log nothing;
  - with default policy, the test asserts that no listening fixture received a connection;
  - on darwin, `lsof -p <pid> -i` of the running `watch` shows no socket while no probe is
    configured.

**Rationale**: This matches the F01/F02 proof style required by Principle I ("proven by tests,
not by naming").
