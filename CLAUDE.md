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

## After every pull request merge

Before completing the delivery handoff:

1. Read back the pull request's merged state and merge commit. Check the actual merged change,
   not just the proposed diff or the branch name. Do not switch or reset a busy worktree.
2. Check the affected documentation. Start with `README.md`, the feature's spec, plan, tasks,
   contracts and quickstart, `docs/spec-kit-feature-roadmap.md`, safety notes and the decision
   register. Read what the change affects; do not rewrite unrelated files or historical records.
   Include the verification skill (`.agents/skills/verify-agent-reaper/`: `SKILL.md`, the
   `features/` map and `scripts/verify-reaper`). Compare it with the merged diff: commands,
   options and output; defaults, policy and safety behavior; user-facing features; build,
   startup and checkout paths; fixture isolation; and harness assumptions. If any of these
   could make it stale, run `/maintain-verification-skill` on the canonical skill (skill, map
   and helper only; report product regressions separately). Otherwise record why it is still
   accurate and leave it unchanged.
3. Correct stale commands, options, defaults, examples and safety descriptions. Update task and
   feature status only where the required evidence supports it. Keep remaining increments,
   acceptance checks and known limitations visible. A merge does not imply a release.
4. Record material decisions and recommendations in `docs/decisions/decision-register.md`, or
   link the existing ADR. Include the reason, alternatives, behavior/safety/resource implications,
   actual authority, status, verification references and conditions for revisiting the decision.
   Keep private instructions, credentials and raw review transcripts out of the public repository.
5. Apply `unslop` to prose you change when that skill is available. Otherwise use the same plain
   writing checks: remove filler and promotional claims, use sentence-case headings, avoid
   decorative formatting, and state what happened. Do not alter identifiers or weaken a safety
   requirement to make a sentence smoother.
6. Record the PR number, merge commit, documents checked, corrections and remaining gaps in the
   existing delivery/acceptance evidence. Use the task-private handoff if no versioned record
   fits. If no documentation edit is needed, record that conclusion and why.

Include known documentation changes in the original PR. Any correction found after merge goes
through a reviewed follow-up PR with the usual exact-head CI and independent review. Apply this
check to that follow-up too, but do not open another PR when the docs are already accurate.
