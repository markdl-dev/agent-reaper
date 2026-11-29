# Data Model: Process Cleanup (F02)

All persisted data lives in the per-user state directory (F01 `paths.StateDir`, or `--state-dir`).
It is mode 0700, owned by the invoking user, and must not be a symlink.

```text
<state>/
├── lock            0600  flock target (never contains data)
├── audit.jsonl     0600  append-only ledger (R6)
├── audit.head      0600  ledger anchor: last durably appended seq + line hash
└── plans/          0700
    └── <id>.json   0600  canonical plan body; digest = sha256(file bytes) (R3)
```

## Policy (cleanup additions)

| Field | Type | Default | Bounds / rule |
| --- | --- | --- | --- |
| `cleanup.stability_window` | duration | 30s | 1s–10m; `window/samples` must pass F01 `CheckWindow` |
| `cleanup.stability_samples` | int | 3 | 2–10 |
| `cleanup.apply_window` | duration | 5s | 1s–60s; `window/samples` must pass `CheckWindow` |
| `cleanup.apply_samples` | int | 2 | 2–5 |
| `cleanup.wait` | duration | 10s | 1s–120s |
| `cleanup.plan_expiry` | duration | 15m | 1m–24h |
| `cleanup.runaway.rss_mib` | int | 4096 | 64–1048576 |
| `cleanup.runaway.cpu_percent` | float | 90 | 1–6400 |
| `cleanup.runaway.open_files` | int | 4096 | 16–1048576 |
| `cleanup.category.<name>.mode` | enum | `report` | `off` \| `report` \| `plan` \| `apply` |
| `cleanup.category.<name>.escalation` | bool | false | — |

`<name>` ∈ `orphans`, `browsers`, `dev-servers`, `runaways`. A member's own category comes from
its role:

| Role | Category |
| --- | --- |
| `subprocess`, `helper`, `mcp-server` | `orphans` |
| `browser` | `browsers` |
| `dev-server` | `dev-servers` |
| `none` (an unrecognised member attributed by F01) | the tree's category |

**Policy fingerprint** = sha256(canonical JSON of the effective policy, excluding `Source`).

## Plan (`plans/<id>.json`)

| Field | Type | Notes |
| --- | --- | --- |
| `v` | int | format version, 1 |
| `id` | string | `^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{16}$` |
| `kind` | enum | `cleanup` \| `escalation` |
| `source_plan` | string | escalation only |
| `created` | RFC 3339 (UTC, ns) | |
| `expires` | RFC 3339 | `created + plan_expiry` |
| `user` | object | `{uid, name}` |
| `tool_version` | string | |
| `platform` | string | `darwin` \| `linux` |
| `policy_fingerprint` | hex64 | |
| `overrides` | list | sanitised named overrides in effect (FR-011) |
| `action` | enum | `graceful-stop` (cleanup) \| `forced-stop` (escalation) |
| `wait` | duration | the wait bound |
| `trees` | list of Tree | sorted by root pid |
| `report_only` | list of Candidate | not actionable; shown for transparency |
| `excluded` | list of Candidate | verdict + decisive reason |

**Tree**: `category`, `root` (pid), `runaway` (bool), `measurements` (runaway only; one entry per
sample: `rss_kib`, `cpu_percent`, `open_files` or `null` when unobservable, `exceeded` list),
`members` (root first, then breadth-first).

**Member**:

- `identity`: `pid`, `start` (RFC 3339 ns), `uid`, `exe` (redacted display form),
  `exe_hash` (sha256 of the raw executable path, compared at apply so a raw path is never
  stored), `comm` (redacted display form), `comm_hash` (sha256 of the raw command name),
  `ppid`, `pgid`.
- `category`, `role`, `harness`.
- `reason`.
- `evidence`: the F01 `Evidence` list, redacted.

**Candidate**: `pid`, `name` (redacted), `category` (if any), `verdict`, `reason`.

Validation: unknown fields are an error; re-marshalling must reproduce the exact file bytes;
the file must be a regular file with mode 0600, owned by the invoking user, and opened with
`O_NOFOLLOW`.

## Audit record (`audit.jsonl` line)

| Field | Type | Present on |
| --- | --- | --- |
| `v` | int (1) | all |
| `seq` | int, contiguous from 1 | all |
| `time` | RFC 3339 ns | all |
| `user` | `{uid, name}` | all |
| `prev` | hex64 of previous line bytes, `""` for seq 1 | all |
| `type` | enum below | all |
| `plan` | plan id | all except `ledger-note` |
| `digest` | hex64 | `plan-created`, `escalation-created` |
| `kind` | `cleanup` \| `escalation` | `plan-created`, `escalation-created` |
| `expires` | RFC 3339 | `plan-created`, `escalation-created` |
| `source_plan` | plan id | `escalation-created` |
| `reason` | string (redacted) | `plan-refused`, `outcome`, `apply-ended` |
| `member` | `{pid,start,uid,exe,comm,category}` | `intent`, `outcome` |
| `signal` | `TERM` \| `KILL` | `intent` |
| `outcome` | enum below | `outcome` |
| `missing` | list of member pids | `interrupted` |
| `counts` | map outcome → n | `apply-ended` |

**Record types**: `plan-created`, `escalation-created`, `plan-refused`, `apply-started`, `intent`,
`outcome`, `apply-ended`, `interrupted`.

**Outcomes**: `done`, `gone`, `denied`, `raced`, `identity_mismatch`, `survived`, `skipped`,
`error`, `interrupted`.

Write rule: append while holding the lock and flush durably (R5) before returning, then replace
the anchor `audit.head` (`{"v":1,"seq":N,"hash":"<sha256 of line N>"}`) durably. A failed write,
flush or anchor update is fatal to the command. On read, the ledger must reach the anchor: an
anchor ahead of the ledger (truncation or deletion), a mismatching anchored line (edit), a
rolled-back anchor, or a missing anchor for more than one record is damage; the ledger may be
exactly one record ahead (crash between append and anchor update).

## Plan status (derived from the ledger)

```text
                 plan-created
                      │
          ┌───────────┴───────────┐
          ▼                       ▼
      pending ── time > expires ─▶ expired
          │
    apply-started            (refusals leave status unchanged)
          │
     ┌────┴─────────────┐
     ▼                  ▼
  apply-ended      next plan/apply finds no apply-ended
     │                  │ (writes `interrupted`)
     ▼                  ▼
  applied          interrupted
```

`consumed` = `applied` ∪ `interrupted`. A plan file without a matching `plan-created` record (or
with a different digest) is listed as an invalid plan file and can never be applied.

## Apply run (in memory)

For each tree: watches registered → table re-check → for each member: intent (durable) →
final identity → pending events → signal. Then one shared wait. The run's outcomes are written as
`outcome` records, and the run ends with `apply-ended` carrying `counts`.

## Entity relationships

- A plan contains trees, and a tree contains members.
- A plan has ledger records; an escalation plan references exactly one `applied` cleanup plan.
- Each member has at most one `intent` record and exactly one `outcome` record per apply run.
