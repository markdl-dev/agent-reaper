# Changelog

[VERSION](VERSION) tracks the development source. The default Makefile build
uses Git metadata for its version. The alpha entry covers source only.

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
