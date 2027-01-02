# Capacity simulation

After launch, use synthetic numbers only. No policy or state flag is needed.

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
