# Changelog

[VERSION](VERSION) tracks the development source. The default Makefile build
uses Git metadata for its version. The alpha entry covers source only.

## 0.1.0-alpha.8 - 2027-01-02

- `watch --timeline` records bounded local disk evidence. Pass the
  `alert_id` printed by watch to `timeline --incident` for allocation
  changes and readings after 5 and 15 minutes. On macOS, `timeline-task`
  lets a cooperating launcher supply task context for writable descriptor
  checks. A gap in any declared writer's scan leaves the frame unlinked.
  Each host frame keeps up to 64 devices, prioritizes rapid loss alerts
  and reports omitted devices and alerts.
- A timed-out directory can recover independently. Watch accepts
  `temp` and `worktree` scope labels and preserves v1 history compatibility.
- The binary includes SQLite for the optional timeline. Watch validates
  existing frames before pruning and refuses damaged state. Linux uses
  `statx` mount IDs to check the state lock and timeline files.

## 0.1.0-alpha.7 - 2027-01-02

- `status` and `watch` show CPU and memory changes during awake time and
  explain how many more one-core jobs might fit. They don't change limits.

## 0.1.0-alpha.6 - 2026-12-31

- `watch` reports losses above 2 GiB within 15 minutes at any free capacity.
  Text and JSON alerts include swap changes, gaps and an unattributed estimate.
- Watch gives each rapid loss alert an ID and checks for the complete
  sample after a write error. This prevents missed and repeated alerts
  when watchers alternate. Watch rejects duplicate filesystem keys.
- Optional `[[monitor.loss]]` entries measure directory changes within the
  sample budget. Reports keep overlapping counts separate.

## 0.1.0-alpha.5 - 2026-12-30

- Incremental sweeps now flag parent directories that change during descent
  and count failed lookups even when the page changes.
- A full set of stalled directory workers no longer blocks the final root
  check. Failed starts preserve the last pass for comparison.

## 0.1.0-alpha.4 - 2026-12-30

- Added opt-in JSON slices to `disk-sweep`. Operators can carry a private
  checkpoint between runs, pace reads and set directory deadlines.
  Reports separate this call's observations from historical totals and
  flag gaps. Ordinary sweeps are unchanged.

## 0.1.0-alpha.3 - 2026-12-30

- Added bounded native disk inventory, foreground scheduling and pressure triggers.
- Added in-memory operator review with explicit approval, acknowledgement and an
  independent rescan. Owner contact and automated cleanup remain disabled.

## 0.1.0-alpha.2 - 2026-12-30

- Added a read-only disk pressure preview in text and JSON. Follow-up remains manual.

## 0.1.0-alpha.1 - 2026-12-18

- Added a source version and marked the project as experimental alpha.
- Clarified the report-only default and the risk of stopping real processes.
