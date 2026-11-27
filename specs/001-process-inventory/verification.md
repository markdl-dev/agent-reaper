# F01 Verification Record

Date: 2026-11-28. Host: development Mac mini (Apple silicon, macOS 26), always-on agent
host running OpenClaw gateways, Hermes, Herdr, Claude Code, MCP servers and an
automation browser. Only counts and classes are recorded here; raw scan output stays
outside the repository.

## T034 Performance (SC-001)

- `agent-reaper scan --json --all` with the default 1 s sampling window over 718–724
  processes: wall time 1.07–1.11 s (target < 5 s). **VERIFIED**

## T035 Live read-only verification (SC-004, SC-006)

- `doctor`: all capabilities reported; own-process details available; 258 other-user
  processes reported as partial visibility; Full Disk Access reported unavailable;
  service-manager list readable; no home paths printed in full. **VERIFIED**
- `scan`: 0 gateway, multiplexer or runtime processes left unprotected (2 OpenClaw
  gateways, 2 Hermes service jobs, 2 Herdr processes, 4 VM runtime processes all
  `protected`). Hermes browser-harness daemons carrying supervised-child markers are
  `protected` while the Hermes supervisor runs. **VERIFIED (SC-006)**
- One `orphan-candidate`: a 15-day-old detached, idle helper whose launching parent exited
  (no supervised-child marker). A 15-day-old detached automation Chrome tree with one busy
  renderer is fail-closed `in-use` (tree blocked by the busy descendant).
- After all commands, neither the configuration directory nor the state directory exists;
  no process was signalled (commands contain no signal path). **VERIFIED (SC-004)**

## T037 CI-equivalent local run

| Check | Result |
| --- | --- |
| `gofmt -l .` | clean |
| `go vet ./...` (darwin, linux) | pass |
| `staticcheck` v0.7.0 (darwin, linux) | pass |
| `go test -race -count=1 ./...` (darwin) | pass (incl. e2e fixture suite) |
| cross builds darwin/arm64, darwin/amd64, linux/amd64 | pass |
| Linux tests | run in CI (`test (ubuntu-latest)`) |

## Safety-rule mutation check

Six verdict rules (busy, worker-role, service-map, grace, orphan-tree block,
supervised-child) were each disabled in turn; every mutant was killed by the test suite.
