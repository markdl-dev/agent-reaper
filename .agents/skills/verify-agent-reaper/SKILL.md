---
name: verify-agent-reaper
description: Verify Agent Reaper (the agent-reaper Go CLI) by building it from a chosen checkout and driving its real commands (scan, explain, doctor, status, capacity-sim, disk-preview, watch, plan, apply, audit, and the serve dashboard) against disposable, run-owned fixture processes with an isolated HOME, policy and state directory. Use it to prove a CLI behavior end to end, collect evidence for a PR or acceptance check, or confirm which checkout and head a result came from.
---

# Verify Agent Reaper

Agent Reaper is a command-line tool. Each run builds the binary once, then runs
each command as its own short process. Two commands can run until interrupted: `watch`
without `--count` (this skill always bounds it with `--count`) and `serve`, the F04
dashboard, which the helper starts in the background (`serve-start`), drives over
loopback HTTP (`dash`) and interrupts (`serve-stop`). The helper
`scripts/verify-reaper` does all of this, and records evidence as it goes.

The feature map in `features/README.md` lists what to verify and how. Read it
before driving a feature.

## Safety rules (read first)

- `apply` sends SIGTERM, and an applied escalation plan sends SIGKILL, to real
  processes. `$V cli -- apply <id> ...` first runs `guard-plan <id>` and runs
  nothing if it fails. The guard refuses unless every planned member is a live
  fixture of this run with its recorded, non-empty identity. Never run the
  binary outside the helper.
- `plan` needs `--only <fixture pids>`: `cli` refuses plan creation without a
  non-empty `--only`, or with any `--only` or `--runaway` pid that is not a
  fixture of the run. `explain` accepts only fixture pids or a pid that does
  not exist.
- Always pass `--state-dir @STATE@`. `cli` refuses `doctor`, `plan`, `audit`,
  `apply`, `status`, `disk-preview` and `watch` without it, refuses any other `--state-dir`,
  and any `--policy` outside the run directory (use `@APPLY_POLICY@`,
  `@ESCALATE_POLICY@`, or a file you write under `@RUN_DIR@`). Never use real
  harness settings, real worktrees, caches or backups.
- The default policy is report-only. The run policies `@APPLY_POLICY@` and
  `@ESCALATE_POLICY@` raise only the `orphans` category, and only inside this
  run. Also prove the default behavior; do not report an apply result as
  default behavior.
- Stop only processes this run started. `cleanup` signals a fixture only when
  its pid, start time and executable still match. Never kill by name or pattern.
- `serve` is driven only through `serve-start`, `dash` and `serve-stop`: loopback only
  (`127.0.0.1:0`), the run's state directory, one server per run, stopped by `serve-stop`
  or `cleanup`. `cli` refuses `serve`.
- Evidence must not contain secrets. `scan` output, and the agent view in
  `status` and `watch` output (entries, top lists, `agent:<pid>` alert
  subjects and events), are reduced to the run's fixture pids before they are
  stored and shown. Do not copy other host processes into evidence.

## Helper

From any directory inside the repository:

```sh
V="$(git rev-parse --show-toplevel)/.agents/skills/verify-agent-reaper/scripts/verify-reaper"
$V launch                     # build, create the run, print checkout/branch/head
$V doctor                     # read-only: is this run worth driving?
$V fixture <label> <kind>     # start one disposable fixture; prints label=pid
$V pid <label>                # pid of a fixture
$V port <label>               # loopback port of a healthz fixture
$V cli -- <agent-reaper args> # run the built binary in the run's isolation, record evidence
$V guard-plan <plan-id>       # refuse unless the plan targets only this run's fixtures (cli runs it before apply)
$V signals                    # liveness and received signals of every fixture
$V state <tag>                # listing of the state directory (diff two tags)
$V serve-start                # start `serve` on 127.0.0.1:0 with @STATE@ (one per run)
$V dash login|get inventory|get process <label>|get status|get audit [page]|probe|logout  # real HTTP to that server
$V serve-stop                 # SIGINT the server, record its exit code
$V evidence                   # path of this run's evidence directory
$V cleanup                    # stop this run's fixtures, delete run scratch, keep evidence
```

