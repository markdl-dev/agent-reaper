# Quickstart: Validating the Secure Read-Only Dashboard (F04)

Every scenario uses disposable, task-owned fixtures: a temporary state directory (mode 0700),
a temporary HOME, fixture processes started by the test, and a loopback listener on an
ephemeral port. Nothing touches real workloads, real harness settings or the network.

## Prerequisites

Go per `go.mod`, `GOTOOLCHAIN=local`. macOS for the full set; Linux for the loopback set.

## Validation scenarios

| Scenario | Proof | Increment | Spec |
| --- | --- | --- | --- |
| Listen validation: loopback accepted; wildcard, LAN, link-local, public, hostname refused; tailnet range accepted only when assigned locally; unknown interfaces fail closed | `internal/dashboard` table tests with an injected interface list + e2e start refusals | A | FR-002…FR-004, SC-002 |
| Token: 32 bytes, 0600 no-follow file, atomic replace through `dashboard-token.tmp` under the state lock, hostile links/types/owners/hard links refused, leftover temporary removed, busy lock refused, one use, expiry, failed attempts do not consume, own digest only | unit + e2e | A | FR-007…FR-009, FR-055, SC-003 |
| AP-5: no session 401; bad Host 421; cross-origin POST 403; missing CSRF 403; each body without host data | e2e real HTTP requests against the built binary | A | FR-015…FR-019, SC-001 |
| Sessions: cookie attributes, idle and total expiry, logout ends session, limit | unit (injected clock) + e2e | A | FR-010…FR-012 |
| Login rate limit (429) | unit + e2e | A | FR-013 |
| Security headers on every response, no other-origin reference in any page | e2e over every route | A (all routes present then), B (new routes) | FR-050, FR-051, SC-009 |
| Request limits (header, body, absolute-form, timeouts) | e2e | A | FR-052 |
| Read-only: state directory and HOME unchanged except token file (and directory/lock when new), no temporary left; fixtures unsignalled; no outbound connection; page and auth requests never take or probe the lock | e2e tree snapshots + fixture signal logs; e2e session with the state lock held by a test helper after start (T021, T044); ledger-read lock seam (T035); no-outbound-client lint (T003) | A, B | FR-020…FR-023, FR-046, SC-004 |
| Redaction: planted secrets in argv, executable path and URL absent from pages, headers and output; token absent everywhere | e2e grep | A, B | FR-030…FR-033, SC-005 |
| Inventory and explanation match `scan --json` / `explain --json` for fixtures; gone and changed identity | e2e | A | FR-040, FR-041, FR-045, SC-006 |
| Shared collection: 50 concurrent loads, at most one collection per kind | unit with a counting collector + e2e timing on the live host | A | FR-053, FR-054, SC-007 |
| Resources page matches `status --json`; no history; probe as configured | e2e with a recorded history fixture | B | FR-042, SC-006, SC-008 |
| Audit page matches `audit --json`; damage reported; in-progress tail shown; pages of 100 | e2e with CLI-made plans/records against fixtures | B | FR-043, FR-046 |
| `doctor` dashboard row | unit + e2e | B | FR-061 |
| Documentation of the `tailscale serve` route | review | B | FR-060 |
| Browser visual check, logged out and in, every page | local screenshots against the built binary | B | SC-010 |

## Commands

```sh
gofmt -l . && go vet ./... && GOOS=linux go vet ./...
go test -race -count=1 ./...
GOOS=darwin GOARCH=arm64 go build ./... && GOOS=darwin GOARCH=amd64 go build ./... && GOOS=linux GOARCH=amd64 go build ./...
```

## Manual check (loopback, read-only)

```sh
agent-reaper serve --state-dir "$(mktemp -d)"   # prints URL and token file path
```

Open the URL, paste the token from the file, browse every page, log out. Expected: the state
directory then holds only `dashboard-token` and `lock`; no process was signalled.
