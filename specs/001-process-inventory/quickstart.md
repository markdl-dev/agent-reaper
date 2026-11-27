# Quickstart: F01 validation

Prerequisites: Go 1.25, macOS (full) or Linux (partial). No network needed after modules
are downloaded.

1. Build: `go build -o bin/agent-reaper ./cmd/agent-reaper`
2. Unit + integration tests (spawns disposable fixture processes only):
   `go test -race ./...`
3. End-to-end (builds the binary, spawns fixtures, asserts verdicts, redaction and no side
   effects): `go test -race ./test/e2e/...`
4. Live read-only checks on the host:
   - `bin/agent-reaper doctor` → each capability with status and reason.
   - `bin/agent-reaper scan` → agent processes; gateway services and multiplexers show
     `protected` (SC-006).
   - `bin/agent-reaper scan --json | python3 -m json.tool >/dev/null` → valid JSON v1.
   - `bin/agent-reaper explain <pid-from-scan>` → decisive reason + evidence.
5. Expected: exit 0; no files created under the config/state directories; no processes
   signalled.