`cli` replaces these tokens in its arguments: `@STATE@` (the run's private
state directory, mode 0700), `@REPORT_POLICY@` (5 s grace period and short
stability windows, every category in its default `report` mode),
`@APPLY_POLICY@` (orphans in `apply` mode, 5 s
grace period, short stability windows), `@ESCALATE_POLICY@` (the same plus
`escalation = true`) and `@RUN_DIR@`.

Fixture kinds (built from `internal/testfixture/fixture` of the same checkout):

| Kind | What it is | Expected verdict |
| --- | --- | --- |
| `orphan` | detached child marked as a Claude Code subprocess (`CLAUDECODE=1`); logs signals | `orphan-candidate` after the grace period |
| `stubborn` | like `orphan`, but logs and ignores TERM | `orphan-candidate`; survives apply |
| `attached` | marked child of a marked parent under a live non-agent `/bin/sh` holder | `in-use` (attached to a live parent) |
| `daemon` | detached process named `hermes` (gateway-like session) | `unknown`, never planned |
| `text` | unmarked process whose arguments contain `claude mcp` | `not-agent` |
| `mux` | detached process named `tmux` | `protected` (multiplexer) |
| `hog` | like `orphan`, but busy: holds 80 MiB and spins one CPU core | `in-use` (busy); on macOS a runaway candidate in the `status` agent view |
| `healthz` | loopback HTTP server on `127.0.0.1:<port>` (`$V port <label>`): `/healthz` 200, `/readyz` 503, anything else 404; logs method, path and header names (never values) to `<label>.requests` in the evidence | `not-agent`; the target of the gateway probe |

Fixtures exit on their own after `VERIFY_FIXTURE_TTL` (default `600s`), so a
missed cleanup cannot leave them running for long.

## Launch

```sh
$V launch
```

Ready when it prints `evidence: <dir>` and the `agent-reaper <version> commit
<sha>` line. It builds with the repository's own `make build`
(`BIN=<run>/bin/agent-reaper`, `GOTOOLCHAIN=local` unless set, and
`GOFLAGS=-mod=readonly GOWORK=off`, so no `vendor/` tree or Go workspace is
used and `go.mod`/`go.sum` are never rewritten) and builds the
fixture program from the same checkout, plus the skill's own `healthz` fixture
(`scripts/healthz/main.go`, standard library only). Requirements: Go 1.25 and `jq`
(`/usr/bin/jq` on macOS 15 and later), and `curl` for the dashboard commands. Nothing is
installed.

Several sessions can run at once: each `launch` creates its own run, and
nothing uses ports. `launch` makes its run the current one. A parallel session
pins its own run with the `export VERIFY_RUN=<run>` line that `launch` prints.

### Checkout paths

`resolve_checkout` in the helper is the only place a checkout is chosen:
`VERIFY_CHECKOUT` if set (any git checkout or worktree of this repository),
otherwise the checkout that holds this skill. The project has no worktree
naming convention. To verify a branch in another worktree:

```sh
$V launch                                         # default: this checkout
VERIFY_CHECKOUT=../agent-reaper-feature $V launch  # another worktree, same helper
```

Checkout paths, and the path of the repository holding the helper, may
contain only letters, digits and `_ . / @ + -`; `launch` refuses anything
else, because the `make` build expands the binary path unquoted. Later commands use the paths recorded at launch, not the
environment. Run state
and evidence always live under `.verify/` of the repository that holds the
helper (git-ignored), whichever checkout was built.

### Merged or branch-local

`launch` records in `checkout.txt`: checkout, branch, head, whether the working
tree is clean, a tree fingerprint (head, uncommitted diff and untracked files),
and whether head is contained in the local `main` ref. It refuses a build
during which the checkout changed, and `doctor` warns when the checkout no
longer matches the fingerprint. Refresh
`main` first (`git fetch origin main:main`, which only fast-forwards) when that
matters. When it says `NO: branch-local` or reports uncommitted changes, label
the result as branch-local work under review, not as merged or released
behavior. A merged result is still not a release.

## Doctor

```sh
$V doctor
```

