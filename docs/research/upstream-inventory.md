# Upstream inventory: cc-reaper

Source: <https://github.com/theQuert/cc-reaper> at commit
`50131380ac58406672fa9d24f4fbe5323839a21f` (2026-11-24). At inspection time
(2026-11-28) this commit was also the upstream default-branch HEAD, so there is
no drift between the reviewed and current revisions.

Method: read-only text inspection of a pinned clone. No upstream script, test,
installer or Swift build was executed. File references below are
`path:line` in that commit. Upstream is Apache-2.0, "Copyright 2026 Lee Yu Ting";
it ships no NOTICE file and vendors no third-party code. Agent Reaper is an
independent implementation in Go; it does not copy upstream source. Where a
behaviour is redesigned from an upstream idea, the relevant feature spec cites
this inventory. Agent Reaper is not endorsed by the upstream author.

## 1. Feature categories and disposition

Disposition key: **Implement** (safe equivalent), **Redesign** (same operator
outcome, different mechanism), **Limit** (documented, justified non-goal),
**N/A** (retired upstream or author-specific).

| # | Upstream category | Upstream files | Operator outcome | Disposition | Roadmap |
| --- | --- | --- | --- | --- | --- |
| U01 | Process heat monitoring + attribution (SAFE_TO_REAP / ASK / DO_NOT_KILL) | shell/cc-monitor.sh | See which agent families use CPU/RSS and what is safe | Implement: evidence-based classes with explicit missing evidence | F01 |
| U02 | Read-only diagnostics (`claude-ram`, `claude-fd`, `claude-sessions`) | shell/claude-cleanup.sh:467,663,749 | RSS/FD/session overview | Implement | F01, F03 |
| U03 | Manual orphan reaping (`claude-cleanup`) | shell/claude-cleanup.sh:366 | Remove leftover agent subprocesses | Redesign: plan → authorize → revalidate → signal | F02 |
| U04 | Stop-hook orphan sweep | hooks/stop-cleanup-orphans.sh | Clean up after each session | Redesign: hook only records session-end evidence; cleanup through plans | F02, F09 |
| U05 | Scheduled orphan monitor (TERM→KILL every 10 min) | launchd/cc-reaper-monitor.sh | Unattended cleanup | Redesign: scheduled scan + plan + notify; unattended apply only per explicit category opt-in | F08 |
| U06 | proc-janitor integration (third-party daemon from a Homebrew tap) | proc-janitor/config.toml; install.sh:501-549 | Continuous external reaper | Limit: not adopted; external daemon cannot share our policy/revalidation | — |
| U07 | Session guard: FD leak, runaway MCP, RSS cap, idle-session eviction | shell/claude-cleanup.sh:1129 | Stop resource runaways | Implement detection/alerts (F03); termination only via plans (F02) | F02, F03 |
| U08 | Protection model (classes, never-kill PIDs, rules TSV) | shell/claude-cleanup.sh; CLAUDE.md:39-72 | Never kill important things | Implement: built-in protected classes + one policy file; no hardcoded PIDs | F01 |
| U09 | Orphan process reaper (dead-session trees, stuck wait-loop shells) | shell/orphan-process-reaper.py | Remove trees of dead sessions | Implement (closest upstream design: ownership + start-time recheck) | F01, F02 |
| U10 | Dev-server reaper (+ orphan esbuild service) | shell/dev-server-reaper.py | Free ports/RAM from abandoned dev servers | Implement detection + plans; no issue comments | F01, F02 |
| U11 | Browser/Chrome cleanup (agent-browser, Puppeteer, headless Chrome, cdp profiles, code-sign clones) | claude-cleanup.sh; host-temp-reaper.py; chrome-clone-janitor.py | Reclaim stale headless browsers and profiles | Implement: process part F01/F02, profile/clone directories F05 | F01, F02, F05 |
| U12 | Host temp reaper | shell/host-temp-reaper.py | Reclaim `$TMPDIR` leftovers | Implement with in-use checks | F05 |
| U13 | Session reaper (tmux: type `/exit`, kill sessions, issue comments, oracle) | shell/session-reaper.py; shell/session_state.py | Close finished interactive sessions | Redesign: read-only idle-session report for tmux/Herdr; termination of agent processes via plans; no keystroke injection or comments | F09 |
| U14 | Worktree janitor (gates, lease, landed detection, pins, archive, trim, sweeps) | shell/worktree-janitor.sh; config/worktree-janitor.conf | Reclaim finished worktrees | Redesign: local-only inventory; non-force removal of clean+integrated+inactive; preservation bundles | F06 |
| U15 | WIP backup (force-push snapshots to `refs/wip/...`) | shell/wip-backup.sh | Don't lose unfinished work | Redesign: local bundle by default; explicit push with file preview + secret screening | F06 |
| U16 | Disk janitor (check/clean, caches, Docker builder, TM snapshots) | shell/disk-janitor.sh | Keep free space | Implement cache inventory + plans; TM snapshots report-only | F05 |
| U17 | Host retention rules (logs, scratchpads, project dirs, go cache) | shell/retention-helper.py; disk-janitor.sh `--retention` | Age-based retention | Implement generic user-configured path rules; no author defaults | F05 |
| U18 | Byproduct reclaim (scratchpads, docker volumes/images, go cache cap) | shell/reclaim-byproducts.sh | Reclaim agent byproducts | Implement scratchpad/cache parts; Docker images/volumes report-only | F05 |
| U19 | Resource watch + disk guard tiers + detached act | shell/resource-watch.sh; resource-watch-judge.py | Early warning on pressure | Implement monitoring + alert state; no detached act (act only via F08 opt-in) | F03, F08 |
| U20 | Growth watch | shell/growth-watch.py; config/growth-targets.tsv | Spot growing directories | Implement with configured targets | F03 |
| U21 | GCE disk watch (IAP SSH to CI VMs) | shell/gce-disk-watch.py | Remote disk monitoring | Redesign: provider seam + named config + explicit opt-in; unverified without credentials | F10 |
| U22 | Host memory diagnostics (wired, kernel zone) | resource-watch.sh:743-765; docs/host-memory.md | Spot kernel memory growth | Implement metrics; the "nested-shebang leak" is reported as an unverified upstream hypothesis, never as a diagnosis | F03 |
| U23 | Spotlight exclusions (doc only) | docs/spotlight-exclusions.md | Reduce indexing load | Implement read-only indexing report + guidance; no `mdutil` changes | F05 |
| U24 | TCC / Full Disk Access probe | install.sh:760-878 | Know whether jobs can read protected dirs | Implement as `doctor` capability check (no LaunchAgent probe) | F01, F08 |
| U25 | Installer, updater, drift check | install.sh; openspec/specs/installer | Deploy and keep consistent | Redesign: single binary; `schedule`/`hooks` explicit commands with backup, readback, uninstall, status/drift | F08, F09, F11 |
| U26 | Harness hook integration (Claude + Codex) | integrations/install-session-hook.py | Session lifecycle signals | Redesign: record-only hooks, backup + exact uninstall | F09 |
| U27 | macOS menu-bar companion | Package.swift; Sources/** | Quick visual overview + confirmed cleanup | Redesign: embedded browser dashboard (loopback/tailnet) | F04, F07 |
| U28 | Alerting (osascript notifications, GitHub issue comments) | disk-janitor.sh:1046; session-reaper.py | Operator awareness | Redesign: dashboard/CLI status + explicit notifier seam (command/webhook); no issue comments | F03, F08 |
| U29 | Staged rollout modes (spotcheck/shadow/apply/auto) | worktree-janitor.sh:3415+; disk-janitor.sh:159-191 | Gain confidence before acting | Implement per-category `off`/`report`/`plan`/`apply` modes; never self-promote | F02, F08 |
| U30 | Retired components (guard agent, orbstack trim, stall-watch, inbox relays) | install.sh:49-53; CHANGELOG | — | N/A | — |
| U31 | InstaBox VM reap (runs another repo's script hourly, even in report mode) | worktree-janitor.sh:322-338,6508 | Reap expired cloud VMs | Limit: author-specific; only expressible via F10 provider seam | F10 |

## 2. Audited hazards

Every hazard maps to a requirement in the named slice and to an executable
regression test or an explicit limitation.

| ID | Hazard (verified in source) | Evidence | Control | Slice |
| --- | --- | --- | --- | --- |
| H01 | Default install starts five LaunchAgents, installs hooks and rc sourcing; re-run re-enables disabled agents | install.sh:47-48,235,564-568,669-694 | Nothing installs implicitly; `schedule`/`hooks` explicit, reversible | F08, F09 |
| H02 | Claude `settings.json` rewritten without backup, removes keys, writes through symlink | integrations/install-session-hook.py:190-202 | Backup, minimal JSON merge, symlink refusal, readback, uninstall | F09 |
| H03 | MCP processes killed after 6 h without TTY even with live parent; PPID 1 at any age | launchd/cc-reaper-monitor.sh:160-164,186,191,202-212 | Live-parent and protected-class rules; age/TTY/PPID never sufficient | F01, F02 |
| H04 | Process groups whose leader matches `claude.*stream-json` with PPID 1 killed, including tmux | launchd/cc-reaper-monitor.sh:240-255,307-318 | Never signal a group unless each member is an eligible target; multiplexers protected | F02 |
| H05 | Unanchored substring matching over whole command lines | CLAUDE.md:68; all shell kill paths | Executable identity + env marker keys; argv text never sole evidence | F01 |
| H06 | TERM then KILL after 3 s with no start-time revalidation | launchd/cc-reaper-monitor.sh:307-327 | Identity revalidation before every signal | F02 |
| H07 | Stop hook sweeps every PPID 1 process host-wide and ignores the rules file | hooks/stop-cleanup-orphans.sh:86,214-228 | Hooks record evidence only | F09 |
| H08 | Author-specific never-kill PIDs (`70987 4565`), projects, hosts, helper paths, machine label | multiple (8 places for PIDs) | No host-specific defaults; config only | all |
| H09 | Session reaper types `/exit`, kills tmux sessions, posts issue comments from branch names, widens live config after clean rounds | shell/session-reaper.py:156,1079,1486-1566,2245,2345-2391 | Read-only session report; no keystrokes/comments; config never self-modified | F09 |
| H10 | Reclaim snapshots tracked + untracked non-ignored files, pushes to a remote ref, then force-removes | shell/worktree-janitor.sh:4633-4663,6316 | Local preservation; push explicit; removal never forced | F06 |
| H11 | Secret-name check only covers ignored files | shell/worktree-janitor.sh:3790-3792 | Secret screening over every file to be exported/pushed | F06 |
| H12 | Idle threshold drops 48 h → 2 h under 100 GB free | shell/worktree-janitor.sh:5294-5309,6583-6592 | Disk pressure never lowers safety thresholds | F06 |
| H13 | Docs say no `--force`; code passes `--force` | README:472,492; worktree-janitor.sh:6316 | No force removal path exists | F06 |
| H14 | All dated local Time Machine snapshots deleted under 15 % free | shell/disk-janitor.sh:2486-2500 | Report-only | F05 |
| H15 | Cache purges without active-use checks (yarn, pip, brew, bun, app caches, go modcache, npx) | shell/disk-janitor.sh:2386-2412,2070-2183 | Active-use checks fail closed; per-category opt-in | F05 |
| H16 | "Read-only" hourly check deletes; resource watch starts detached reclaim < 40 GB every 3 min | install.sh:731; disk-janitor.sh:1489-1551; resource-watch.sh:698-702,1044 | Report modes are provably non-mutating; no detached act | F03, F05, F08 |
| H17 | Go cache pruning fails open when helper missing; `pgrep` error read as not running | reclaim-byproducts.sh:2087-2111 | Errors ⇒ unknown ⇒ not actionable | F05 |
| H18 | Worktree report path runs `git fetch`, `ls-remote`, `gh api` | worktree-janitor.sh:4158,4318-4476,4589 | Report never touches network; `--fetch` explicit and visible | F06 |
| H19 | WIP backup force-pushes snapshots incl. untracked files; leaks absolute path + hostname; deletes remote refs | shell/wip-backup.sh:160-239 | Explicit push only, redacted metadata, never deletes remote refs implicitly | F06 |
| H20 | Cloud watcher uses caller's gcloud identity against hardcoded hosts/projects; InstaBox reap runs foreign code hourly | gce-disk-watch.py:55-57,118-123; worktree-janitor.sh:322-338 | Named config, explicit opt-in, read-only provider, unverified label | F10 |
| H21 | Docker volumes/images removed contrary to README; builder prune automatic | reclaim-byproducts.sh; disk-janitor.sh | Docker images/volumes report-only; builder prune only by explicit plan | F05 |
| H22 | Unmasked argv in logs and issue comments | launchd/cc-reaper-monitor.sh; dev-server-reaper.py | Redaction everywhere | F01 |
| H23 | Menu-bar confirmation lists PIDs but the cleanup rescans beyond them | Sources/CCReaperApp/Views/DashboardView.swift | Preview == execution (persisted plan) | F02, F07 |
| H24 | `cc-monitor --apply` dispatches destructive cleanups without confirmation | shell/cc-monitor.sh | Apply requires plan id + digest confirmation | F02 |
| H25 | Desktop-only notifications on headless hosts | disk-janitor.sh:1046 | Dashboard/CLI status + configured notifier | F03, F08 |
| H26 | Unverified "nested-shebang wired-memory leak" used as rationale | docs/host-memory.md:1-29; resource-watch.sh:743-748 | Metrics only; labelled unverified | F03 |
| H27 | Daemon option installs a third-party tap as a service | install.sh:501-549 | Not adopted | — |

## 3. Harness recognition gaps upstream

Upstream recognises Claude Code and Codex mostly by command-line substrings and
does not recognise OpenClaw or Hermes at all; Docker, OrbStack and tmux are only
protected by one module. Playwright browsers are not matched. Agent Reaper's
classifier (F01) must recognise these harnesses from executable identity,
ancestry and environment-marker keys, and treat unknown topology as unknown.

## 4. OpenClaw native capabilities (public source)

Based on OpenClaw source and `docs/` (published at docs.openclaw.ai):

- One Node gateway per state directory, normally a launchd service labelled
  `ai.openclaw.*`; children inherit environment markers such as
  `OPENCLAW_SERVICE_MARKER` (the same environment also carries secrets, so only
  key names may be read).
- Gateway children: helper hosts, Codex app-server, Claude CLI backends, stdio
  MCP servers, a managed Chrome with `--user-data-dir` under the state directory,
  Docker containers labelled `openclaw.*`.
- OpenClaw already reaps its own helpers (process groups, parent-loss self-exit,
  PID+start-time registries swept at startup, idle-tab closing). It does not do
  host-wide scanning or cross-harness orphan detection.
- Stable read-only interfaces: unauthenticated loopback `GET /healthz`,
  `/readyz`, `/startupz`; CLI `--json` output. Plain `openclaw doctor` may
  migrate state and must never be run by a monitor. HTTP bearer surfaces are
  full-admin and must not be used.
- Auth precedent adopted for our dashboard: loopback or exact tailnet IP binds,
  token even on loopback, Origin/Host checks, one-time token exchanged for a
  cookie, refuse public funnel exposure.
- Consequences for Agent Reaper: gateway processes, their descendants while the
  gateway is alive, and their managed browsers are protected by default;
  OpenClaw-owned state is never deleted by Agent Reaper — at most it *suggests*
  OpenClaw's own dry-run cleanup commands. Racing OpenClaw's restart and
  adoption logic is avoided by never acting on gateway descendants while the
  gateway is alive and by honouring shutdown grace periods.

Hermes and Herdr: treat their long-lived daemons and multiplexer sessions as
protected interactive infrastructure; where a harness publishes a spawn ledger
with PID + creation time, that is strong ownership evidence and may be read
(read-only) when present.
