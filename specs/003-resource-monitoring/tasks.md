---

description: "Task list for F03 host resource and growth monitoring"
---

# Tasks: Host Resource and Growth Monitoring

**Input**: Design documents from `/specs/003-resource-monitoring/`

**Prerequisites**:

- plan.md
- spec.md
- research.md
- data-model.md
- contracts/cli.md
- contracts/policy.md
- quickstart.md

**Tests**: Required. Constitution IX makes test-first safety non-negotiable. For every safety
requirement (FR-001…FR-004, FR-011, FR-016, FR-026…FR-030, FR-034…FR-036) and hazard (H16, H25,
H26), a failing behavioural test task comes before its implementation task.

**Organization**: Phases follow the delivery increments in plan.md (A → B → C). Inside each
increment, phases are grouped by user story:

| Story | Scope |
| --- | --- |
| US1 | `status` |
| US2 | `watch`, history and alerts |
| US3 | growth |
| US4 | agents |
| US5 | probe |
| US6 | kernel zone |

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependencies on incomplete tasks).
- **[Story]**: user story from spec.md (US1–US6).

## Safety rules for every task

- Tests use only:
  - a temporary `--state-dir` (mode 0700);
  - a temporary policy file;
  - temporary fixture directories;
  - fixture processes started by the test;
  - local HTTP fixtures bound to `127.0.0.1` on an ephemeral port.
- Never point `watch` at the real state directory. Never configure a probe to a real gateway.
- Increment A contains no `net` import, no agent view, no growth code and no probe code. The
  probe's address validation lands in the same PR as its client (increment C).

---

# Increment A — Host metrics, alert state, history, `status` and `watch` (PR 1)

## Phase 1: Setup

- [x] T001 Add static guards in `test/lint/monitor_test.go`. The existing
  `TestNoNetworkImports` in `test/lint/nosignal_test.go` keeps banning every `net` import in
  increment A. Increment C (T052) amends it for `probe.go` and the policy URL parser.
  - inside `internal/monitor/`, `internal/alert/` and `internal/history/`, only
    `internal/history/prune.go` may call `os.Remove`, `os.RemoveAll`, `unix.Unlink`,
    `unix.Unlinkat` or `syscall.Unlink`;
  - those packages call no rename (`os.Rename`, `unix.Rename*`) or truncate (`os.Truncate`,
    `(*os.File).Truncate`, `unix.Ftruncate`).

  - no product file contains a desktop or OS notification invocation (`osascript`,
    `terminal-notifier`, `display notification`) (H25, FR-003).

  Reuse the parser helpers in `test/lint/nosignal_test.go`. The guards pass on the empty
  packages and fail on a planted violation in a self-test.
- [x] T002 [P] Create package docs:
  - `internal/monitor/doc.go`;
  - `internal/alert/doc.go`;
  - `internal/history/doc.go` (state the write and delete scope of each).

  In `specs/002-process-cleanup/contracts/policy.md` line 47, correct the sentence: the
  fingerprint covers cleanup, protection, sampling and override settings, and `[monitor]` is
  excluded (research R13).

## Phase 2: Foundational (blocks every story)

- [x] T003 [P] Write failing tests in `internal/policy/monitor_test.go`. Cover:
  - `[monitor]` defaults, every bound in `contracts/policy.md`, and `warning`/`critical`
    ordering;
  - unknown keys rejected, including growth, openclaw and kernel-zone keys, which are unknown in
    this increment;
  - `[[monitor.filesystem]]` path rules: `~/` expansion, a `..` path rejected, relative paths
    rejected;
  - `max_gap ≤ persistence` (both keys are in increment A);
  - per-filesystem `free_bytes_warning`, `free_bytes_critical` and `fill_rate_warning` bounds
    (1 MiB to 2^53) and ordering;
  - a regression: changing any `[monitor]` key leaves `Policy.Fingerprint()` unchanged.
- [x] T004 Implement `internal/policy/monitor.go`: the strict `[monitor]` loader, defaults and
  bounds. Build alert rules from the thresholds, per `data-model.md` AlertRule.subject_kind,
  AlertRule.direction, AlertRule.warning, AlertRule.critical, AlertRule.margin,
  AlertRule.clear_samples and AlertRule.cooldown. Wire them into `Parse` in
  `internal/policy/policy.go` without adding `Monitor` to the fingerprint document in
  `internal/policy/cleanup.go`.
- [x] T005 [P] Write failing tests in `internal/proc/helper_darwin_test.go` for
  `RunTrustedHelper`:
  - the allowlist gains `vm_stat` (`/usr/bin/vm_stat`) and `iostat` (`/usr/sbin/iostat`) only;
  - a name outside the allowlist is refused;
  - an output cap overflow gives `output too large`;
  - on timeout, only the helper child is stopped, and the error says time limit;
  - `LC_ALL=C` is set.
