# Policy File Contract: `[cleanup]` section (F02)

Extends `specs/001-process-inventory/contracts/policy.md` (`version = 1`; strict: unknown keys,
wrong types or out-of-range values are errors with exit code 4). All keys are optional; the
defaults are shown below.

```toml
version = 1

[cleanup]
stability_window  = "30s"   # 1s..10m; stability_window/stability_samples must pass the sampling-window rule
stability_samples = 3       # 2..10
apply_window      = "5s"    # 1s..60s; apply_window/apply_samples must pass the sampling-window rule
apply_samples     = 2       # 2..5
wait              = "10s"   # graceful-stop wait bound, 1s..120s
plan_expiry       = "15m"   # 1m..24h

[cleanup.runaway]
rss_mib     = 4096          # 64..1048576
cpu_percent = 90.0          # 1..6400 (percent of one core)
open_files  = 4096          # 16..1048576

[cleanup.category.orphans]      # agent subprocesses, helpers, MCP servers
mode = "report"                 # off | report | plan | apply
escalation = false              # allow `plan --escalate` for survivors

[cleanup.category.browsers]
mode = "report"
escalation = false

[cleanup.category.dev-servers]
mode = "report"
escalation = false

[cleanup.category.runaways]
mode = "report"
escalation = false
```

The "sampling-window rule" is F01's: each sample window must be at least
`10ms × 100 / idle_cpu_percent` (1 s at the default 1%).

## Rules

- Modes are set only here. No command-line flag can raise a mode.
- The tool never changes this file.
- Any change to a cleanup, protection, sampling, classification or override setting changes the
  policy fingerprint, which invalidates every outstanding plan (`apply` refuses with exit code 5).
  Monitoring settings (`[monitor]`, F03) affect neither eligibility nor action and are not part
  of the fingerprint.
- Categories not listed default to `mode = "report"` and `escalation = false`.
- Unknown category names are an error.
