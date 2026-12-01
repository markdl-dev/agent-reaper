# Process inventory

`scan` lists agent-related processes with a verdict (`protected`, `in-use`, `orphan-candidate`,
`unknown`, `not-agent`), and `explain <pid>` shows the evidence behind one verdict. Both are
read-only.

## Sub-features

- `scan-agents` lists agent-related processes and a verdict summary. Verify the summary with
  `--json`: the helper recounts it from the fixture rows. Text evidence keeps only the table
  header and fixture rows, because the text summary and footer count host-wide processes.
- `scan-all` (`--all`) adds every visible process.
- `scan-filter` (`--verdict <v>[,<v>...]`) limits the list to some verdicts.
- `scan-json` emits schema v1 JSON.
- `explain` shows recognition, lineage, activity, verdict, reason and evidence for one pid.
- `explain-missing` exits 3 for a pid that does not exist.

## How to get to it (user POV)

- `agent-reaper scan [--all] [--sample <dur>] [--verdict <v>] [--json]`
- `agent-reaper explain <pid> [--sample <dur>] [--json]`

## Driving it with verify-reaper

Preconditions:

- A launched run on macOS; fixtures `orphan`, `attached`, `daemon`, `text` and `mux` started 6 s
  ago. The verdicts below are the macOS expectations. On Linux, detached processes can be
  `unknown` because service-manager membership cannot be established. There, record the
  observed verdicts and the `explain` evidence as Linux results; they are not covered by these
  expectations and have not been verified by this map.

- **Verdicts.** Run `$V cli -- scan --json --policy @APPLY_POLICY@`. Exit 0. The stored output
  (reduced to fixture pids) shows `orphan` as `orphan-candidate`, `attached` and its parent as
  `in-use`, `daemon` as `unknown` (hermes/session) and `mux` as `protected` (tmux/multiplexer).
  `text` is absent because it is `not-agent`; `scan --all --json` lists it.
- **Default policy.** Run `$V cli -- scan --json`. The same `orphan` is `in-use`, because the
  default grace period has not passed.
- **Explain.** Run `$V cli -- explain <orphan pid> --policy @APPLY_POLICY@`. Exit 0. The text
  shows `Verdict: ORPHAN-CANDIDATE` and evidence lines such as `[detached]`, `[idle]`,
  `[past-grace]`, `[no-protection]`, ending with `read-only: no process was signalled and no
  file was changed.`
- **Missing pid.** Run `$V cli -- explain 999999`. Exit 3.
- **Read-only.** `$V state before` and `$V state after` around these commands are identical.

## Gotchas

- `scan` sees the whole host. The helper stores only lines and objects for this run's fixtures;
  never copy the raw host list into evidence.
- Argument values are redacted (`[REDACTED]`) in `explain`; assert on verdicts and evidence
  codes, not on argv.
- On Linux, detached processes are `unknown`, because service-manager membership cannot be
  established.
