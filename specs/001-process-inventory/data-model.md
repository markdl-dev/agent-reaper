# Data Model: Read-only Agent Process Inventory

## Identity

| Field | Type | Notes |
| --- | --- | --- |
| PID | int | |
| StartTime | time (µs) | from process table |
| UID | int | |
| Executable | string | absolute path when readable, else short command name |

Equality: all four fields equal. Two snapshots disagree ⇒ process treated as gone/new.

## Observation

| Field | Type | Notes |
| --- | --- | --- |
| Identity | Identity | |
| PPID, PGID | int | |
| TTY | bool + device | controlling terminal present |
| State | enum | running, sleeping, stopped, zombie, unknown |
| RSSKiB | int? | nil when unavailable |
| CPUPercent | float? | over sampling window; nil when unavailable |
| Age | duration | now − StartTime |
| Argv | []string | **structural display**: verified program path, option names and a fixed set of non-secret subcommands; every other token (values, positional arguments, paths, package names, URLs, inline scripts) masked; bounded (256 args / 4 KiB) |
| IdentityArgv | sensitive []string | raw argv for recognition only; never rendered, logged or stored (formats as `[sensitive]`) |
| EnvKeys | []string | key names only |
| EnvIDs | map | values only for allowlist: `XPC_SERVICE_NAME` |
| ServiceLabel | string? | from service manager job list (membership) |
| LaunchedUnder | string? | `XPC_SERVICE_NAME` value; evidence only, not membership |
| DetailsReadable | bool | argv/env readable |
| ReadError | string? | e.g. "owned by another user", "permission denied" |

## Recognition

| Field | Type |
| --- | --- |
| Harness | enum: claude-code, codex, openclaw, hermes, herdr, tmux, screen, zellij, mcp, browser, dev-server, container-runtime, vm-runtime, terminal, none |
| Role | enum: gateway, session, subprocess, helper, mcp-server, browser, dev-server, runtime, multiplexer, terminal, none |
| Rule | string (id of matching recognition rule) |
| Inherited | bool (role inherited from ancestor) |

## Evidence

| Field | Type | Notes |
| --- | --- | --- |
| Code | string | stable id, e.g. `detached`, `idle`, `past-grace`, `no-tty`, `service-managed`, `protected-class`, `owner-other-user` |
| Fact | string | human-readable |
| Source | string | process-table, procargs, ps-sample, service-manager, policy, ancestry |
| Effect | enum | supports, blocks |

## Verdict

| Field | Type |
| --- | --- |
| Value | protected, in-use, orphan-candidate, unknown, not-agent |
| Reason | string (decisive) |
| Evidence | []Evidence |
| Missing | []Evidence (effect = blocks) |
| Protection | {Class, RuleName, Source}? |
| TreeRoot | PID? (for orphan-tree members) |

### Decision order (first match wins)

1. Not agent-related ⇒ `not-agent`.
2. Self or ancestor of the tool ⇒ `protected` (class `self`).
3. Owned by another user ⇒ `protected` (class `other-user`).
4. Built-in class or operator rule matches the process or a live ancestor (unless a named
   override removes that class) ⇒ `protected`.
5. Detached + supervised-child marker + harness supervisor running ⇒ `protected`
   (`harness-supervised`).
5a. Detached with a non-worker role (session, gateway, multiplexer, runtime) ⇒ `unknown`
   ("detached agent session; abandonment cannot be established").
6. Attached to a live parent ⇒ `in-use`.
7. Any required evidence missing ⇒ `unknown`.
8. Busy, younger than grace, has TTY, zombie/stopped ⇒ `in-use` (zombie/stopped: `unknown`).
9. Orphan-tree check: any ineligible descendant ⇒ root `in-use`/`unknown` naming it.
10. Otherwise ⇒ `orphan-candidate`.

## Policy

| Field | Type | Default |
| --- | --- | --- |
| version | int | 1 |
| sampling.window | duration | 1s (bounds 0–10s; 0 disables ⇒ activity unknown) |
| sampling.idle_cpu_percent | float | 1.0 (bounds 0–100) |
| classify.grace_period | duration | 10m (bounds 5s–24h) |
| protect | []Rule {name, executable?, service_label?, harness?, role?, reason} | [] |
| override | []Override {name, unprotect_class, reason} | [] |

Built-in classes: `self`, `other-user`, `service`, `gateway`, `harness-supervised`,
`multiplexer`, `runtime`, `terminal`, `live-parent-mcp` (descendant of a live session),
`harness-browser` (automation browser attached under a live agent harness),
`live-session-child` (agent subprocess/helper whose agent parent is alive).

## Capability

| Field | Type |
| --- | --- |
| Name | string |
| Status | available, partial, unavailable |
| Reason | string |
