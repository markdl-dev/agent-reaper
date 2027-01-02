# Simulate capacity reservations

F13 · [#48](https://github.com/markdl-dev/agent-reaper/issues/48) · 006-capacity-reservations · 2027-01-02

## User scenarios and acceptance

1. **P1 (US1)** An operator compares concurrent builds. With 12 GiB free,
   a 4 GiB floor and no pressure, exactly one of two simultaneous 5 GiB
   requests qualifies. Reversing arrival order reverses the winner.
2. **P1 (US2)** An operator traces a queue. A smaller request cannot jump
   ahead. Cancellation or timeout lets the next request compete. A crashed
   holder's stale lease expires. A running build keeps its charge exactly
   once until a matching finish, even if its session disappears.
3. **P1 (US3)** An operator tests uncertainty. Unknown health or capacity
   defers heavy work. No outcome authorizes cleanup or controls a worker.

## Requirements and success criteria

- FR1: Check and charge against one shared budget before evaluating the
  next session. Preserve the floor and one minute of projected disk loss.
- FR2: Show arrival order, wait reasons, deadlines, expiry and cancellation.
  Ignore late events and mismatched process identities, including reused PIDs.
- FR3: Defer on memory pressure, swap growth, high CPU or unhealthy protected
  services. Test each signal independently, including unknown values.
  Any future opt-in enforcement must defer on unknown capacity too.
- FR4: Replay only synthetic sessions. Produce repeatable reports with no
  host sampling, durable reservations, scheduling, termination or cleanup.
  Reject malformed scenarios without echoing private input.

Assumptions: all jobs are heavy. One replay represents one host with a
fixed starting snapshot. Separate invocations do not coordinate. Success
means the three scenarios pass with disposable fixtures and no state writes.
