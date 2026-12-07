# Spec Kit Feature Roadmap

Sources:

- `docs/plans/agent-reaper-product-plan.md` (PP) — §1 users, §2 value loop,
  §3 boundary/exclusions, §4 decisions D-1…D-19, §5 threats T1…T13,
  §7 safety contracts SC-1…SC-9, §8 acceptance predicates AP-1…AP-10.
- `docs/research/upstream-inventory.md` (INV) — categories U01…U31, hazards
  H01…H27, §3 harness gaps, §4 OpenClaw capabilities.

Roadmap IDs (`F01`…) are stable backlog identities. Native Spec Kit chooses its
own feature directories; the mapping is recorded below once created.

## Sequencing Principles

1. Observe before acting: the first slice is a read-only vertical slice through
   collection → classification → explanation, because every destructive slice
   depends on trustworthy classification.
2. One generic, safety-critical execution engine (plan → authorize → revalidate →
   act → audit) is introduced with the first destructive category (processes)
   and reused by later categories, never re-implemented per category.
3. Remote surfaces (dashboard) arrive read-only first; actions through the
   dashboard come only after the engine is proven from the CLI.
4. Background/unattended behaviour (scheduler, hooks) comes after every
   category it could trigger exists with the same gates.
5. Cloud/remote providers and release packaging come last.
6. Each slice is one cohesive native Spec Kit feature tracked by one parent GitHub
   issue and delivered through one or more independently safe, reviewable PRs
   (small features stay one PR). Multi-PR features plan their increments in
   `plan.md`/`tasks.md` before implementation; safety controls merge before or
   with the effects they guard; every PR is gated by required CI on its exact head
   and an independent full review; the parent issue closes only after aggregate
   feature acceptance (constitution v1.1.0; decision record
   `docs/decisions/0001-multi-pr-delivery.md`).

## Decision Gates

| Gate | Question | Resolution | Blocks |
| --- | --- | --- | --- |
| G1 | May scheduled jobs apply plans unattended? | **Resolved (assumption, reversible):** only per category with explicit `unattended = true` policy; default off; identical gates; never self-promoting (PP D-13, SC-9, INV U29) | F08 |
| G2 | Remote dashboard route | **Resolved:** loopback bind + `tailscale serve` to loopback is the documented route; direct bind to an exact tailnet IP allowed only with auth configured; public/LAN/funnel refused (PP D-12, INV §4) | F04, F07 |
| G3 | Live verification of cloud providers | **Open, external:** needs named user config + credentials; until then the provider ships labelled *unverified* | F10 completion wording only |
| G4 | Production rollout on the real host (install schedulers/hooks, enable actions) | **Out of target-release execution:** separate user approval; product ships the commands, development never runs them against the real host | none (post-release) |

## Ordered Feature Backlog

### F01 — Read-only agent process inventory and explanation

- **Outcome:** An operator runs `agent-reaper scan` / `explain <pid>` / `doctor` and
  sees every process classified by harness, role, ownership, liveness and
  protection with explicit evidence and missing evidence, with secrets redacted,
  and nothing on the host is changed.
- **Includes:** Go module scaffold, CI (fmt, vet, staticcheck, race tests, darwin +
  linux builds); darwin sysctl collector (linux `/proc` collector for CI);
  process identity (pid + start time + uid + exe); harness recognition for Claude
  Code, Codex, OpenClaw gateway + descendants + managed Chrome, Hermes, Herdr,
  tmux, MCP servers, headless browsers (Chrome/Puppeteer/Playwright), dev
  servers, Docker/Colima/VMs; classification states (protected / active /
  idle / orphan-candidate / unknown) with evidence lists; built-in protected
  classes + one TOML policy file; redaction; table + JSON output; `doctor`
  capability checks (procargs access, Full Disk Access readability, tool
  availability); fixture harness for tests.
- **Excludes:** any signal, deletion, network, scheduler, dashboard; disk/worktree
  categories.
