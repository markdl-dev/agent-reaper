# Agent Reaper verification map

This directory is the maintained source for verifying what an Agent Reaper user can do. Read the
index, then use the matching feature file as the recipe. Every command goes through
`.agents/skills/verify-agent-reaper/scripts/verify-reaper` (called `$V` below).

## Baseline preconditions

- `$V launch` succeeded and printed `evidence: <dir>`; `$V doctor` exits 0.
- The binary runs with the run's isolated HOME and XDG directories. Every stateful command gets
  `--state-dir @STATE@`.
- Fixtures come only from `$V fixture`. Wait 6 s after starting them before expecting
  `orphan-candidate` under `@APPLY_POLICY@` (5 s grace period). The default policy's grace
  period is longer, so the same fixture is `in-use` there.
- Never drive a binary, state directory or process that this run did not create.

## Driving conventions

- Pass every `plan` an explicit `--only` list of fixture pids.
- Run `$V guard-plan <id>` before every `apply`, and apply only when it prints `guard: ok`.
- Use `--json` and `jq` for assertions. Use text output when the proof is what a user reads.
- Capture `$V state before`/`after` around commands that must not write.
- Finish with `$V signals` (neighbors alive, `signals: none`) and `$V cleanup`.

## Proof and skip reporting

- Name the run, checkout, branch and head from `checkout.txt` with every result, and say whether
  it is merged (head on `main`) or branch-local work under review. Merged is not released.
- CLI proof is the `.cmd`, `.out`, `.err` and `.exit` files of each step.
- A mutation needs a second, read-only view: the signal log, `plan list` status, or `audit`.
- Report an entry point you could not reach with the command and the unmet condition. Do not
  count it as verified through another path.

## Feature entry contract

Each feature file has an H1 title, one paragraph, then four H2 sections in order:
`Sub-features`, `How to get to it (user POV)`, `Driving it with verify-reaper` (starting with
`Preconditions:`), and `Gotchas`.

## Features (merged on main)

- [Process inventory](./process-inventory.md): `scan` and `explain` verdicts with evidence
  (F01).
- [Doctor](./doctor.md): what the host lets Agent Reaper observe and do, including the
  `monitor-growth` and `monitor-probe` rows (F01, F02, F03).
- [Cleanup plans](./cleanup-plans.md): `plan`, `plan list`, `plan show`, `apply`,
  `plan --escalate` and `audit` (F02). Apply is macOS only.
- [Host monitoring](./host-monitoring.md): `status` and `watch`, with the agent-process view,
  the macOS kernel-zone counter, growth targets and the loopback gateway probe (F03 increments
  A, B and C).
- [Dashboard](./dashboard.md): `serve` with token login, the inventory, explanation, status
  and audit pages, AP-5 refusals, logout and interrupt stop (F04 increments A and B).
- [Capacity simulation](./capacity.md): replay concurrent builds and check the state directory.
- [Disk pressure preview](./disk-preview.md) covers read-only text and JSON reports and operator fallback (F12).
