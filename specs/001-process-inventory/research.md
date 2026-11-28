# Research: Read-only Agent Process Inventory

## R1 Process enumeration and identity on macOS without cgo

- **Decision**: `unix.SysctlKinfoProcSlice("kern.proc.all")` for pid, ppid, pgid, uid,
  start time (`p_starttime`, µs), state, controlling-tty device; `unix.SysctlRaw
  ("kern.procargs2", pid)` for executable path, argv and environment (same-user only).
- **Rationale**: verified by a scratch experiment on the development host (734 processes;
  own argv/env readable; pid 1 returns `EINVAL`). Pure Go, no `ps` text parsing for
  identity, microsecond start times make PID reuse detectable.
- **Alternatives**: `ps -axo` parsing (no µs start time, locale-dependent); cgo
  `libproc` (`proc_pidinfo`) — rejected to keep static cross-compiles (constitution X).

## R2 CPU activity and resident memory on macOS

- **Decision**: two read-only samples of `ps -axo pid=,rss=,time=` (fixed argv, `LC_ALL=C`,
  5 s timeout) separated by the sampling window; CPU% = Δcputime / window. The sysctl
  snapshot is taken before the first sample and again after the second; processes whose
  identity (pid + start time + uid) differs between the two snapshots are dropped as gone.
- **Rationale**: modern macOS does not populate RSS or CPU time in `kinfo_proc`;
  `proc_pidinfo` needs libproc. Bracketing with identity snapshots satisfies FR-002.
- **Alternatives**: `top -l` (heavier, harder to parse); skipping activity (would make every
  detached process `unknown`).
- **Failure mode**: `ps` missing/failed ⇒ activity and RSS `unknown` ⇒ no
  `orphan-candidate` (FR-011).

## R3 Service-manager membership

- **Decision**: read `launchctl list` (user domain; fixed argv; read-only) and map PID →
  label. A PID present in that list ⇒ `service-managed` ⇒ protected class `service`. The
  allowlisted env value `XPC_SERVICE_NAME` is recorded only as supporting evidence
  ("launched under <label>"), never as membership, because every descendant of a launchd
  job (including shells under terminal apps and children of a launchd-managed gateway)
  inherits it.
- **Rationale**: launchd jobs have PPID 1 exactly like orphans; this is the decisive
  discriminator (upstream lacked it — H03).
- **Failure**: `launchctl` failure ⇒ service membership unknown ⇒ every detached process is
  `unknown`.
- **Linux**: no service map in this feature ⇒ service membership unavailable ⇒ detached
  processes are `unknown` on Linux (partial support, FR-024). Detached on Linux = parent is
  pid 1 or a `systemd --user` subreaper.

## R4 Harness recognition without free-text matching (FR-007, H05)

- **Decision**: rules match on (1) executable basename/path, (2) for interpreters (`node`,
  `python*`, `bun`, `deno`, `ruby`) the script path = first non-option argument, (3) for
  launchers (`npx`, `npm exec`, `pnpm dlx`, `bunx`, `uvx`, `pipx run`) the package =
  first non-option argument after the launcher verb, (4) structural browser flags parsed as
  flags (`--headless`, `--remote-debugging-port`, `--user-data-dir`, `--type=`), (5)
  environment marker **key names** (`CLAUDECODE`, `CLAUDE_CODE_ENTRYPOINT`,
  `CODEX_MANAGED_BY_NPM`/`CODEX_*` keys, `OPENCLAW_SERVICE_MARKER`, `OPENCLAW_LAUNCHD_LABEL`,
  `HERMES_SPAWN`, `HERMES_SUPERVISED_CHILD`, `HERMES_SESSION_ID`, `HERDR_ENV`, `TMUX`), and (6)
  ancestry (role inherited from nearest recognised ancestor). Arbitrary argv substrings are
  never used.
- **Excluded marker**: `HERMES_HOME` is not used — shell profiles commonly export it, so
  it would label unrelated detached processes as Hermes workers and widen orphan candidacy.
  `HERDR_ENV`/`TMUX` are pane markers inherited by every process started in a pane. They
  are a *fallback* only: an otherwise-unrecognised process carrying one is treated as part
  of a multiplexer session (visible, protected). They never override executable or agent-
  marker recognition, because agent workers started from panes (whose orphaning is the
  primary target) also carry them. Recognition rule IDs are a fixed vocabulary and never
  echo raw argv tokens.
- **Dev-server program identities**: vite, next, nuxt, astro, webpack / webpack-dev-server,
  esbuild (`--serve`, `--service`), parcel, remix, wrangler, http-server, serve,
  `python -m http.server`, uvicorn, gunicorn, flask, rails server.
- **Rationale**: prompt text or inline JSON in argv cannot forge identity.
- **Alternatives**: regex over full command line (upstream) — rejected (H05).

## R5 Supervised-child protection (Hermes / OpenClaw)

- **Decision**: a detached process carrying a supervised-child marker key of harness H
  (`HERMES_SPAWN`, `HERMES_SUPERVISED_CHILD`, `OPENCLAW_SERVICE_MARKER`) is `protected`
  (class `harness-supervised`) whenever a supervisor/gateway process of H is running.
- **Rationale**: OpenClaw re-adopts and sweeps its own helpers at startup; Hermes keeps
  detached daemons listed in its spawn ledger with a live spawner. Acting on them would race
  the harness. Reading the harness ledger is deferred to F09.

## R6 Orphan-tree rule

- **Decision**: classification computes trees rooted at detached processes; the root is
  `orphan-candidate` only if all descendants are eligible; descendants inherit candidacy
  with evidence "member of orphan tree rooted at <pid>".
- **Rationale**: prevents later group sweeps from including ineligible members (H04).

## R7 Policy format

- **Decision**: TOML (`BurntSushi/toml v1.6.0`), strict: `MetaData.Undecoded()` non-empty ⇒
  error (FR-016). Schema version key `version = 1`.
- **Alternatives**: JSON (no comments, poor for hand edits), YAML (larger dependency,
  ambiguity).

## R8 Redaction

- **Decision**: token-level redaction of argv: `--name=value` / `--name value` where name
  matches secret words; `NAME=value` where NAME matches; URL userinfo; `Bearer`/`Basic`
  values; well-known token prefixes (`sk-`, `sk-ant-`, `ghp_`, `gho_`, `ghs_`, `github_pat_`,
  `xox[abp]-`, `AKIA`, `AIza`, `glpat-`, JWT-shaped `eyJ…`.`…`.`…`); high-entropy long
  tokens (≥32 chars of base64/hex alphabet) in values. Home path → `~`. Applied once when
  building observations so no renderer can bypass it.

## R9 Performance

- **Decision**: one sysctl call for the table, procargs2 only for same-user processes, two
  `ps` invocations; expected < 1.5 s + window on 1,000 processes.

## R10 CI

- **Decision**: GitHub Actions: `ubuntu-latest` job (gofmt, vet, staticcheck v0.7.0, race
  tests, cross builds darwin/arm64, darwin/amd64, linux/amd64) and `macos-latest` job
  (race tests incl. darwin collector integration + e2e). Private repo minutes are within the
  free allowance; no paid runners.