Read-only. Exit 0 when: the binary exists and prints its version, the checkout
still matches the fingerprint of what was built, the state directory is mode 0700, and
`agent-reaper doctor` exits 0. It prints every `partial` and `unavailable`
doctor row, keeps the full doctor output as `doctor-NNN.txt` in the
evidence, and lists each fixture as alive or gone. A
`WARN checkout changed` line means relaunch before verifying the new code.
`partial` and `unavailable` doctor rows are normal (for example
privacy-protected folders in an isolated HOME, or Linux limits); read them
before deciding that a feature is broken.

## Drive

Follow the recipe in the feature file. The usual shape, here for the cleanup
flow (`features/cleanup-plans.md`):

```sh
for k in orphan attached daemon text mux; do $V fixture $k $k; done
sleep 6                                          # past the 5 s grace period
ONLY=$(for k in orphan attached daemon text mux; do $V pid $k; done | paste -sd, -)
$V cli -- plan --json --policy @REPORT_POLICY@ --state-dir @STATE@ --only "$ONLY"  # report-only: no plan
$V cli -- plan --json --policy @APPLY_POLICY@ --state-dir @STATE@ --only "$ONLY"
$V guard-plan <id>
$V cli -- apply <id> --digest <digest> --json --policy @APPLY_POLICY@ --state-dir @STATE@
$V signals
$V cli -- audit --plan <id> --json --state-dir @STATE@
```

Use `--json` for assertions (`jq`), and the text form when the proof is about
what a user reads. Exit codes: 0 ok, 1 runtime, 2 usage, 3 not found, 4 policy,
5 refused, 6 state lock busy, 7 ledger damaged.

## Evidence

Everything goes to `.verify/evidence/<run>/` (owner-only) and survives
`cleanup`:

- `checkout.txt`: checkout, branch, head, clean or dirty, merged or
  branch-local, platform, built version.
- `build-cwd.txt` and `build.log`: where and how the binary was built.
- `NNN-<command>.cmd|out|err|exit`: every `cli` call, numbered in order.
- `<label>.requests`: requests a `healthz` fixture received (method, path,
  status, header names).
- `fixtures.tsv`: label, pid, start time, executable and ps start time of each
  fixture.
- `doctor-NNN.txt`, `guard.txt`, `signals-NNN.txt`, `state-<tag>.txt`,
  `cleanup.txt`, and the run policies.
- `NNN-serve.*`, `NNN-dash-*.out` and `dash.txt`: the dashboard's start-up lines, pages
  reduced to this run's fixtures, statuses, with the session prefix shown as `<prefix>` and form tokens as `<redacted>`.
  The login token is read only by curl from the token file and never stored; session
  cookies stay in run scratch.

Proof standards:

- Drive the real binary through its real commands. Do not call Go functions or
  test helpers instead.
- Capture the action and the resulting state: for an apply, the plan, the
  guard result, the apply outcome, the signal logs of every fixture, and the
  audit ledger.
- Check side effects, not only output. `disk-preview`, `status`, `scan`, `explain`, `doctor`,
  `plan list`, `plan show` and `audit` must leave the state directory
  unchanged: run `$V state before`, the command, `$V state after`, then
  `diff "$($V evidence)/state-before.txt" "$($V evidence)/state-after.txt"`.
- Prove that the neighbors stayed untouched: decoy fixtures alive, with
  `signals: none`.
- Report a feature you could not reach with the command you tried and the
  unmet condition, for example "apply refused on Linux, exit 5".

## Cleanup

```sh
$V cleanup
```

Sends TERM, then KILL after 3 s, only to recorded fixtures whose identity still
matches. It never signals a fixture within 5 s of its TTL (it exits by itself)
or an `attached` holder that exits with its child. Signals still go by pid
after an identity check, so the residual window described in
`docs/safety/process-identity.md` remains: a fixture ended by something else,
with its pid reused within that gap. It also interrupts a `serve` the run started, if still running. It deletes the run directory (binary, isolated HOME, state, logs) and
keeps `.verify/evidence/<run>/`. Run it after every attempt, including failed
ones. To clean up a pinned run from another session, set `VERIFY_RUN=<run>`
first. Delete old evidence directories by hand when they are no longer needed.
