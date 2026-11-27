# agent-reaper

Safe observation and cleanup for always-on hosts that run many AI agent
harnesses (OpenClaw, Hermes, Claude Code, Codex, MCP servers, headless
browsers, dev servers, Docker/Colima).

Agent Reaper is **read-only by default**. It explains what is running and why it
is (or is not) safe to reclaim. Any cleanup is the execution of a previewed,
explicitly authorized plan whose targets are revalidated immediately before
each action and recorded in an append-only audit ledger.

> Status: under development. See `docs/spec-kit-feature-roadmap.md`.

- Product plan: `docs/plans/agent-reaper-product-plan.md`
- Upstream inventory and audited hazards: `docs/research/upstream-inventory.md`
- Governance: `.specify/memory/constitution.md`

License: Apache-2.0. See `LICENSE` and `NOTICE`.