- [x] T006 Implement `RunTrustedHelper(ctx, name, timeout, maxOutput, args...)` and the allowlist
  entries in `internal/proc/helper_darwin.go`, plus the non-darwin stub in
  `internal/proc/helper_other.go`, which returns unavailable. The existing `test/lint` exec
  allowlist must stay unchanged.
- [x] T007 [P] Write failing table tests in `internal/alert/alert_test.go`. Cover:
  - enter a worse tier on one sample;
  - recovery:
    - higher-is-worse below threshold − margin;
    - lower-is-worse above threshold + margin;
    - categorical recovers when the category improves;
    - compound recovers with margins on each component;
    - recovery needs `clear_samples` consecutive samples, and resets otherwise;
    - critical steps down to warning unless the value also meets the warning recovery
      condition, in which case it goes to ok;
  - unreadable keeps the tier and shows `unknown`, with one availability event per kind per
    cooldown;
  - cooldown suppression:
    - a repeat move to the same or a lower worse tier is suppressed;
    - a rise above the highest tier reported within the cooldown is never suppressed;
    - a recovery event inherits the suppression of the entry it pairs with (`entry_suppressed`);
  - stale state (another boot, or age > max(max_gap, 2 × interval)) evaluates afresh, with the
    stale flag set;
  - vanished subjects are dropped;
  - the oscillating series from SC-005 yields exactly one warning transition.
- [x] T008 Implement `internal/alert/rules.go` and `internal/alert/alert.go`:
  - the pure `Evaluate(rules, prev, observations, now, recorded)`, as in research R7;
  - fields per `data-model.md` AlertState.tier, AlertState.readable, AlertState.since,
    AlertState.recovery, AlertState.reported_tier, AlertState.reported_at,
    AlertState.entry_suppressed, AlertState.unreadable_at and AlertState.readable_at;
  - AlertEvent.time, AlertEvent.subject, AlertEvent.kind, AlertEvent.from, AlertEvent.to,
    AlertEvent.value, AlertEvent.threshold and AlertEvent.suppressed;
  - the overall state per FR-017. A retained tier counts towards the overall state while its
    subject is unreadable.
- [x] T009 [P] Write failing tests in `internal/history/history_test.go`:
  - **Append**: appends complete lines. A new segment starts on a UTC day change, past 4 MiB, or
    when the tail is unterminated (crash guard).
  - **Reading**:
    - the incomplete final line of the newest segment is "in progress"; elsewhere an incomplete
      line is "damaged";
    - lines over 1 MiB, unparsable lines and future-dated records are skipped and counted;
    - the latest-state read scans back from the tail and across segments.
  - **Open checks**: refuse a symlinked `samples/`, a symlinked segment, wrong owner or mode, a
    non-regular file, and a segment with more than one hard link. Hard-link a segment name to an
    outside sentinel file; the sentinel is neither modified nor deleted. The result is an error
    and nothing is written.
  - **Boot consistency**: records whose boot identity is inconsistent with their neighbours are
    skipped and counted.
  - **Prune**:
    - retention is decided by the date in the segment name;
    - the size cap deletes sample segments oldest first;
    - pruning never deletes the newest segment, segments whose UTC day ended less than 48 h
      ago, `g-` segments (by size cap), or names outside `^[sg]-\d{8}-\d{4}\.jsonl$`;
    - neighbouring files survive: a planted `audit.jsonl`, a `plans/` file, a `lock` and a
      sentinel outside the state directory;
    - a matching name that is a symlink or a directory is never deleted;
    - at most 64 unlinks happen per call;
    - an unmet cap is reported.
  - **Static**: no rename, truncate or rewrite calls (the T001 guard).
- [x] T010 Implement the history package:
  - `internal/history/store.go`: open `samples/` relative to the validated state directory with
    `O_DIRECTORY|O_NOFOLLOW`, plus the owner and mode checks;
  - `internal/history/segment.go`: `openat` with `O_APPEND|O_CREAT|O_NOFOLLOW` and mode 0600, an
    `fstat` check, single-write records, `fsync`, and rollover;
  - `internal/history/read.go`;
  - `internal/history/prune.go`: `fstatat` with `AT_SYMLINK_NOFOLLOW`, then `unlinkat`. This is
    the only deleting file.

  Records follow `data-model.md` History record (sample series) fields v, type, interval,
  sample, events, state and boot, and the "Files" layout.
