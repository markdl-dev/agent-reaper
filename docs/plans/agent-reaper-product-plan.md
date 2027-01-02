# Agent Reaper — Product Plan

Status: accepted planning baseline (figure-it-out, planning mode, elevated rigor).
Date: 2026-11-28.

This plan is the source document for `docs/spec-kit-feature-roadmap.md`. Native
Spec Kit artifacts (`specs/*/spec.md`, `plan.md`, `tasks.md`) remain the source
of truth for each feature once created; this plan does not replace them.

## 1. Problem and users

Always-on macOS hosts (Mac mini / Mac Studio class) increasingly run several AI
agent harnesses at once: OpenClaw gateways, Hermes, Claude Code, Codex, MCP
servers, headless browsers, dev servers, and Docker/Colima VMs. Over days of
unattended operation they accumulate leftover subprocesses, orphaned headless
browsers, stale temp profiles, growing caches and abandoned git worktrees.

The upstream project [cc-reaper](https://github.com/theQuert/cc-reaper)
(Apache-2.0, reviewed at commit `50131380ac58406672fa9d24f4fbe5323839a21f`)
addresses this for one author's machines with broad default authority: five
LaunchAgents on install, pattern-based process kills, automatic disk cleanup
including local Time Machine snapshots, and worktree reclamation that can push
snapshots of unfinished work. On a mixed-agent host those defaults can destroy
legitimate long-lived services, restore points, and unpublished work.

**Primary user:** the operator of one or more always-on agent hosts who wants to
know what is consuming resources and to reclaim it without risking live agent
services, backups or unpushed work.

**Secondary user:** the same operator reaching the host remotely over a private
tailnet to check status from a browser.

## 2. Core value loop

```text
observe  ->  explain  ->  preview plan  ->  authorize  ->  revalidate + act  ->  audit
(read-only)  (evidence)   (exact targets)    (explicit)     (fail closed)        (ledger)
```

Every path through the product starts read-only. Mutation of workloads and user data is only
ever the execution of a previously previewed, explicitly authorized, server-side plan whose
targets are revalidated immediately before each action. The following operations have separate rules.

- the plan workflow's own bookkeeping (plans, audit records and their integrity metadata);
- `watch`'s bounded maintenance of its own monitoring history (§7 SC-1);
- `serve`'s bounded write of its own owner-only dashboard login token (§7 SC-1).
- Explicit foreground disk requests may maintain bounded private records and send only
  authorized review requests under constitution v1.5.0, Principles I and II.
  The current disk sweep only inventories metadata and tracks local review
  in memory. Authenticated delivery and durable incidents remain pending.

## 3. Product boundary

**In scope (target release):**

- Go CLI `agent-reaper` (single static binary, darwin/arm64 + darwin/amd64 primary;
  linux builds for CI and partial collectors where cheap).
- Small embedded browser dashboard served by the same binary (`agent-reaper serve`):
  loopback by default; documented Tailscale-only remote route.
- Coverage of every upstream feature category (see §6) as a safe implementation,
  explicit redesign, or a documented, technically justified limitation.
- Optional, explicit-opt-in scheduler and harness-hook integration with render,
  backup, idempotent install, readback and exact uninstall.
- Provider seams for remote/cloud monitoring, marked unverified without live
  credentials.

**Out of scope / explicit exclusions:**

- A native desktop or menu-bar companion app (replaced by the dashboard).
- A separate Node/React toolchain; dashboard is server-rendered HTML + minimal JS.
- Automatic installation of LaunchAgents, hooks, shell rc sourcing or settings edits.
- Automatic deletion of Time Machine / APFS local snapshots (report-only, see D-11).
- Keystroke injection into terminal multiplexer sessions; posting issue comments;
  self-promotion from report to act mode.
- Pushing worktree snapshots anywhere without a named remote, explicit opt-in,
  file-level preview and secret screening.
- Telemetry (none; no outbound network except explicit, visible, bounded fetches).
- Public or LAN listeners by default; unauthenticated remote control.
- Controlling or reconfiguring OpenClaw, Hermes, Herdr or any other harness.
- Encoding upstream's unverified "nested-shebang wired-memory leak" as a diagnosis.

## 4. Architecture decisions

| ID | Decision | Alternatives considered | Rationale |
| --- | --- | --- | --- |
| D-1 | Go, single module, std-library HTTP/templates, minimal deps (`golang.org/x/sys`, a TOML parser) | Swift app (upstream), Python, Node UI | Handoff constraint; static binary; cross-compiles; testable |
| D-2 | Process collector uses `sysctl kern.proc.all` + `kern.procargs2` (pure Go) on darwin; `/proc` on linux | parsing `ps` output; cgo libproc | Verified experiment: start time (µs), ppid, pgid, uid, tty, same-user argv/env readable without cgo; foreign-user args denied → classified unknown |
| D-3 | **Process identity** = (pid, start time µs, uid, executable path) and is revalidated (plus ppid/pgid where the plan depended on them) immediately before every signal | pid only; pid + name | Prevents PID-reuse and TOCTOU kills; residual race window documented (macOS has no pidfd) |
| D-4 | Classification is evidence-based: harness recognition from argv[0]/executable path and inherited environment marker *keys* (never values), ancestry, session-end records, TTY, CPU idle sampling. Each verdict lists evidence and missing evidence | substring matching on full command line | Upstream matched whole command strings (prompt text / inline JSON could match). Age, RSS, no-TTY or PPID 1 alone are never abandonment proof |
| D-5 | Layering: `collect` → `classify` → `policy` → `plan` → `execute` → `audit`, each a Go package with its own tests; no plugin framework | plugin system; monolith | Independent testability without speculation |
| D-6 | Policy is one explicit TOML file with built-in protected classes (gateways, MCP under a live parent, harness browsers, VMs/containers, multiplexers, the dashboard itself) that config can extend but not silently remove; categories are disabled for action until enabled | per-module rule files | Upstream hook ignored its rules file; one policy for CLI, dashboard and scheduler |
| D-7 | Plans are persisted server-side (state dir, 0600) with id, creation time, expiry, policy hash, exact targets + identity snapshots + reasons; `apply` requires plan id + confirmation of its digest; execution re-collects and skips (never broadens) on mismatch | direct `kill`/`rm` commands | Preview == execution; auditable; dashboard cannot send arbitrary targets |
| D-8 | Signals: single process (never group) unless the plan proved group membership and every member is itself an eligible target; SIGTERM, bounded wait, SIGKILL only if the identity is still identical and policy allows escalation | group sweep; TERM→KILL after fixed 3s | Upstream killed process groups of matching parents |
| D-9 | Filesystem actions operate only on paths the plan enumerated, under an allowed root, re-`lstat`ed (no symlink traversal, same device/inode) before removal; trash-style move into state quarantine where size permits, otherwise delete with audit | `rm -rf` of globs | Bounded, recoverable where possible |
| D-10 | Worktrees: report never fetches; reclaim uses `git worktree remove` without `--force`, only for clean + integrated + inactive worktrees; dirty/untracked content is never auto-removed; preservation exports a local `git bundle`/patch into the state dir, push to a remote is a separate explicit action with file-level preview and secret screening | upstream private-index snapshot + push + force-remove | Unpublished work and secrets stay local unless explicitly pushed |
| D-11 | Time Machine local snapshots: report only; the tool prints the exact `tmutil` command for a human to run | auto-delete under pressure | Disk pressure is not authorization to discard restore points; requires root anyway |
| D-12 | Dashboard: `net/http` + `embed` + `html/template`; binds `127.0.0.1` by default; refuses non-loopback binds unless `--listen` names a Tailscale interface address *and* auth is configured; Host-header allowlist (DNS rebinding), Origin check + CSRF token on every state change, session cookie `HttpOnly; SameSite=Strict`, token stored 0600; actions disabled unless started with `--allow-actions` | separate SPA; public bind; Tailscale identity headers only | Remote use via `tailscale serve` to loopback is the documented route |
| D-13 | Scheduler: `agent-reaper schedule render|install|uninstall|status` for launchd user agents, report-only jobs by default; install requires `--yes`, writes a backup manifest, and is reversible; development never installs | auto-install five agents | Explicit opt-in, same policy as CLI |
| D-14 | Harness hooks: `agent-reaper hooks render|install|uninstall --settings <file>` for Claude Code `SessionEnd`/`Stop`; the hook only *records* a session-end event (improving orphan evidence); backup, idempotency, readback, coexistence with existing hooks | host-wide sweep in Stop hook | Upstream hook swept host-wide ignoring rules |
| D-15 | Remote/cloud: provider interface + named targets in config + explicit `--remote` opt-in; shipped GCE disk provider shells `gcloud` with configured project only; marked **unverified** until exercised with real credentials | hardcoded author projects | No implicit outbound action |
| D-16 | State: plain files under `~/Library/Application Support/agent-reaper` (XDG on linux): `plans/`, `audit.jsonl` (append-only), `samples/` (resource history JSONL with retention), `sessions/`; all 0600/0700 | SQLite | Optional SQLite only for ADR 0003 |
| D-17 | Redaction: argv values matching secret patterns (`--token=`, `sk-`, `ghp_`, `Bearer`, URL credentials, env-style `KEY=`) and home-relative paths are redacted in all outputs by default; env values are never stored | none | Process args routinely carry secrets |
| D-18 | Notifications: dashboard + CLI status + optional local `notify` command hook / webhook seam requiring explicit config; no desktop-only notifications | macOS notification center | Headless hosts |
| D-19 | OpenClaw: consume only stable read-only interfaces (documented CLI JSON / health endpoint on loopback) to mark gateway-owned processes protected and to display gateway health; never call mutating OpenClaw commands or edit its config | reimplement OpenClaw internals | Standalone boundary; avoid racing its own lifecycle |

## 5. Threat model (summary)

Assets: live agent processes and sessions; unpushed work in worktrees; backups and
restore points; credentials appearing in process args/env/files; host availability;
the dashboard's ability to act.

| Threat | Example | Control |
| --- | --- | --- |
| T1 Misclassification kill | MCP server launched by a live gateway has no TTY and is 7h old | D-4 evidence model, protected classes D-6, live-parent rule, plan preview |
| T2 PID reuse / TOCTOU | Target exits; PID reused by unrelated process before signal | D-3 identity revalidation; skip on mismatch |
| T3 Group sweep | tmux server command line contains "claude" | D-8 never signal a group unless every member is eligible |
| T4 Command-line injection into matching | Prompt text "kill npx mcp" in argv | Match executable identity and env marker keys, not full argv substrings |
| T5 Data loss | Dirty worktree force-removed; caches of an active build purged | D-9, D-10, active-use checks fail closed |
| T6 Secret exfiltration | Untracked `.env` pushed in WIP snapshot | D-10 local-only preservation, secret screening + file preview for any push |
| T7 Backup destruction | Local snapshots deleted under disk pressure | D-11 report-only |
| T8 Remote abuse of dashboard | LAN/tailnet peer, malicious web page (CSRF), DNS rebinding | D-12 loopback default, auth token, Host allowlist, Origin+CSRF, typed plan-id actions only, actions off by default |
| T9 Background escalation | Scheduler or hook silently acting | D-13/D-14 report-only defaults, same policy, explicit opt-in, no self-promotion |
| T10 Secret disclosure in output | `--api-key=...` in report/dashboard/audit | D-17 redaction everywhere, env values never stored |
| T11 Fail-open helpers | Missing active-use helper → prune anyway | Missing/broken evidence ⇒ `unknown` ⇒ not actionable |
| T12 Concurrency | Two applies (CLI + dashboard + scheduler) on same plan | Exclusive lock file per state dir; plan single-use |
| T13 Foreign config | Hardcoded hosts/projects/PIDs | Nothing host-specific in defaults; named config only |

## 6. Upstream coverage

The full category inventory with file citations lives in
`docs/research/upstream-inventory.md`. The mapping of each category to a feature
slice, redesign or limitation is part of `docs/spec-kit-feature-roadmap.md`.

## 7. Safety contracts (apply to every slice)

- SC-1 Read-only by default: `scan`, `explain`, `report`, `status`, `serve` without
  `--allow-actions`, scheduler `report` jobs never signal, delete, fetch or push.
  There are three foreground workflows (constitution v1.6.0, Principle I). The first is `watch` (ADR
  0002). It is an explicit, foreground monitoring command. It may:
  - open, and when absent create, the private state directory and its lock under the same
    state-directory rules as the plan workflow;
  - append its own monitoring history;
  - prune only its own expired or over-cap history segments, inside the dedicated history
    directory of the private state directory.

  With `--timeline` it may also maintain the private store in ADR 0003.

  The second is `serve` (DR-019), also explicit and foreground. It may open, and when absent
  create, the private state directory and its lock under the same rules, and create or
  replace only its owner-only `dashboard-token` file through one atomic write serialized by
  the lock. It never prints, logs or renders the token, never deletes the token file, and
  touches nothing else.

  The third is the explicit disk request workflow. Only bounded private records and
  configured, authorized review requests are permitted under Principle I. Previews
  remain read-only. No request grants cleanup authority.
- SC-2 Every change to workloads or user data requires a persisted plan listing exact targets,
  identity snapshots, reasons, evidence, and the policy hash.
  The plan workflow's own bookkeeping (plans and audit records), the bounded
  monitoring history, dashboard token and disk request exceptions in SC-1 are outside
  plan execution (constitution v1.5.0, Principle II).
- SC-3 Revalidation immediately before each action; mismatch ⇒ skip with audit
  record; never broaden scope during execution.
- SC-4 Ambiguous ownership, missing evidence, permission errors or helper failure ⇒
  classification `unknown` ⇒ not actionable.
- SC-5 Protected classes cannot be targeted by any plan, including via config
  mistakes (config can add protection; removing a built-in protection requires an
  explicit, named override that is shown in every report).
- SC-6 Every action writes an append-only audit record with outcome.
- SC-7 Network access only through explicit flags/config, bounded by timeout,
  shown in output.
- SC-8 No secrets in outputs, plans, audit, logs, Git history or issues.
- SC-9 Installation of schedulers/hooks only through explicit commands with
  backup, readback and uninstall.

## 8. Observable acceptance predicates (whole product)

| ID | Action | Expected | Evidence |
| --- | --- | --- | --- |
| AP-1 | `agent-reaper scan --json` on a live host | lists processes with harness/class/ownership/evidence; no signals/files changed | JSON output + `audit.jsonl` unchanged |
| AP-2 | Fixture: orphaned owned child (parent exited) + decoys (live-parent MCP, no-TTY gateway-like daemon, process whose argv contains "claude mcp") | plan includes only the orphan; decoys classified protected/unknown | e2e test log |
| AP-3 | PID reuse simulation: target replaced between plan and apply | apply skips with `identity_mismatch`; nothing signalled | e2e test log |
| AP-4 | Disposable git repo with clean-merged, dirty, untracked-secret and locked worktrees | only clean-merged reclaimed (non-force); others reported; no network calls | e2e test log |
| AP-5 | Dashboard request without token / bad Host / cross Origin / missing CSRF | 401 / 421 or 403 / 403 / 403 | real HTTP requests against built binary |
| AP-6 | Dashboard with `--allow-actions`, authenticated, applies a plan by id | targets revalidated; audit records; arbitrary path/command fields rejected | real HTTP requests + audit |
| AP-7 | `schedule render` / `hooks render` | prints exact files; nothing installed | temp-dir golden tests |
| AP-8 | Redaction | args containing tokens appear redacted in CLI, JSON, dashboard, audit | tests + e2e grep |
| AP-9 | Build | `go vet`, `gofmt`, `staticcheck`, `go test -race`, darwin/linux builds green in CI | CI run on exact PR head |
| AP-10 | Live host observation | real scan of this host completes; protected services untouched (no actions run) | captured report, redacted |
