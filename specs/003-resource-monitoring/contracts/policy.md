# Policy File Contract: `[monitor]` section (F03)

This extends the F01 and F02 policy contracts. The file still starts with `version = 1`. Parsing
is strict: unknown keys, wrong types and out-of-range values are errors, with exit code 4. Every
key is optional; the defaults are shown below.

`[monitor]` is not part of the F02 policy fingerprint. Changing it never invalidates a cleanup
plan.

```toml
[monitor]
interval        = "60s"   # watch default; 10s..1h
sample_budget   = "10s"   # 2s..60s (host + agent sample; excludes growth and probe)
retention       = "336h"  # 48h..2160h (2..90 days)
history_cap_mib = 64      # 1..1024 (sample series only)
rate_window     = "1h"    # 5m..24h
clear_samples   = 2       # 1..10
recovery_margin = 0.10    # 0.0..0.5 (fraction of the threshold)
cooldown        = "1h"    # 0s..24h
top             = 5       # 1..50              (increment B)
fd_cap          = 100     # 0..1000            (increment B)
persistence     = "15m"   # 1m..24h
max_gap         = "5m"    # 10s..1h, <= persistence
growth_interval = "6h"    # 1h..168h; with growth targets, retention >= 2 x growth_interval (increment C)
growth_timeout  = "60s"   # 1s..15m            (increment C)
growers         = 3       # 1..20              (increment C)

[monitor.thresholds]
load_per_cpu_warning      = 2.0    # 0.1..64; warning < critical
load_per_cpu_critical     = 4.0
memory_available_warning  = 0.10   # 0..1; warning > critical
memory_available_critical = 0.05
memory_compressed_share   = 0.50   # 0..1 (compound critical component)
swap_used_share           = 0.50   # 0..4 (share of physical memory)
wired_share_warning       = 0.50   # 0..1
fs_free_warning           = 0.15   # 0..1; warning > critical
fs_free_critical          = 0.05
time_to_full_warning      = "24h"  # 1m..720h; warning > critical
time_to_full_critical     = "6h"
open_files_warning        = 0.80   # 0..1; warning < critical
open_files_critical       = 0.95
# kernel_zone_count_warning      = 4000000   # optional, 1..2^53   (increment B)
# kernel_zone_rate_warning       = 20000     # optional, 1..2^53 per hour (increment B)

[[monitor.filesystem]]                 # extra monitored filesystems; home is always included
path = "/Volumes/Work"                 # absolute or "~/..."
# free_bytes_warning  = 64424509440    # optional absolute thresholds, 1 MiB..2^53 bytes; critical < warning
# free_bytes_critical = 21474836480    # raise subject fs.free:<key> when free bytes fall below them
# fill_rate_warning   = 10737418240    # optional, bytes per hour, 1 MiB..2^53; adds subject fs.rate:<key>

[[monitor.growth]]                     # no default targets (increment C)
label = "caches"                       # unique, [A-Za-z0-9._-]{1,64}
path = "~/Library/Caches"              # absolute or "~/..."; no ".." components
# pattern = "*"                        # optional single-component pattern; "*" is the only wildcard
# alert_gib = 5                        # 0.001..102400 (alert size = alert_gib × 2^30 bytes)

[monitor.openclaw]                     # absent by default ⇒ no network (increment C)
health_url = "http://127.0.0.1:9000/healthz"   # http, loopback literal or localhost, explicit port, /healthz or /readyz only
timeout = "2s"                         # 100ms..10s
```

The example values under `[[monitor.filesystem]]`, `[[monitor.growth]]` and `[monitor.openclaw]`
illustrate the syntax only. None of them is a default.

## Rules

- Defaults hold no host-specific values (CC-9). Absolute thresholds exist only when configured.
- Keys belonging to an increment that has not merged are unknown keys until that increment lands,
  so a policy file that uses them fails closed.
- Paths:
  - `~/` expands to the invoking user's home directory; no other expansion happens;
  - paths are cleaned;
  - a path containing `..` after cleaning is rejected.
- For home and each extra filesystem, the collector follows symbolic links
  to directories and regular files. It reads capacity and device number
  through one descriptor without listing directories or reading file contents.
  Special files and failed lookups leave the reading unavailable.
- A probe address that fails validation is rejected with a message that prints the scheme, host,
  port and path only, never userinfo.
- Effective non-default `[monitor]` settings are listed in `status` output (FR-043).

## Optional rapid loss measurements

[`[[monitor.loss]]`](../../005-disk-requests/contracts/cli.md#increment-g)
selects small directories to measure during watch samples. The default
list is empty. Growth schedules and free-space thresholds are independent.
