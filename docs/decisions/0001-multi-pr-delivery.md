# 0001 — One cohesive feature, one or more independently safe PRs

- Status: accepted (2026-11-28)
- Decider: project owner (Mark), after explanation of trade-offs
- Supersedes: the per-feature cardinality rule "each feature maps to one tracked issue and one
  pull request" (constitution v1.0.1, Development Workflow and Quality Gates). Nothing else.

## Context

F01 shipped as a single PR whose final independent review needed the full user-set budget of 30
passes. Large single PRs make independent review slow and convergence costly, while splitting a
cohesive capability into many tiny Spec Kit features fragments specifications and acceptance.

## Decision

1. Each Spec Kit feature stays one cohesive feature (one `spec.md`, `plan.md`, `tasks.md`) with
   one parent tracking issue, delivered through **one or more** independently safe, reviewable
   pull requests. Small features stay one PR.
2. A multi-PR feature plans its increments in `plan.md`/`tasks.md` before implementation:
   scope, requirement and task IDs, dependencies and base branch, tests, independent acceptance,
   rollback, and the final whole-feature acceptance.
3. No safety half-measures: every safety control an effect depends on is merged before or with
   the PR that enables that effect; each merged increment leaves the system usable and safe if
   later increments never land.
4. Every PR passes required CI on its exact head and an independent full review of that PR
   before merge. Required CI is unchanged.
5. The parent issue closes only after aggregate whole-feature acceptance passes.

## Consequences

- Smaller review targets; earlier, safer integration of read-only and control layers.
- More PR bookkeeping: each increment PR references the parent issue without closing it.
- Constitution v1.1.0 (MINOR); CLAUDE.md and the roadmap are aligned. Upstream Spec Kit and its
  managed templates are unchanged.

## Constitution Sync Impact Report (v1.0.1 → v1.1.0)

```text
Sync Impact Report
- Version change: 1.0.1 → 1.1.0 (MINOR: materially expanded workflow guidance)
- Modified principles: none (Principles I–X unchanged)
- Modified section: Development Workflow and Quality Gates
  - Replaced "each feature maps to one tracked issue and one pull request" with: one cohesive
    feature, one parent issue, one or more independently safe, reviewable pull requests (small
    features stay one PR)
  - Added: increment planning in plan.md/tasks.md; safety controls merged before or with the
    effects they guard; each increment leaves the system usable and safe; parent issue closes
    only after aggregate acceptance
  - Clarified: exact-head required CI and independent full review apply to every PR/increment
- Added sections: none. Removed sections: none.
- Authority: delivery-policy change approved by the project owner on 2026-11-28; supersedes the
  per-feature PR cardinality only (safety, CI and review gates unchanged)
- Templates: plan/tasks templates are generic and compatible; no template edits (no upstream
  Spec Kit modification)
- Deferred TODOs: none
```
