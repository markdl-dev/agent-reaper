# Implementation Plan: Read-only Agent Process Inventory and Explanation

**Branch**: `001-process-inventory` | **Date**: 2026-11-28 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/001-process-inventory/spec.md`

## Summary

Deliver the first runnable vertical slice of `agent-reaper`: a Go command-line program with
`scan`, `explain <pid>` and `doctor` commands that collect a consistent process snapshot,
recognise agent harnesses and roles from executable identity, ancestry and environment
marker key names, classify each process into `protected` / `in-use` / `orphan-candidate` /
`unknown` / `not-agent` with full evidence, apply a built-in + operator protection policy,
redact secrets, and render table or versioned JSON output — all strictly read-only. The
slice also establishes the Go module, package layering, fixture-process test harness and
CI that later features reuse.

## Technical Context

**Language/Version**: Go 1.25 (`go 1.25.0` directive; toolchain `local`, CI uses
`actions/setup-go` with `go-version-file: go.mod`)

**Primary Dependencies**: standard library; `golang.org/x/sys v0.44.0` (darwin sysctl:
`kern.proc.all`, `kern.procargs2`); `github.com/BurntSushi/toml v1.6.0` (policy file,
strict unknown-key detection). Dev-only: `honnef.co/go/tools/cmd/staticcheck@v0.7.0`.

**Storage**: none written in this feature. Reads optional policy file
(`$XDG_CONFIG_HOME/agent-reaper/policy.toml`, default `~/.config/agent-reaper/policy.toml`
on both platforms; overridable with `--policy`). State directory locations are only
reported by `doctor`.

**Testing**: `go test -race ./...`; unit tests with fake collectors; integration tests that
spawn disposable fixture processes (helper binary built from `internal/testfixture`) and
run the real collector against them; end-to-end tests that build the real binary and
assert outputs and absence of side effects.

**Target Platform**: macOS 14+ (darwin/arm64, darwin/amd64) full; Linux (amd64) partial.

**Project Type**: single CLI project (`cmd/` + `internal/`).

**Performance Goals**: scan of ≥700 processes < 5 s including a 1 s sampling window
(SC-001).

**Constraints**: no cgo; no network; no writes; no signals (FR-021); secrets redacted
before any rendering (FR-022); fail closed on missing evidence (FR-011, FR-016).

**Scale/Scope**: typical host 500–3,000 processes; argv up to the platform maximum
(truncated to 4 KiB for display after redaction).

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
| --- | --- | --- |
| I Observe First | All commands read-only; e2e test snapshots config/state/fixture dirs before/after and asserts no fixture signalled | PASS |
| II Preview = Execution | No mutation in this feature | N/A |
| III Revalidate / Fail closed | Snapshot bracketed by two identity reads; identity change ⇒ dropped/gone; any unreadable condition ⇒ `unknown`; malformed policy ⇒ exit non-zero | PASS |
| IV Protect live services | Built-in protected classes (FR-012) incl. supervised-child rule; no host-specific defaults (FR-017, lint test greps defaults) | PASS |
| V Explicit side effects | No network; only read-only helpers (`ps`, `launchctl list`) with fixed argv and timeouts | PASS |
| VI Secrets never leak | Redaction applied in the model layer before rendering; env values read only for allowlisted identifier keys (`XPC_SERVICE_NAME`) and never others | PASS (constitution 1.0.1 clarification) |
| VII Auditable | No actions in this feature; audit ledger arrives with F02 | N/A |
| VIII Secure remote surface | No server in this feature | N/A |
| IX Test-first safety | Fixture decoys + genuine orphans; negative assertions; no real workloads touched | PASS |
| X Simplicity | std lib + 2 deps with reasons; packages `proc`, `classify`, `policy`, `redact`, `report`, `doctor`, `cli` | PASS |

Post-design re-check (after Phase 1): unchanged — PASS.

## Project Structure

### Documentation (this feature)

```text
specs/001-process-inventory/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── cli.md              # commands, flags, exit codes
│   ├── scan-output.schema.json
│   └── policy.md           # policy file format
├── checklists/requirements.md
└── tasks.md                # created by speckit-tasks
```

### Source Code (repository root)

```text
cmd/agent-reaper/            # main: CLI entry
internal/cli/                # subcommand parsing, wiring, exit codes
internal/proc/               # Snapshot model, Collector interface
├── collector_darwin.go      # sysctl kern.proc.all + kern.procargs2; ps sampler
├── collector_linux.go       # /proc collector
├── sampler.go               # CPU/RSS sampling via read-only `ps` (darwin)
├── helper_darwin.go         # bounded read-only helper runner (`ps`, `launchctl list`)
└── fake.go                  # test collector
internal/taxonomy/           # shared vocabularies: harness, role, verdict, protection class
internal/classify/           # harness recognition rules + verdict engine
internal/policy/             # built-in classes, TOML loading/validation, overrides
internal/redact/             # argv/URL/path redaction
internal/report/             # table + JSON rendering (schema v1)
internal/doctor/             # capability checks
internal/paths/              # config/state path resolution
internal/testfixture/        # fixture process helper (built in tests only)
test/e2e/                    # builds binary, spawns fixtures, asserts outputs/no side effects
.github/workflows/ci.yml     # fmt, vet, staticcheck, race tests, cross builds
```

**Structure Decision**: single Go module `github.com/markdl-dev/agent-reaper`; layered
internal packages so collection, classification and policy are separately testable
(constitution X, product plan D-5).

## Complexity Tracking

No constitution violations.
