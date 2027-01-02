# capacity-sim

Read whitespace-separated lines from stdin (64 KiB, 512 events). Use
unsigned decimal integers up to 1,000,000,000. First line:

    free_MiB floor_MiB loss_MiB_per_min memory swap_growth_MiB_per_min cpu_percent protected_services

CPU ranges from 0 to 100. Memory is normal or high. Services are healthy or unhealthy. Any field
may be ? (unknown). Unknowns, high memory pressure, positive swap growth,
CPU at least 90% or unhealthy services defer all requests. Otherwise the
budget is free minus floor minus one minute of loss, at least zero.

Then give events in nondecreasing seconds. Break ties in input order.
Use positive session IDs, amounts, durations and synthetic identity
numbers (UID may be zero). Use each session for one request.

    second request session MiB wait_seconds lease_seconds
    second cancel session
    second start session pid start_token uid executable_id
    second finish session pid start_token uid executable_id
    second tick

Deadlines fire before input at that second. First in, first out. A lease
starts on qualification. Cancel only waiting or held requests. To model
a crash stop sending session events and advance time with tick. A start
transfers the charge to a process until matching finish. No PID can run
twice concurrently. Ignore stale transitions. Stop at the last event.

Output: report-only header and chronological transitions with seconds,
session, reason and total charged MiB. Exit 0 even for deferral, 2 for
invalid input without a partial report, 1 on I/O failure.