- **Depends on:** none.
- **Source references:** PP §2, D-1…D-6, D-16, D-17, D-19, T1, T4, T10, T11,
  SC-1, SC-4, SC-5, SC-8, AP-1, AP-8, AP-10; INV U01, U02, U08, U09, U10, U11
  (process detection), U24, H03, H05, H08, H22, §3, §4.
- **Completion:** live read-only scan of a real host completes; fixture tests show
  live-parent MCP, gateway-like daemon, decoy argv text and multiplexer are never
  `orphan-candidate`; redaction tests pass; CI green.
- **Status:** merged (PR #12).

### F02 — Process cleanup plans with revalidated execution and audit

- **Outcome:** An operator previews a cleanup plan for orphaned agent process trees,
  stale headless browsers and abandoned dev servers, authorizes it by id + digest,
  and only identity-revalidated eligible targets are signalled, with every
  outcome in an append-only audit ledger.
- **Includes:** plan model + persistence + expiry + digest; per-category modes
  (`off`/`report`/`plan`/`apply`); authorization; state-dir lock; identity
  revalidation; signal executor (single process; group only if every member
  eligible; TERM → bounded wait → KILL only if identity unchanged and allowed);
  audit ledger + `audit` command; runaway (RSS/CPU/FD) detection surfaced as
  plan candidates requiring explicit selection; disposable fixture processes for
  e2e (orphan, decoys, PID-reuse simulation).
- **Excludes:** filesystem actions; dashboard; scheduler/hook triggers.
- **Depends on:** F01.
- **Source references:** PP D-3, D-7, D-8, T1…T4, T12, SC-2, SC-3, SC-5, SC-6,
  AP-2, AP-3; INV U03, U04 (cleanup part), U07, U09, U10, U11, U29, H03, H04,
  H06, H23, H24.
- **Completion:** AP-2 and AP-3 pass against the built binary with fixtures;
  protected/ambiguous fixtures untouched; audit records every action/skip.
- **Status:** merged (PRs #16, #17, #18; aggregate acceptance recorded in
  `specs/002-process-cleanup/verification.md`).

### F03 — Host resource and growth monitoring

- **Outcome:** An operator sees current and recent host pressure (load, CPU,
  memory pressure, compressor, swap, wired memory, disk free and rate, FD usage
  of agent processes, configured directory growth, optional OpenClaw health) with
  alert states, from `agent-reaper status` and `watch`, without any action taken.
- **Includes:** resource collectors; sample history JSONL with retention; alert
  tiers with hysteresis/cooldown as state; growth targets from config; optional
  loopback OpenClaw `/healthz` probe when configured; unverified-hypothesis
  labelling for kernel memory anecdotes.
- **Excludes:** detached/automatic reclaim; notifications delivery (F08).
- **Depends on:** F01.
- **Source references:** PP D-16, D-18, D-19, SC-1, SC-7; INV U02, U07
  (detection), U19, U20, U22, U28 (state), H16, H25, H26, §4.
- **Completion:** real host status renders; growth fixture detects growth; probes
  never mutate; CI green.
- **Status:** merged (PRs #22, #28, #30, fixes in #32); aggregate acceptance (T056) passed on a
  clean checkout of `b6a5119` (`specs/003-resource-monitoring/verification.md`).

### F04 — Secure read-only dashboard

- **Outcome:** An operator opens a loopback (or tailnet-served) browser dashboard,
  authenticates with a one-time token, and views processes, explanations,
  resources and audit history with honest stale/partial/unknown states, while
  unauthenticated, cross-origin and rebinding requests are refused.
- **Includes:** `serve` command; embedded templates/assets; loopback default and
  bind refusal rules; token generation (0600) + one-time login → session cookie;
  Host allowlist; Origin check; CSRF tokens; security headers; redaction; docs for
  `tailscale serve`; real-request security tests.
- **Excludes:** any state-changing action other than login/logout.
- **Depends on:** F01, F03.
- **Source references:** PP D-12, T8, T10, SC-1, SC-8, AP-5; INV U27, §4; G2.
- **Completion:** AP-5 verified by real HTTP requests against the built binary;
  browser visual check of pages.
- **Status:** in progress. Spec Kit feature `specs/004-secure-dashboard/` (two increments).
  Increment A (`serve`, the security envelope, inventory and explanation pages) merged in PR
  #36; increment B (status and audit pages, doctor row, `docs/dashboard.md`, browser visual
  check) merged in PR #38; the aggregate acceptance (T047) remains.

### F05 — Disk, cache and temp reclamation

- **Outcome:** An operator sees reclaimable space by category (package/tool caches,
  temp leftovers, stale browser profiles and code-sign clones, retention-rule
  paths, Docker builder cache) with active-use evidence, and reclaims selected
  categories through previewed plans; backups, Docker images/volumes and Spotlight
  settings are report-only.
- **Includes:** cache/temp catalog; size accounting; active-use checks failing
  closed; filesystem executor (bounded paths, lstat revalidation, no symlink
  traversal, quarantine/delete); fixed-argv native cleaners where safer; user
  retention rules; Time Machine local snapshot report with manual command;
  Spotlight indexing report; Docker report.
- **Excludes:** worktrees; automatic triggers; snapshot deletion.
- **Depends on:** F01, F02.
- **Source references:** PP D-9, D-11, T5, T7, T11, SC-2…SC-6; INV U11 (dirs),
  U12, U16, U17, U18, U23, H14, H15, H16, H17, H21.
- **Completion:** disposable cache/temp fixtures reclaimed only when unused and
  planned; in-use and protected fixtures untouched; TM snapshot never deleted.
- **Status:** planned.

### F06 — Worktree lifecycle and work preservation

- **Outcome:** An operator inventories git worktrees under configured roots, sees
  which are clean/integrated/inactive vs dirty/untracked/locked/active, reclaims
  only clean integrated inactive ones without force, and preserves unfinished work
  locally (bundle/patch) or, explicitly, to a named remote after file preview and
  secret screening.
- **Includes:** worktree inventory; local-only integration check; `--fetch`
  explicit network mode; activity evidence (process cwd, recent mtime, harness
  session markers); regenerable build-dir trim as an explicit category; local
  preservation export; explicit push with secret screening; non-force removal
  through the F02 engine.
- **Excludes:** branch deletion; remote ref deletion; automatic triggers.
- **Depends on:** F01, F02.
- **Source references:** PP D-10, T5, T6, SC-2…SC-7, AP-4; INV U14, U15,
  H10, H11, H12, H13, H18, H19.
- **Completion:** AP-4 passes on disposable repos; no network during report;
  secret fixture blocks push.
- **Status:** planned.

### F07 — Dashboard-authorized operations

- **Outcome:** An authenticated operator previews a plan in the dashboard and
  applies it by plan id after explicit confirmation, when the server was started
  with actions enabled; arbitrary commands, paths or PIDs are never accepted.
- **Includes:** typed plan-creation requests referencing scan item ids;
  confirmation flow with digest; CSRF-protected POSTs; `--allow-actions`; results
  and audit views; concurrency lock with CLI.
- **Excludes:** new categories; scheduler control.
- **Depends on:** F02, F04 (F05/F06 categories appear automatically when present).
- **Source references:** PP D-7, D-12, T8, T12, SC-2, SC-3, SC-6, AP-6; INV
  U27, H23.
- **Completion:** AP-6 verified by real requests and browser run against fixtures.
- **Status:** planned.

### F08 — Scheduled monitoring and notifications

- **Outcome:** An operator can render, explicitly install, inspect and uninstall
  launchd user jobs that run scans/monitoring on a schedule and deliver
  notifications through a configured notifier, with unattended apply possible only
  for categories explicitly marked unattended.
- **Includes:** `schedule render|install|uninstall|status` with backup manifest and
  drift detection; `run-scheduled` entrypoint sharing policy/lock; notifier seam
  (command and webhook) with explicit config; per-category unattended flag;
  install target overridable for tests (development never touches real
  LaunchAgents).
- **Excludes:** shell rc edits; third-party daemons.
- **Depends on:** F02, F03 (and any categories present).
- **Source references:** PP D-13, D-18, T9, SC-7, SC-9, AP-7; INV U05, U19
  (act), U24, U25, U28, U29, H01, H16, H25, H27; G1.
- **Completion:** render/install/uninstall golden tests in temp dirs; scheduled
  run in report mode provably non-mutating; notifier fixture receives redacted
  payload.
- **Status:** planned.

### F09 — Harness integrations: session evidence and session reporting

- **Outcome:** An operator can install record-only session-end hooks for Claude Code
  (with backup, coexistence and exact uninstall) that strengthen orphan evidence,
  and can see idle agent sessions in tmux/Herdr plus harness-native cleanup
  suggestions (OpenClaw/Hermes dry-run commands) without the tool typing into
  sessions, posting comments or running harness commands.
- **Includes:** `hooks render|install|uninstall|status --settings <file>`; session
  event recorder; classifier use of session-end evidence; read-only multiplexer
  session report; harness-native suggestion catalog.
- **Excludes:** keystroke injection; issue comments; modifying harness configs other
  than the explicitly named settings file.
- **Depends on:** F01, F02.
- **Source references:** PP D-14, D-19, T9, SC-9; INV U04 (hook), U13, U26,
  H02, H07, H09, §4.
- **Completion:** settings fixture round-trip (install → readback → uninstall →
  byte-identical restore); session-end evidence changes classification in tests.
- **Status:** planned.

### F10 — Remote and cloud monitoring providers

- **Outcome:** An operator can configure named remote targets (first provider: GCE
  disk usage via the operator's `gcloud`), opt in explicitly, and see their disk
  status alongside local status, with the integration labelled unverified until
  exercised with real credentials.
- **Includes:** provider interface; named config with explicit project/account;
  bounded timeouts; read-only commands; fake-runner tests; status integration.
- **Excludes:** remote mutation (VM reaping, SSH cleanup); hardcoded hosts.
- **Depends on:** F03.
- **Source references:** PP D-15, SC-7, T13; INV U21, U31, H08, H20; G3.
- **Completion:** fake-runner tests; no network without config; unverified label
  shown.
- **Status:** planned.

### F11 — Distribution, operator docs and whole-product verification

- **Outcome:** An operator can build/install the binary from a tagged-free source
  checkout following quickstarts, and the product has passed aggregate CLI,
  browser, safety-regression, failure-injection, race, license and packaging
  verification.
- **Includes:** reproducible build targets + checksums; README/quickstarts for
  CLI, dashboard over tailnet, scheduler, hooks; LICENSE + NOTICE/attribution;
  dependency license check; aggregate e2e suite; hazard-to-test traceability
  report.
- **Excludes:** public release, publishing, real-host installation.
- **Depends on:** F01…F10.
- **Source references:** PP §8 AP-1…AP-10, D-1; INV header (license), H01…H27
  traceability; G4.
- **Completion:** all AP verified with evidence; traceability complete.
- **Status:** planned.

## Dependency View

```text
F01 ──┬── F02 ──┬── F05 ──┐
      │         ├── F06 ──┤
      │         ├── F09 ──┤
      │         └───┐     │
      ├── F03 ──┬───┴─ F08 ┤
      │         ├── F10 ──┤
      └─────────┴── F04 ──┴── F07 ── F11 (after all)
```

Parallelizable after shared prerequisites: F02 ∥ F03; F05 ∥ F06 ∥ F09; F04 ∥ F02.
Execution is sequential here (one implementer), so order is F01, F02, F03, F04,
F05, F06, F07, F08, F09, F10, F11.

## Cross-Cutting Acceptance Constraints

Apply to every slice; high-risk slices (F02, F04–F09) must include explicit tests.

- CC-1 (SC-1) read-only defaults; report paths never signal, delete, fetch or push. The two
  exceptions are `watch`'s bounded maintenance of its own monitoring history (ADR 0002) and
  `serve`'s bounded write of its own owner-only dashboard token (DR-019), both under
  constitution v1.4.0 Principle I.
- CC-2 (SC-2/SC-3) mutation only by executing a persisted, previewed, authorized
  plan with revalidation; never broaden at execution.
  The plan workflow's own bookkeeping and the two CC-1 exceptions are not plan executions
  (Principle II).
- CC-3 (SC-4/T11) missing evidence or helper failure ⇒ unknown ⇒ not actionable.
- CC-4 (SC-5) protected classes cannot be targeted; overrides named and shown.
- CC-5 (SC-6) append-only audit for every action and skip.
- CC-6 (SC-7) network only via explicit flags/config, bounded, visible.
- CC-7 (SC-8/D-17) redaction of secrets in every output, plan, audit, log, issue
  and commit.
- CC-8 (SC-9) no implicit installation of schedulers, hooks, rc edits.
- CC-9 (H08) no host-, author- or machine-specific defaults.
- CC-10 (D-1) Go, minimal dependencies, no Node toolchain; tests must be
  behavioural and use disposable task-owned fixtures only.
- CC-11 (T12) concurrent CLI/dashboard/scheduler runs serialize via the state lock.
- CC-12 CI: gofmt, vet, staticcheck, `go test -race`, darwin+linux builds.

## Source Coverage Matrix

| Source item | Covered by |
| --- | --- |
| PP §1 primary user (operator) | F01–F11 |
| PP §1 secondary user (remote via tailnet) | F04, F07, G2 |
| PP §2 value loop: observe/explain | F01, F03 |
| PP §2 preview/authorize/revalidate/act/audit | F02 (engine), F05, F06, F07 |
| PP §3 in-scope Go CLI, darwin + linux CI builds | F01, CC-10, CC-12 |
| PP §3 embedded dashboard | F04, F07 |
| PP §3 all upstream categories | see U-rows |
| PP §3 scheduler/hook opt-in | F08, F09 |
| PP §3 provider seams | F10 |
| PP §3 exclusions (menu-bar app, Node toolchain, implicit installs, TM deletion, keystrokes/comments/self-promotion, implicit pushes, telemetry, public listeners, controlling harnesses, nested-shebang diagnosis) | Explicitly Deferred / excluded; enforced in F04, F05, F06, F08, F09, F03 |
| D-1 Go, minimal deps | CC-10, F01 |
| D-2 sysctl collector | F01 |
| D-3 identity + revalidation | F01 (identity), F02 (revalidation) |
| D-4 evidence-based classification | F01 |
| D-5 layering | F01, F02 |
| D-6 policy + protected classes | F01, CC-4 |
| D-7 persisted plans | F02, F07 |
| D-8 signal rules | F02 |
| D-9 filesystem executor | F05 (F06 reuses) |
| D-10 worktree rules | F06 |
| D-11 TM report-only | F05 |
| D-12 dashboard security | F04, F07 |
| D-13 scheduler | F08 |
| D-14 hooks | F09 |
| D-15 remote providers | F10 |
| D-16 state layout | F01 (dirs), F02 (plans/audit), F03 (samples), F09 (sessions) |
| D-17 redaction | F01, CC-7 |
| D-18 notifications | F03 (state), F08 (delivery) |
| D-19 OpenClaw read-only reuse | F01 (protection), F03 (health), F09 (suggestions) |
| T1 misclassification | F01, F02 |
| T2 PID reuse/TOCTOU | F02 |
| T3 group sweep | F02 |
| T4 argv injection | F01 |
| T5 data loss | F05, F06 |
| T6 secret exfiltration | F06 |
| T7 backup destruction | F05 |
| T8 dashboard abuse | F04, F07 |
| T9 background escalation | F08, F09 |
| T10 secret disclosure | F01, CC-7 |
| T11 fail-open helpers | CC-3, F05 |
| T12 concurrency | F02, F07, CC-11 |
| T13 foreign config | CC-9, F10 |
| SC-1 … SC-9 | CC-1 … CC-8 (mapping in each CC row) |
| AP-1, AP-8, AP-10 | F01 (+F11 aggregate) |
| AP-2, AP-3 | F02 |
| AP-4 | F06 |
| AP-5 | F04 |
| AP-6 | F07 |
| AP-7 | F08, F09 |
| AP-9 | CC-12, every slice |
| U01 heat monitoring | F01 |
| U02 diagnostics | F01, F03 |
| U03 manual orphan reaping | F02 |
| U04 stop-hook sweep | F02 (cleanup), F09 (record-only hook) |
| U05 scheduled orphan monitor | F08 |
| U06 proc-janitor | Deferred (Limit) |
| U07 guard (FD/runaway/RSS/idle) | F03 (detection), F02 (plans) |
| U08 protection model | F01 |
| U09 orphan process reaper | F01, F02 |
| U10 dev-server reaper | F01, F02 |
| U11 browser cleanup | F01, F02 (processes), F05 (profiles/clones) |
| U12 host temp reaper | F05 |
| U13 session reaper | F09 |
| U14 worktree janitor | F06 |
| U15 WIP backup | F06 |
| U16 disk janitor | F05 |
| U17 retention rules | F05 |
| U18 byproduct reclaim | F05 |
| U19 resource watch | F03, F08 |
| U20 growth watch | F03 |
| U21 GCE disk watch | F10 |
| U22 host memory diagnostics | F03 |
| U23 Spotlight | F05 |
| U24 FDA probe | F01 (`doctor`), F08 |
| U25 installer/drift | F08, F09, F11 |
| U26 hook integration | F09 |
| U27 menu-bar app | F04, F07 (redesign) |
| U28 alerting | F03, F08 |
| U29 staged rollout | F02 (modes), F08 |
| U30 retired | Deferred (N/A) |
| U31 InstaBox reap | F10 (seam only) / Deferred (Limit) |
| H01 | F08, F09 |
| H02 | F09 |
| H03 | F01, F02 |
| H04 | F02 |
| H05 | F01 |
| H06 | F02 |
| H07 | F09 |
| H08 | CC-9 (all), F10 |
| H09 | F09 |
| H10, H11, H12, H13 | F06 |
| H14, H15, H17, H21 | F05 |
| H16 | F03, F05, F08 |
| H18, H19 | F06 |
| H20 | F10 |
| H22 | F01, CC-7 |
| H23 | F02, F07 |
| H24 | F02 |
| H25 | F03, F08 |
| H26 | F03 |
| H27 | Deferred (Limit) |
| INV §3 harness gaps | F01 |
| INV §4 OpenClaw | F01, F03, F09 |

Coverage check: every PP decision/threat/contract/predicate and every INV
category/hazard maps to a slice, constraint or explicit deferral; each
dependency references an earlier slice; F01 has no prerequisites.

## Explicitly Deferred

- U06 / H27 proc-janitor or any third-party reaper daemon (Limit).
- U30 retired upstream components (N/A).
- U31 InstaBox-style remote VM reaping: no remote mutation in this release (Limit).
- Native desktop/menu-bar app; Node/React toolchain.
- Automatic Time Machine/APFS snapshot deletion.
- Keystroke injection, issue comments, mode self-promotion.
- Telemetry.
- Production installation on the real host (G4, separate approval).

## Native Feature Mapping

| Roadmap ID | Native directory | Parent issue | PRs (increments) |
| --- | --- | --- | --- |
| F01 | `specs/001-process-inventory` | #1 | #12 (single PR) |
| F02 | `specs/002-process-cleanup` | #2 | #16 (A), #17 (B), #18 (C); #19 (acceptance) |
| F03 | `specs/003-resource-monitoring` | #3 | #22 (A); B and C pending |

## Recommended Starting Invocation

```text
/start-spec-feat docs/spec-kit-feature-roadmap.md F03 — Host resource and growth monitoring. Respect its outcome, inclusions, exclusions, dependency on F01 (merged), the cross-cutting constraints CC-1…CC-12 and the cited PP/INV source items; it takes no action on workloads; only `watch` keeps bounded monitoring history under the constitution v1.2.0 Principle I exception; if delivered in several PRs, plan the increments in plan.md/tasks.md per constitution v1.2.0.
```
