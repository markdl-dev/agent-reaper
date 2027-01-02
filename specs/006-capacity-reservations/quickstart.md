# Two builds

Run from the checkout:

    go run ./cmd/agent-reaper capacity-sim <<'END'
    12288 4096 0 normal 0 35 healthy
    0 request 1 5120 60 10
    0 request 2 5120 60 10
    10 tick
    END

Only session 1 qualifies at second 0. At second 10 its lease expires
and session 2 qualifies. The charge never exceeds 5120 MiB.
