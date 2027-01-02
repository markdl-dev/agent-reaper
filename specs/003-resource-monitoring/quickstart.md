# Quickstart: Validating Host Resource and Growth Monitoring (F03)

Every scenario uses disposable, task-owned fixtures:

- a temporary state directory (`--state-dir`, mode 0700);
- a temporary policy file;
- temporary fixture directories;
- fixture processes started by the tests;
- a local HTTP fixture bound to `127.0.0.1` on an ephemeral port.

Nothing touches real host workloads, real harness settings or real backups. The only live-host
step is a read-only `status` render.

## Prerequisites

Go per `go.mod`, with `GOTOOLCHAIN=local`. macOS for the full set; Linux for the partial set.

```sh
go build -o /tmp/agent-reaper-f03 ./cmd/agent-reaper   # tests build their own copy in t.TempDir()
```

## Validation scenarios

| Scenario | Proof | Increment | Spec |
| --- | --- | --- | --- |
| Host metric parsers (vm_stat, iostat, zprint, swapusage, loadavg, /proc files) | `internal/monitor` golden-input unit tests | A (zprint: B) | FR-005…FR-011 |
| Missing or failed source ⇒ `unavailable` / `unknown`, never `ok` | `internal/monitor` fault-injected collector tests | A | SC-004, FR-011 |
| Hysteresis, recovery by rule type, critical→warning step-down | `internal/alert` table tests | A | FR-020, SC-005 |
| Suppression within cooldown; a rise never suppressed; availability events | `internal/alert` table tests | A | FR-021, FR-022, SC-005 |
| Stale state (other boot, too old) ignored | `internal/alert` tests | A | FR-023 |
| Append-only segments, crash-tail rollover, in-progress tail, damaged-line skip | `internal/history` tests | A | FR-024, FR-027 |
| Pruning: only expired or over-cap segments matching the name pattern; never 48 h-young, newest or growth segments; symlink swap rejected | `internal/history` tests | A | FR-026, FR-028 |
| Fill rate and time-to-full from a recorded series (±5%) | `internal/monitor` derived tests | A | SC-007 |
| `status` writes nothing, takes no lock, signals nothing | e2e `TestStatusReadOnly` (tree snapshot before/after) | A | SC-002 |
| `watch --count 3` records 3; interrupt leaves no partial record or child | e2e `TestWatchRecordsAndInterrupt` | A | SC-010 |
| Lock held ⇒ "not recorded", exit 0 | e2e `TestWatchLockBusy` | A | US2-8 |
| No network with default policy | e2e `TestNoNetworkByDefault` + lint guard | A | SC-003 |
| Planted secrets absent from output and history | e2e `TestMonitorRedaction` (A); redaction in `TestAgentViewFlags` (B); `TestGrowthRedaction` and the `TestProbeFixture` body check (C) | A, B, C | SC-008 |
| No desktop or OS notification (H25) | lint notification guard + e2e `TestNoDesktopNotification` | A | FR-003 |
| History refuses hard-linked segments; neighbours (audit, plans, lock, outside sentinel) survive pruning | `internal/history` tests | A | FR-026, FR-028 |
| Real host render within 5 s | e2e `TestStatusLiveRender` (read-only), plus aggregate live run | A | SC-001 |
| Agent view and runaway flags; suggestions only for F02 candidates; protected get harness-controls text | e2e `TestAgentViewFlags` with fixture processes | B | SC-009 |
| Persistent high CPU from recorded history; gap breaks the streak | `internal/monitor` tests | B | FR-015 |
| Kernel-zone label and no restart advice | `internal/monitor` + `internal/report` tests | B | FR-009 |
| Growth delta ±1%; symlink, other-filesystem, denied, timeout | `internal/monitor` walker tests + e2e `TestGrowthFixture` | C | SC-006 |
| Growth walks never delay the sampling cadence | e2e `TestWatchGrowthConcurrent` | C | FR-032 |
| Probe ok, error status, timeout, refused, redirect | e2e `TestProbeFixture` | C | US5 |
| Probe address validation (non-loopback, no port, credentials, query, path) | `internal/policy` tests | C | SC-003 |
| `[monitor]` changes leave the policy fingerprint unchanged | `internal/policy` test | A | FR-043 |

## Commands

```sh
gofmt -l . && go vet ./... && staticcheck ./... && GOOS=linux staticcheck ./...
go test -race -count=1 ./...
GOOS=darwin GOARCH=arm64 go build ./... && GOOS=darwin GOARCH=amd64 go build ./... && GOOS=linux GOARCH=amd64 go build ./...
```

## Live host check (aggregate acceptance; read-only)

```sh
/tmp/agent-reaper-f03 status --state-dir "$(mktemp -d)" --policy <file with only version = 1>
```

Expected:

- exit 0 within 5 s;
- every metric that `doctor` reports available has a value;
- the temporary state directory is still empty afterwards;
- no process is signalled.

`watch` is run on the host only with a temporary `--state-dir` and `--count 2`.

### Awake monitoring (#49)

Run `go test ./internal/monitor ./internal/report -run 'AwakeWatch|HeavyBeyondTop|UnknownEvidence|ActivityOutput'`.
Fixtures advance wall time independently of awake counters, replace process identities,
hold load above capacity and check both live formats and the history projection.
