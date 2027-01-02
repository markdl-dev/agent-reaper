# Capacity simulation

Replay two competing builds without touching host workloads.

## Sub-features

Check queue order, lease expiry and deferral on unknown service health.

## How to get to it (user POV)

Pipe a [scenario](../../../../specs/006-capacity-reservations/contracts/cli.md)
into `agent-reaper capacity-sim`.

## Driving it with verify-reaper

Preconditions: launch the helper and use synthetic inputs only.

```sh
$V state before
$V cli -- capacity-sim <<'END'
12288 4096 0 normal 0 35 healthy
0 request 1 5120 60 10
0 request 2 5120 60 10
10 tick
END
$V state after
```

Expect exit 0 and identical state listings. Only session 1 qualifies at
second 0. Session 2 qualifies at second 10. Replace healthy with ? and
repeat: both requests defer and the charge stays zero.

## Gotchas

Do not pass a policy or state flag. Include all sessions in one input.
The clock stops at the last event.
