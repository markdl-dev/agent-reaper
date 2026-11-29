# Process identity and the residual race

`agent-reaper apply` signals a process only after proving it is the same process the operator
previewed. This page explains what is checked, in which order, and what cannot be closed on
macOS without private interfaces (spec FR-047).

## What identifies a process

A plan records, for every member, a snapshot of:

- process id;
- start time (microseconds);
- owner (uid);
- executable path (stored as a SHA-256 hash, never in clear text);
- kernel command name (also hashed);
- parent pid;
- process group.

Start time alone cannot detect a program replacement: macOS keeps the original start time
across `exec` (XNU `kern_fork.c`, "Keep the original start time for exec'ed proc"). The
executable path and command name catch an `exec`, and so does the watching described below.

## Order of operations at apply time

For each tree, after the plan is authorized and the apply start is durably recorded, the
following happens.

1. **Whole-tree re-qualification.** The host is observed again over the apply window.
   - Every member must still have the same identity in every sample.
   - Every member must still be an eligible orphan: idle, unprotected, and in a category that
     is in `apply` mode. A selected runaway must still exceed one threshold.
   - No new process may have joined the tree.
   - If any member fails, no member of the tree is signalled.
2. **Watch first.** Each member is registered with kqueue `EVFILT_PROC`
   (`NOTE_EXIT | NOTE_EXEC | NOTE_FORK`). The registration binds to the process object, so from
   this point an exit, an `exec` or a new child is reported even if the pid is later reused.
3. **Table re-check.** The process table is read again for new children of the tree.
4. **Per member, in this exact order:**
   1. durable intent record;
   2. final identity read;
   3. drain pending watch events;
   4. `kill(pid, SIGTERM)`.

   The member is not signalled if any of these happens:
   - it exited, including as an unreaped zombie (recorded `gone`);
   - it replaced its program (recorded `identity_mismatch`);
   - a tree member started a new process (the remaining members are recorded `raced`).
5. **One shared wait.** After the wait:
   - members that exited are recorded `done`;
   - members still running with the same identity are recorded `survived`;
   - members that changed during the wait are recorded `raced`.

   **There is never an automatic forced termination.**

Signals always go to one positive pid at a time, never to a process group or session.

## The residual window

macOS offers no exact process handle (like Linux `pidfd`) through public, pure-Go interfaces.
`proc_signal_with_audittoken` would close the gap, but it is declared private SPI and needs
cgo, which this project avoids. A window therefore remains between the last pending-event
check and the `kill(2)` call. For the wrong process to receive the signal in that window, all
of the following must happen inside it:

1. the target exits;
2. its parent reaps it;
3. the kernel reuses the same pid for a new process.

macOS allocates pids sequentially and never reuses a pid that is still in use, so this
sequence is extremely unlikely. It is documented here rather than claimed impossible.
`agent-reaper doctor` reports this as the `identity-check` capability.

## Linux

Linux could signal through a `pidfd`, but a pidfd still targets the same process after an
`exec`. Watching for `exec` needs the netlink process connector, which requires
`CAP_NET_ADMIN`. Without equivalent guarantees, `apply` refuses on Linux and `doctor` reports
why. Planning, plan views and audit work normally there.
