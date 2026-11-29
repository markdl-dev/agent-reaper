# Agent Reaper — contributor notes

- Governance: `.specify/memory/constitution.md` (Principles I–X are binding).
- Roadmap: `docs/spec-kit-feature-roadmap.md`; one cohesive Spec Kit feature → one parent
  issue → one or more independently safe PRs (small features stay one PR). Multi-PR features
  plan increments in `plan.md`/`tasks.md` first; each PR needs exact-head CI and an independent
  full review; the parent issue closes only after aggregate acceptance
  (`docs/decisions/0001-multi-pr-delivery.md`).
- Decisions made under the owner's delegation are recorded in
  `docs/decisions/decision-register.md`; keep it current as part of normal work (ADRs stay in
  `docs/decisions/NNNN-*.md` and are linked, not rewritten).
- Never run the tool's mutating commands against real host workloads, real
  LaunchAgents, real harness settings, real worktrees, caches or backups. Tests use
  disposable task-owned fixtures only.
- Verification (once code exists): `gofmt -l .`, `go vet ./...`, `staticcheck ./...`,
  `go test -race ./...`, cross builds for darwin/arm64, darwin/amd64, linux/amd64.
