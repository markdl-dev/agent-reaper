# Design evidence

F03 monitor.Evaluate owns thresholds, alert.Evaluate owns hysteresis and suppression.
Persistence currently governs CPU. For disk requests require a continuous readable
pressure interval using the same setting. A tier's Since alone cannot prove continuity
across unreadable samples. A display key can collide or change across mounts, so it
cannot identify a destination or durable incident.

F02 plan bookkeeping covers execution. Replies and incident retention exceed its purpose.
Use the narrow I–II amendment. Preserve the append-only ledger independently of expiry.
F05 protects Git by default. F06 must separately attest worktree eligibility. F09 must
supply authenticated attribution beyond UID and F08 must support bounded authenticated
delivery. None is present on the base. No credentials, new cleaner or metrics daemon.
See issue 43 existing solutions and upstream inventory H09, H12, H15–17 and H25.

Spec Kit 1.4.5 uses the installed Markdown instructions and Bash helpers directly.
Sequential selection is local to specs/. Use the full directory selector because F05
has a different directory with the same numeric prefix on another branch.

Increment E reuses the F03 default evaluator on descriptor-based capacity
samples. F03 growth measurement discards partial results and has a separate
pattern contract. E needs explicit gaps, shared entry accounting, ranked
files and root identity checks, so it uses a separate metadata walker.
The 1.4.5 prerequisite helper persists selection outside paths-only mode.
Direct reconciliation used paths-only plus artifact inspection to avoid it.

F uses the checked-in Bash helper with `SPECIFY_FEATURE_NO_PERSIST=1` and
the full directory selector. This runs the prerequisite checks without
writing the feature pointer. DR-028 explains why the walker rechecks file
metadata on later passes. Directory timestamps miss in-place edits.

## H

G already provides a durable crossing ID. The E walker can expose device,
inode and allocated blocks without another path inventory. F03's descriptor
counts lack access mode. Darwin's proc_info exposes vnode metadata without
requesting names. A descriptor establishes opportunity only.

The macOS SQLite 3.51.0 shell returned zero for a 32 MiB hard limit
and allowed a larger allocation. Its path-based open also loses the
identity checked by Go. The cached Go driver accepts the limit but
defaults to memory accounting off. Enabling SQLITE_CONFIG_MEMSTATUS
before initialization made the oversized query fail with SQLITE_NOMEM.
Use a read-only virtual filesystem for the validated bytes and serialize
the next image in memory. See ADR 0003 for costs and interruption rules.
