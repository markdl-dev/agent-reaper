# CLI Contract (F01)

Binary: `agent-reaper`. Global flags precede or follow the subcommand.

| Global flag | Meaning |
| --- | --- |
| `--policy <path>` | policy file (default `$XDG_CONFIG_HOME/agent-reaper/policy.toml` or `~/.config/agent-reaper/policy.toml`) |
| `--json` | machine-readable output (schema v1) |
| `--no-color` | plain output |
| `--version`, `version` | print version, commit, build date |

## `agent-reaper scan [--all] [--sample <dur>] [--verdict <v>[,<v>...]]`

- Lists agent-related processes; `--all` includes `not-agent`.
- `--sample` overrides the policy sampling window (0 disables sampling ⇒ activity unknown).
- Table columns: PID, HARNESS, ROLE, OWNER, LINEAGE (attached/detached), ACTIVITY
  (busy/idle/unknown), RSS, AGE, VERDICT, REASON.
- Footer: counts per verdict; policy source (`defaults` or path); active overrides banner.
- JSON: `contracts/scan-output.schema.json`.

## `agent-reaper explain <pid> [--sample <dur>]`

- Identity, ancestry chain (pid, short name, harness/role), redacted argv, env key count,
  verdict, decisive reason, evidence (supports/blocks), missing evidence, protection.
- If `<pid>` is not present: exit 3, message `process <pid> not found (gone)`.
- If identity changed during collection: exit 3, message `process <pid> changed identity
  during inspection`.

## `agent-reaper doctor`

- One line per capability: `available | partial | unavailable`, name, reason.
- Capabilities: `process-table`, `own-process-details`, `other-user-details`,
  `activity-sampling`, `service-manager`, `privacy-protected-folders`, `policy-file`,
  `config-dir`, `state-dir`, `helper:<name>` (ps, launchctl, lsof, git, docker, tmux),
  `platform`.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | success |
| 1 | runtime error (collection failed entirely) |
| 2 | usage error (bad flags/arguments) |
| 3 | explain target not found / identity changed |
| 4 | policy invalid or unreadable |

## Read-only guarantee

No command in this contract sends signals, writes/deletes files, changes Git state, or
opens network connections. External helpers invoked: `ps` and `launchctl list` (darwin),
each with fixed argv and a 5 s timeout.
