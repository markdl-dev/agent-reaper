# agent-reaper

Safe observation and cleanup for always-on hosts that run many AI agent
harnesses (OpenClaw, Hermes, Claude Code, Codex, MCP servers, headless
browsers, dev servers, Docker/Colima).

Agent Reaper is **read-only by default**. It explains what is running and why it
is (or is not) safe to reclaim. Any cleanup is the execution of a previewed,
explicitly authorized plan whose targets are revalidated immediately before
each action and recorded in an append-only audit ledger.

> Status: under development. See `docs/spec-kit-feature-roadmap.md`.

## Build

```sh
make build          # CGO_ENABLED=0 go build -o bin/agent-reaper ./cmd/agent-reaper
make test           # go test -race ./... (spawns only disposable fixture processes)
make lint           # gofmt, go vet, staticcheck
```

Requires Go 1.25. macOS is fully supported; Linux builds run with partial observation
(detached processes are reported `unknown` because service-manager membership cannot be
established there).

## Usage (read-only)

```sh
agent-reaper scan                 # agent-related processes with verdicts
agent-reaper scan --all --json    # every process, versioned JSON (schema v1)
agent-reaper explain <pid>        # evidence behind one verdict
agent-reaper doctor               # what this host lets agent-reaper observe
```

Verdicts: `protected`, `in-use`, `orphan-candidate`, `unknown`, `not-agent`. A process is
an `orphan-candidate` only when every condition holds: a worker role (subprocess, helper,
MCP server, browser, dev server) of an agent harness, owned by you, fully readable,
detached from its launching parent, not a service-manager job, idle, past the start-up
grace period, without a terminal, and with no protection applying to it or its tree. Age,
memory, missing TTY, PPID 1 or words in a command line are never enough on their own.

Optional policy file (`~/.config/agent-reaper/policy.toml`, or `--policy`): see
`specs/001-process-inventory/contracts/policy.md`. A malformed policy stops the command
(exit 4) instead of being ignored.

- Product plan: `docs/plans/agent-reaper-product-plan.md`
- Upstream inventory and audited hazards: `docs/research/upstream-inventory.md`
- Governance: `.specify/memory/constitution.md`

License: Apache-2.0. See `LICENSE` and `NOTICE`.