- [x] T011 [P] Write failing golden-input tests in `internal/monitor/parse_test.go`. Inputs:
  - `vm_stat` output (16 KiB and 4 KiB page headers);
  - `iostat -n 0 -c 2 -w 1` output;
  - `struct xsw_usage`, `struct loadavg` and `struct timeval` byte layouts;
  - `/proc/loadavg`, `/proc/stat` pairs, `/proc/meminfo`, `/proc/vmstat` and
    `/proc/sys/fs/file-nr`.

  Truncated or garbled input gives a parse error, never zero.
- [x] T012 Implement `internal/monitor/model.go` and `internal/monitor/parse.go`:
  - `data-model.md` Value.value, Value.availability and Value.reason;
  - Sample.time, Sample.boot, Sample.platform, Sample.cpus, Sample.load, Sample.cpu_use,
    Sample.memory, Sample.swap, Sample.filesystems, Sample.open_files, Sample.overrun and
    Sample.budget_reasons;
  - the parsers from T011.

---

## Phase 3: User Story 1 — See current host pressure at a glance (P1) 🎯 MVP

**Goal**: `status` renders host metrics with alert states and writes nothing.

**Independent test**: e2e T019 (read-only snapshot and live render).

- [x] T013 [P] [US1] Write failing tests in `internal/monitor/collector_test.go`, with injected
  sources:
  - each source missing, denied or garbled ⇒ `unavailable` with a specific reason and alert
    state `unknown`, never `ok` (SC-004);
  - Linux pressure, compressor and wired are `not applicable` with a platform reason;
  - when the sample budget expires, pending metrics are `unavailable` ("time budget") and the
    overrun is reported (FR-039);
  - the default filesystem is home; extra filesystems are added; an absent extra path is
    `unavailable`.
- [x] T014 [US1] Implement the `HostCollector` interface and the platform collectors:
  - interface and budget in `internal/monitor/collector.go`;
  - `internal/monitor/host_darwin.go`: sysctls per research R1, plus `vm_stat` and `iostat`
    through `RunTrustedHelper`;
  - `internal/monitor/host_linux.go`: per research R5;
  - statfs and open files per research R4, with the boot identity.
- [x] T015 [P] [US1] Write failing tests in `internal/monitor/derived_test.go`:
  - fill rate within ±5% for a known series (SC-007);
  - "not filling" when available grows;
  - `insufficient_history` without a sample at least `rate_window/3` old;
  - swap-outs grew only within the same boot;
  - samples with backwards clocks or future dates are ignored, so rates are never negative or
    infinite.
- [x] T016 [US1] Implement `internal/monitor/derived.go` per data-model.md "Derived".
- [x] T017 [P] [US1] Write failing tests in `internal/monitor/observe_test.go`:
  - mapping a Sample and its Derived values to alert observations reproduces every host row of
    the FR-018 default table, including the swap compound and the swap edge case (≤ 50% used is
    `ok` even with neither signal readable; above that with neither readable is `unknown`);
  - `not applicable` and `insufficient history` values are excluded from the overall state.
- [x] T018 [US1] Implement `internal/monitor/observe.go`, using the subject keys from
  data-model.md "Subject key": `load`, `memory.available`, `memory.pressure`, `swap`,
  `memory.wired`, `open_files`, `fs.free:<key>` (including absolute free-bytes thresholds),
  `fs.ttf:<key>` and `fs.rate:<key>`.
- [x] T019 [P] [US1] Write failing e2e tests in `test/e2e/status_test.go`, against the built
  binary:
  - `TestStatusReadOnly`:
    - set up a state directory pre-populated with history, plus a sentinel tree;
    - take before/after snapshots of path, mode, size and mtime;
    - assert no `lock` file is created;
    - a fixture `log-signals` process stays alive with an empty log;
    - exit code 0;
    - the same assertions apply to `doctor`.
  - `TestStatusLiveRender`: within 5 s, every metric `doctor` reports as available has a value,
    and the state directory stays empty.
  - `TestStatusJSON`: schema `v: 1`, base units, availability and reasons, `recorded: false`.
    With a policy that sets non-default monitoring values, they are listed under
    `settings.non_default` (FR-043).
- [x] T020 [US1] Implement the text and JSON status renderer in `internal/report/status.go`
  (`contracts/cli.md` layout). Values are redacted and display-sanitized. The history line
  states that `status` never records.
- [x] T021 [US1] Implement the `status` command in `internal/cli/monitor.go`, with dispatch and
  usage in `internal/cli/cli.go`:
  - collect;
  - read history through `history.Reader` without the lock (absent or failing history is shown
    as unavailable with its reason);
  - derive;
  - evaluate against the latest recorded state without persisting, labelling stale state;
  - render.

  It never calls `state.Open` with create, and never takes the lock.

---

## Phase 4: User Story 2 — Record history with `watch` and stable alert states (P1)

**Goal**: `watch` samples, records append-only history, and keeps alert state.

**Independent test**: e2e T022 and T026.

