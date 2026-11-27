# Agent Reaper — contributor notes

- Governance: `.specify/memory/constitution.md` (Principles I–X are binding).
- Roadmap: `docs/spec-kit-feature-roadmap.md`; one Spec Kit feature → one issue → one PR.
- Never run the tool's mutating commands against real host workloads, real
  LaunchAgents, real harness settings, real worktrees, caches or backups. Tests use
  disposable task-owned fixtures only.
- Verification (once code exists): `gofmt -l .`, `go vet ./...`, `staticcheck ./...`,
  `go test -race ./...`, cross builds for darwin/arm64, darwin/amd64, linux/amd64.