- [x] T022 [P] [US2] Write failing e2e tests in `test/e2e/watch_test.go`:
  - `TestWatchRecordsAndInterrupt`:
    - `--interval 10s --count 3` records exactly 3 `s-` records in about 20 s and exits 0. No
      hidden test-only interval override exists;
    - SIGINT during the wait, and separately during sampling (while `iostat` is running), gives
      exit 0 within 1 s, no partial line accepted by a reader, and no surviving child;
    - samples start on interval boundaries: the record timestamps are spaced by the interval
      (±1 s);
    - a `log-signals` fixture process stays alive with an empty log.
  - `TestWatchLockBusy`: the lock is held by a test helper process; output shows
    `not recorded`; no new record; exit 0.
  - `TestWatchWriteScope`: the only changes are `samples/` created or appended, and a planted
    expired segment deleted. A planted non-matching file and a symlink named like a segment
    survive.
- [x] T023 [P] [US2] Write failing tests in `internal/monitor/recorder_test.go`:
  - the recording step takes the lock without waiting, re-reads the latest state under it,
    evaluates, appends, prunes and releases;
  - two concurrent recorders on one state directory with a real flock produce no duplicated
    events and no lost recovery counts;
  - lock busy ⇒ not recorded, with no state change;
  - history check failure ⇒ not recorded, with the reason and no write.
- [x] T024 [US2] Implement `internal/monitor/recorder.go` (research R9).
- [x] T025 [US2] Implement the `watch` command in `internal/cli/monitor.go`, with a renderer in
  `internal/report/watch.go`:
  - `--interval` (10s to 1h) and `--count` (1 to 1,000,000) bounds; usage errors on other
    commands;
  - update the `state.ErrBusy` message in `internal/state/lock.go` to name any agent-reaper
    command, not only plan or apply;
  - `signal.NotifyContext` for interrupt;
  - the next sample starts at the next interval boundary after the previous one finished;
  - `state.Open` creates only the default location;
  - text lines and JSON lines per `contracts/cli.md`, with events marked `(suppressed)`.
- [x] T026 [P] [US2] Write e2e tests in `test/e2e/monitor_safety_test.go`, before T025 is
  complete:
  - `TestNoNetworkByDefault`:
    - a `127.0.0.1` listener fixture receives 0 connections during `status` and
      `watch --count 2`;
    - on darwin, `lsof -a -i -p <watch pid>` (test-side, trusted path) shows no sockets.
  - `TestMonitorRedaction` (host part): planted secret-shaped strings appear in no output or
    history file. Plant them in a filesystem path under a temporary home, and in `--state-dir`
    path components.
  - `TestNoDesktopNotification` (H25): with every metric forced into `critical` by a policy with
    extreme thresholds, `watch --count 1` starts no process other than trusted helpers. Check
    the darwin process listing of the `watch` children during the run.

---

## Phase 5: Increment A polish

- [x] T027 [P] Write failing tests in `internal/doctor/monitor_test.go`:
  - checks `monitor-metrics`, `monitor-helper:vm_stat` and `monitor-helper:iostat` (darwin), and
    `monitor-history`, each reporting availability with a reason;
  - `doctor` writes nothing, so the state-directory snapshot is unchanged.
- [x] T028 Implement the monitoring checks in `internal/doctor/monitor.go`, with wiring in
  `internal/doctor/doctor.go`.
- [x] T029 [P] Document `status` and `watch` in `README.md`: read-only, history location,
  retention, no network by default, and the Principle I note.
- [x] T030 Increment A verification:
  - run `gofmt -l .`, `go vet ./...`, `staticcheck ./...` (darwin and `GOOS=linux`),
    `go test -race -count=1 ./...`, and the cross builds for darwin/arm64, darwin/amd64 and
    linux/amd64;
  - record the results and safety evidence in `specs/003-resource-monitoring/verification.md`
    under "Increment A".

---

# Increment B — Agent-process resources and kernel-zone counter (PR 2)

## Phase 6: User Story 4 — See which agent processes consume resources (P2)

**Goal**: attribute resource use to harnesses, and flag runaways without acting.

**Independent test**: e2e T038.

- [x] T031 [P] [US4] Write failing tests in `internal/testfixture/testfixture_test.go` for new
  fixture modes:
  - `files N` holds N open file descriptors on temporary files;
  - `alloc N` touches N MiB of resident memory.

  Both run until signalled and support `log-signals`. As built, the modes take `--n N`
  and `--ready <path>` (created once the resources are held), and the descriptors are on
  unlinked temporary files, so nothing remains after the fixture exits.
- [x] T032 [US4] Implement modes `files` and `alloc` in `internal/testfixture/fixture/main.go`,
  with helpers in `internal/testfixture/testfixture.go`.
- [x] T033 [P] [US4] Write failing tests in `internal/monitor/agents_test.go`, with fake
  snapshots and classification:
  - per-harness process, session and RSS totals (`data-model.md` AgentView.harnesses);
  - top lists ordered by RSS, CPU and open files, sized by `monitor.top`;
  - open-file counting capped at `fd_cap`, largest RSS first; the rest are `not measured`;
    unreadable counts are `unavailable`, never 0;
  - `rss` and `open_files` flags at `cleanup.runaway` thresholds;
  - suggestions:
    - a runaway candidate (IgnoreActivity pass) gets the exact `plan --runaway <pid>` text,
      `mode_permits` and the re-check note;
    - a protected process gets harness-controls text and no plan command;
    - any other process gets the not-candidate reason and no command;
  - no plan file and no ledger record are written: the state-directory snapshot is unchanged.
- [x] T034 [US4] Implement `internal/monitor/agents.go`:
  - reuse `proc` collection, `classify.Classify` (normal pass), `classify.ClassifyWith(s, pol,
    classify.Options{IgnoreActivity: true})` (candidate pass) and `proc.OpenFiles`;
  - fields per `data-model.md` AgentView.harnesses, AgentView.top_rss, AgentView.top_cpu,
    AgentView.top_files, AgentView.entries and AgentView.files_measured;
  - AgentEntry.identity, AgentEntry.name, AgentEntry.harness, AgentEntry.role,
    AgentEntry.protected, AgentEntry.rss, AgentEntry.cpu_cores, AgentEntry.open_files,
    AgentEntry.flags, AgentEntry.candidate, AgentEntry.candidate_reason, AgentEntry.suggestion
    and AgentEntry.mode_permits;
  - Sample.agents;
  - no argv and no environment.

  As built: the view is an `agents` group of the host collector's time budget
  (`AgentCollector`), wired in `internal/cli/monitor.go`. Choices the spec left open are in
  DR-016.
- [x] T035 [P] [US4] Write failing tests in `internal/monitor/persist_test.go`:
  - `persistent_high_cpu` only when recorded samples of the same identity span `persistence`,
    with every sample over the threshold and no gap greater than `max_gap`;
  - a gap breaks the streak;
  - PID reuse (a new start time) resets it;
  - absence from a recorded sample whose agent view was available counts as below the threshold;
  - otherwise the flag is `high_cpu`.
- [x] T036 [US4] Implement persistence in `internal/monitor/derived.go`. Add agent subjects
  (`agent:<pid>:<start>`) to `internal/monitor/observe.go`. In `internal/monitor/recorder.go`,
  record only the data-model.md "Recorded agent entry" projection (FR-024).

  As built: `PersistentHighCPU` is in `derived.go` and is applied in `Evaluate`
  (`internal/monitor/run.go`). The projection is tested in `recorder_test.go`, and recorded
  agent values are validated on read (`record.go`).
- [x] T037 [US4] Render the agent section in text and JSON, in `internal/report/status.go` and
  `internal/report/watch.go`.

  As built: both renderers are in `internal/report/status.go` (there is no `watch.go`), with
  tests in `internal/report/status_test.go`.
- [x] T038 [P] [US4] Write e2e test `TestAgentViewFlags` in `test/e2e/agents_test.go`:
  - fixture processes `files`, `alloc` and `hog`, orphaned so they are runaway candidates, plus
    one with a live parent (not a candidate);
  - a policy lowering `cleanup.runaway` thresholds;
  - check correct flags, suggestion only for candidates, mode text for the default `report`;
  - after `status`, no `plans/` directory and no `audit.jsonl` exist;
  - every signal log is empty;
  - redaction (SC-008, agents): a fixture whose argv and executable path carry planted
    secret-shaped strings never shows them in `status`, `status --json`, `watch` output or
    history.

  Write this test before T037.

  As built: the live-parent fixture is classified `protected` (harness-supervised) rather than
  `not_candidate`; the test accepts either and requires no plan command. The idle `files` and
  `alloc` orphans are orphan candidates, which F02 plans in the `orphans` category, so they get
  no `--runaway` command; the busy `hog` fixture (80 MiB) is the flagged runaway candidate. The H25 test
  (`TestNoDesktopNotification`) now allows the agent view's trusted read-only helpers
  (`ps`, `launchctl`, `lsof`) and `zprint`.

## Phase 7: User Story 6 — Kernel memory counters with honest labelling (P3)

**Goal**: show the kernel-zone counter and rate, labelled as an unverified hypothesis.

**Independent test**: T039 and T041.

- [x] T039 [P] [US6] Write failing tests in `internal/monitor/kzone_test.go`:
  - `zprint kalloc.1024` golden input: the larger of the `data.kalloc.1024` and
    `data_shared.kalloc.1024` in-use counts;
  - neither row present ⇒ `unavailable` "zone not present", never 0;
  - a rate across the same boot only; a falling count ⇒ `insufficient_history`;
  - with default policy, the alert state is `not_applicable`; with configured
    `kernel_zone_count_warning` or `kernel_zone_rate_warning` (bounds 1 to 2^53), the alert is
    evaluated;
  - the rendered text and JSON carry the "unverified upstream hypothesis — not a diagnosis"
    label, and contain no "restart" or "reboot" advice (H26; written before T040 and T041).
- [x] T040 [US6] Implement the kernel-zone counter:
  - `internal/monitor/kzone_darwin.go`, with a stub in `internal/monitor/kzone_other.go`
    returning `not_applicable`;
  - add `zprint` (`/usr/bin/zprint`) to the allowlist in `internal/proc/helper_darwin.go`;
  - add the `monitor-helper:zprint` doctor check in `internal/doctor/monitor.go`, with its test
    in `internal/doctor/monitor_test.go` (FR-042);
  - add the optional threshold keys to `internal/policy/monitor.go`, with tests in
    `internal/policy/monitor_test.go`;
  - the kernel-zone rate in `internal/monitor/derived.go`;
  - fields per `data-model.md` Sample.kernel_zone.

  As built: the counter is a `kernel_zone` budget group in `internal/monitor/collector.go`, with
  the parser in `internal/monitor/parse.go`. Linux returns `not_applicable` from the same group,
  so there are no separate `kzone_darwin.go`/`kzone_other.go` files.
- [x] T041 [US6] Render the kernel-zone line in `internal/report/status.go`. Add a test in
  `internal/report/status_test.go` asserting:
  - the "unverified upstream hypothesis — not a diagnosis" label is present in text and JSON;
  - no output contains "restart" or "reboot" advice.
- [x] T042 Increment B verification: the same commands as T030. Record the results in
  `specs/003-resource-monitoring/verification.md` under "Increment B".

---

# Increment C — Growth targets and the loopback OpenClaw probe (PR 3)

## Phase 8: User Story 3 — Detect growth of configured directories (P2)

**Goal**: measure configured directories safely, and alert on growth.

**Independent test**: e2e T049.

- [x] T043 [P] [US3] Write failing tests in `internal/policy/monitor_test.go` for
  `[[monitor.growth]]` and the growth keys:
  - label uniqueness and pattern `[A-Za-z0-9._-]{1,64}`;
  - path rules;
  - single-component pattern syntax: `*` is the only wildcard, and `?`, `[` and `\` are
    rejected;
  - `alert_gib` bounds;
  - `growth_interval`, `growth_timeout` and `growers` bounds;
  - no default targets.
- [x] T044 [US3] Implement the growth policy keys in `internal/policy/monitor.go`, per
  `data-model.md` GrowthTarget.label, GrowthTarget.path, GrowthTarget.pattern and
  GrowthTarget.alert_size.
- [x] T045 [P] [US3] Write failing walker tests in `internal/monitor/growth_test.go`:
  - allocated size within ±1% of the fixture's known blocks;
  - a hard link is counted once;
  - a symlink root gives `error` and is not followed;
  - a symlink inside the tree is not followed;
  - a symlinked subdirectory matched by a pattern is skipped;
  - another device is skipped (when a second filesystem is available to the test; otherwise
    the test is skipped with a reason);
  - an unreadable subdirectory gives `denied` (never a partial size);
  - a missing root gives `absent`;
  - a deadline gives `timeout`;
  - entries vanishing mid-walk are tolerated;
  - no regular file is ever opened.
  As built: other-filesystem exclusion is proven through the walker's stat seam
  (`TestGrowthOtherDeviceSkipped`); `TestGrowthOtherDeviceReal` runs only when
  `AGENT_REAPER_TEST_MOUNT` names a disposable tree with a mount point, and is otherwise skipped
  with that reason. Added: a directory swapped for a symlink mid-walk is not followed.
- [x] T046 [US3] Implement the walker in `internal/monitor/growth.go` (research R10), with
  display-sanitized labels and subdirectory names.
- [x] T047 [P] [US3] Write failing tests:
  - in `internal/monitor/growth_sched_test.go`:
    - targets become due by `growth_interval`;
    - they are measured oldest first, one at a time, by a goroutine that never delays the
      sampling tick;
    - a measurement in progress at stop is abandoned and not recorded;
    - the baseline is the newest measurement at least 24 h old, else the oldest at least 3 h
      old, else `insufficient_history`;
    - a changed path or pattern (`def` hash) starts a fresh baseline;
    - the top growers are listed;
  - in `internal/history/history_test.go`: `g-` segments are appended in the same recording step
    and are pruned by retention only.
  As built: the same-step append is `TestRecorderAppendsGrowthWithSample`
  (`internal/monitor/growth_sched_test.go`), since the recorder owns the locked step; retention-only
  pruning of `g-` segments was already covered by `TestPruneRetentionAndCap` in
  `internal/history/history_test.go`.
- [x] T048 [US3] Implement growth scheduling, recording and display:
  - the scheduler and baselines in `internal/monitor/growth_sched.go`;
  - the growth series in `internal/history/segment.go`, with records per `data-model.md` Growth
    record.v, Growth record.type, Growth record.time, Growth record.label, Growth record.subdir,
    Growth record.def, Growth record.size, Growth record.status and Growth record.duration;
  - growth observations in `internal/monitor/observe.go`;
  - draining results in `internal/monitor/recorder.go`;
  - display of the last values and ages in `internal/report/status.go` and
    `internal/report/watch.go`;
  - `status` never walks.
- [x] T049 [P] [US3] Write e2e tests in `test/e2e/growth_test.go`:
  - `TestGrowthFixture`: seed history with a baseline 25 h old through recorded `g-` lines
    written by a test helper in the history format; grow the fixture by more than its alert
    size; run `watch --count 1`; then `status` shows `warning` with a correct delta.
  - `TestWatchGrowthConcurrent`: a slow target (deep fixture tree, short `growth_timeout`) does
    not delay samples beyond the interval.
  - `TestGrowthRedaction`: a target label and subdirectory name carrying planted secret-shaped
    strings and terminal escape sequences are redacted and sanitized in output and history
    (SC-008, FR-044).
  As built: `TestGrowthFixture` runs `watch --count 2` (the measurement runs beside sampling and
  is recorded with the next recorded sample), and its fixture includes a symlink to a larger
  outside tree that must not count.

## Phase 9: User Story 5 — Optional OpenClaw gateway health (P3)

**Goal**: an opt-in loopback health probe with strict address rules.

**Independent test**: e2e T053.

- [x] T050 [P] [US5] Write failing tests in `internal/policy/monitor_test.go` for
  `[monitor.openclaw]`. Reject:
  - `https`;
  - a non-loopback host (including `127.0.0.2`, `0.0.0.0`, a hostname or an IPv4-mapped form);
  - a missing port;
  - userinfo (the error must not contain it);
  - a query or fragment;
  - a path other than `/healthz` or `/readyz`;
  - a timeout outside 100 ms to 10 s.

  Accept `localhost`, which is rewritten to `127.0.0.1` without name resolution.
- [x] T051 [P] [US5] Write failing tests in `internal/monitor/probe_test.go`, against a local
  `httptest` server on `127.0.0.1`:
  - a 2xx response is `ok`, with latency;
  - a 500 response is `critical`;
  - a timeout is `critical`;
  - a refused connection (a closed port) is `critical`;
  - a redirect is not followed and is `critical`;
  - a 10 MiB body reads at most 4 KiB;
  - the server sees no `Authorization` or `Cookie` header;
  - `HTTP_PROXY`/`http_proxy` in the environment are ignored;
  - the dial guard refuses non-loopback addresses.
- [x] T052 [US5] Implement the probe:
  - address validation in `internal/policy/monitor.go`, using `net/url` and `net/netip` (parsing
    only);
  - the client in `internal/monitor/probe.go` (research R11);
  - amend `TestNoNetworkImports` in `test/lint/nosignal_test.go` to allow `net` and `net/http`
    only in `internal/monitor/probe.go`, and `net/url` and `net/netip` only in
    `internal/policy/monitor.go`. A self-test proves any other file is still rejected;
  - wiring into `status` and `watch` sampling;
  - fields per `data-model.md` ProbeResult.address, ProbeResult.outcome,
    ProbeResult.http_status, ProbeResult.latency and ProbeResult.reason, plus Sample.probe;
  - history records only outcome, status, latency and the reason category;
  - the output line naming the address and timeout, in `internal/report/status.go`;
  - history stores no body.
- [x] T053 [P] [US5] Write e2e test `TestProbeFixture` in `test/e2e/probe_test.go`:
  - a local fixture server covers each outcome;
  - an invalid address in the policy gives exit 4 and the server receives 0 requests;
  - with the probe removed, `TestNoNetworkByDefault` still holds;
  - the output line names the address and timeout;
  - history contains no body, no address and no free-form error text;
  - planted secret-shaped text in a response body never appears in output or history (SC-008).
  As built: the invalid-address cases are `TestProbeInvalidAddressRefused` (exit 4 for `status`
  and `watch`, no credential echo, 0 requests).

## Phase 10: Increment C polish

- [x] T054 [P] Write tests, then the implementation, for the doctor checks `monitor-growth` and
  `monitor-probe` (not contacted), in `internal/doctor/monitor_test.go` and
  `internal/doctor/monitor.go`. Document growth targets and the probe in `README.md`.
- [x] T055 Increment C verification: the same commands as T030. Record the results in
  `specs/003-resource-monitoring/verification.md` under "Increment C".

---

# Aggregate whole-feature acceptance (after A, B and C are merged)

- [x] T056 On merged `main`, run:
  - full CI on the merge commit;
  - the quickstart table on macOS;
  - the SC-001…SC-010 walk, with evidence;
  - a read-only live `status` with default policy and an empty temporary `--state-dir`: it
    renders within 5 s and the directory stays empty;
  - `watch --count 2` with a temporary state directory, recording 2 records.

  Record the results in `specs/003-resource-monitoring/verification.md`. Only then close issue
  #3.

  Reopened 2026-12-04: the first walk was not run from a checkout with recorded clean-build
  provenance, and a clean rerun on `4c80ef8` failed `go test -race` (verification.md, "Clean
  rerun"). Passed on a clean checkout of `b6a5119` after the fixes in PR #32 (verification.md,
  "Clean aggregate acceptance").

---

## Delivery Breakdown (mirrors plan.md)

| Increment | PR | Base | Tasks | Requirements | Independent acceptance | Rollback |
| --- | --- | --- | --- | --- | --- | --- |
| A — host metrics, alerts, history, `status`/`watch` | 1 | `main` @ 68e9fa6 or later | T001–T030 | FR-001…FR-008, FR-010, FR-011, FR-017…FR-030 (host subjects), FR-037…FR-044; SC-001…SC-005, SC-007, SC-008 (host), SC-010 | CI green on exact head; `status` writes nothing; `watch --count 3` records 3; no `net` import | revert PR 1; `samples/` inert |
| B — agent view, kernel zone | 2 | `main` after PR 1 | T031–T042 | FR-009, FR-012…FR-016, FR-018 (agents, kernel zone), FR-024 (agent data); SC-008 (agents), SC-009 | CI green on exact head; fixture runaways flagged; 0 plans, 0 signals | revert PR 2; records lose agent fields |
| C — growth, probe | 3 | `main` after PR 2 | T043–T055 | FR-031…FR-036, FR-018 (growth, gateway); SC-003 (probe), SC-006 | CI green on exact head; growth ±1%; probe outcomes; invalid addresses refused | revert PR 3; growth and probe keys fail closed |
| Aggregate | — | `main` after PR 3 | T056 | SC-001…SC-010 together | verification.md walk; then close #3 | n/a |

Each PR references #3 without a closing keyword. Each needs required CI on its exact head and an
independent full review loop before merge.

## Dependencies & Execution Order

- **Increment A**:
  - T001 and T002 come first.
  - Phase 2: each test precedes its implementation (T003→T004, T005→T006, T007→T008, T009→T010,
    T011→T012). The pairs are independent of each other, apart from T012, which T014 needs.
  - US1 (T013–T021) comes before US2 (T022–T026). US2 reuses the collectors, observations and
    renderer.
  - Inside US1 and US2, each [P] test task (T013, T015, T017, T019, T022, T023, T026) is written
    and failing before its implementation.
  - Polish (T027–T030) comes last.
- **Increment B** needs PR 1 merged:
  - T031→T032;
  - T033→T034 (needs T032 for the e2e);
  - T035→T036;
  - T038 is written before T037;
  - US6: T039→T040→T041;
  - then T042.
- **Increment C** needs PR 2 merged:
  - US3: T043→T044, T045→T046, T047→T048, then T049;
  - US5: T050 and T051 → T052 → T053;
  - then T054 and T055.
- T056 needs all three PRs merged.

## Parallel Examples

- Phase 2 test tasks in parallel: T003, T005, T007, T009, T011 (separate packages).
- US1: T013, T015, T017 and T019 in parallel, then the implementations in order.
- Increment B: T031, T033, T035 and T039 in parallel.
- Increment C: T043, T045, T047, T050 and T051 in parallel.

## Implementation Strategy

1. MVP = increment A through US1 (T001–T021): read-only host status.
2. Finish increment A (`watch`, history, alerts, doctor, guards) → PR 1 → CI and review → merge.
3. Increment B → PR 2 → CI and review → merge.
4. Increment C → PR 3 → CI and review → merge.
5. T056 aggregate acceptance → close #3.

## Follow-up #49

- [x] T057 Compare awake counters and test clock and identity boundaries (FR-045).
- [x] T058 Derive advisory capacity and test sustained demand and missing inputs (FR-046).
- [x] T059 Verify text, JSON, history isolation and source documentation (FR-045–046).
