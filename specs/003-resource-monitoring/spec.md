# Feature Specification: Host Resource and Growth Monitoring

**Feature Branch**: `003-resource-monitoring`

**Created**: 2026-11-29

**Status**: Draft

**Input**: User description: "Roadmap F03 — Host resource and growth monitoring: an operator sees current and recent host pressure (load, CPU, memory pressure, compressor, swap, wired memory, disk free and fill rate, open-file usage of agent processes, configured directory growth, optional OpenClaw gateway health) with alert states, from `agent-reaper status` and `agent-reaper watch`, without any action being taken."

## Source Provenance

- Roadmap: `docs/spec-kit-feature-roadmap.md` § F03 (stable ID **F03**; parent GitHub issue #3;
  depends on F01, merged as `12d0f7e`). F02 is merged and issue #2 is closed. It supplies the
  reused state directory, state lock, policy file, runaway thresholds and candidate rules, and
  redaction.
- Product plan: `docs/plans/agent-reaper-product-plan.md`:
  - §4 D-16: state `samples/` history with retention, owner-only permissions.
  - §4 D-18: headless hosts get CLI status, not desktop-only alerts.
  - §4 D-19: OpenClaw is reached only through its stable read-only loopback health interface.
  - §7 SC-1: read-only by default.
  - §7 SC-7: network only through explicit configuration, bounded and visible.
  - §7 SC-8: no secrets in outputs.
- Upstream inventory: `docs/research/upstream-inventory.md`:
  - U02: read-only memory, open-file and session overview.
  - U07 detection part: open-file leak and runaway detection become alerts; termination stays
    with F02 plans.
  - U19: resource watch and disk tiers become monitoring and alert state, with no detached act.
  - U20: growth watch over configured targets.
  - U22: wired-memory and kernel-zone metrics. The "nested-shebang wired-memory leak" is shown
    only as an unverified upstream hypothesis.
  - U28 state part: alert state, no issue comments.
  - Hazards H16 (report modes provably non-mutating), H25 (no desktop-only alerts) and H26
    (unverified kernel-memory rationale).
  - §4: OpenClaw's unauthenticated loopback `GET /healthz` and `/readyz`.
- Upstream behaviour reference: research of the reviewed cc-reaper snapshot (2026-11-29). Its
  resource watch (`shell/resource-watch.sh`), growth watch (`shell/growth-watch.py`) and session
  diagnostics (`shell/claude-cleanup.sh`) shaped the metrics, baselines and alert shapes. Its
  author-machine absolute thresholds are not defaults (CC-9). Its detached reclaim, child
  killing and notifications are excluded.
- Cross-cutting constraints: roadmap CC-1…CC-12.
- Constitution: v1.2.0 (Principles I–X binding). This feature relies on the Principle I
  monitoring-history exception (PR #21, ADR 0002); see FR-001…FR-004 and the Assumptions.
- **Delivery note (advisory planning input, not a requirement):** constitution v1.1.0 and later permit
  this feature to ship through one or more independently safe PRs under parent issue #3. For
  example, host metrics, `status`, `watch` recording and alert state could come first, followed
  by growth targets, the agent-process view, the OpenClaw probe and kernel-zone counters. The
  whole feature is accepted on merged `main` with a real host `status` render and a growth
  fixture.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - See current host pressure at a glance (Priority: P1)

An operator of an always-on agent host runs `agent-reaper status`. They immediately see current
load, CPU use, available memory and kernel memory pressure, compressed memory, swap, wired
memory, disk free space and open-file usage. Each metric has an alert state, and there is an
overall state. `status` changes nothing at all: it signals nothing and writes, moves or deletes
no file.

**Why this priority**: This is the core value of the slice. An operator who sees pressure
building can act before agents fail or the host stalls.

**Independent Test**: Run `status` with a fixture policy and a fixture state directory. Check
that:

- every listed metric appears, either with a value and alert state, or as `unavailable` with a
  reason and alert state `unknown`;
- no process is signalled;
- no file anywhere is created, changed, moved or deleted, including inside the state directory.

**Acceptance Scenarios**:

1. **Given** a macOS host and default policy, **When** the operator runs `status`, **Then** the
   output shows:
   - load averages over 1, 5 and 15 minutes, relative to the CPU count;
   - CPU use;
   - available memory and its share of physical memory;
   - the kernel's memory-pressure level;
   - compressed memory;
   - swap used and total;
   - swap-out activity;
   - wired memory;
   - free space on each monitored filesystem;
   - host-wide open files against the system limit;
   - an alert state for each metric, and an overall alert state.
2. **Given** a metric whose source cannot be read (for example a missing helper, a permission
   denial or a parse failure), **When** `status` runs, **Then** that metric shows `unavailable`
   with the reason. Its alert state is `unknown`, never `ok`.
3. **Given** `status --json`, **When** it runs, **Then** the output contains:
   - a schema version;
   - for every metric: its value in base units (bytes, counts, ratios between 0 and 1, seconds),
     its availability and reason, and its alert state;
   - the overall state.
4. **Given** recorded history from earlier `watch` runs, **When** `status` runs, **Then** it
   also shows derived values computed from that history and the fresh sample, and the most
   recent recorded alert events. It records nothing itself.
5. **Given** a Linux host, **When** `status` runs, **Then** load, CPU, memory, swap, disk and
   open-file metrics are shown. Metrics with no Linux equivalent are `not applicable`, with a
   platform reason, and do not count towards the overall state.

---

### User Story 2 - Record history with `watch`, with stable alert states (Priority: P1)

An operator runs `agent-reaper watch` in a terminal or multiplexer pane. It samples at a fixed
interval and prints one compact line (or one JSON record) per sample, marking alert transitions.
It records each sample in a bounded local history. Alert states use hysteresis, and repeated
alert events have a cooldown. `watch` stops cleanly on interrupt or after a requested number of
samples. It stays in the foreground and installs nothing.

**Why this priority**: One sample is noisy. History is needed to tell a spike from a trend and
to compute fill rates, and it is the only place alert state lives. A later notifier (F08) would
spam without hysteresis and cooldown.

**Independent Test**:

- Run `watch --interval <short> --count 3` against a disposable state directory. It prints and
  records exactly three samples and exits 0.
- Its only writes are appended history records in the state directory. Its only deletions are
  its own expired history segments.
- Feed scripted metric series into the alert evaluator: oscillating, filling and gapped series.
  Tier transitions follow the hysteresis rules, and repeat events within the cooldown are marked
  suppressed.

**Acceptance Scenarios**:

1. **Given** `watch --count N`, **When** it runs, **Then** it takes N samples at the interval,
   prints each, records each, and exits 0.
2. **Given** an interrupt, **When** `watch` is sampling or waiting, **Then** it stops within one
   second, writes no partial record, leaves no child process running, and exits 0.
3. **Given** a value that crosses a warning threshold, **When** the sample is recorded, **Then**
   the subject enters `warning` immediately. The record includes an alert event with time,
   subject, previous and new tier, value and threshold.
4. **Given** a subject in `warning` whose value drops below the threshold but not past the
   recovery margin, **When** further samples are recorded, **Then** it stays in `warning`. It
   returns to a better tier only after the configured number of consecutive samples past the
   recovery margin.
5. **Given** a subject that re-enters a tier no higher than one already reported (without
   suppression) within its cooldown, **When** the transition is recorded, **Then** the event is
   marked suppressed. A transition to a tier higher than any reported within the cooldown is
   never suppressed.
6. **Given** disk-free samples spanning at least a third of the rate window, **When** a sample
   is taken, **Then** the fill rate and estimated time until the filesystem is full are shown.
   The time-to-full alert follows that estimate.
7. **Given** history older than the retention period, **When** `watch` records a sample,
   **Then** only its own expired history segments are deleted. No other file is touched.
8. **Given** the state lock is held by another command, **When** `watch` would record, **Then**
   it still prints the sample, marks it "not recorded", does not change alert state, and
   continues.
9. **Given** a history segment with a damaged or truncated line, **When** history is read,
   **Then** the line is skipped and counted, and the command still succeeds.

---

### User Story 3 - Detect growth of configured directories (Priority: P2)

An operator lists the directories they care about in the policy file: caches, scratch areas,
transcripts, worktree roots. `watch` measures each target on a slow cadence within a time
budget. `status` and `watch` show each target's last measured size, its growth since a
baseline, and an alert when growth reaches the target's alert size. Measurement never follows
symbolic links, never crosses filesystems and never reads file contents.

**Why this priority**: Unbounded directory growth is a leading cause of disk exhaustion on agent
hosts. It needs operator-chosen targets, so it follows the host metrics.

**Independent Test**: Configure targets over disposable fixture directories. Grow one fixture by
a known amount between two measurements, and place the baseline at the required age in recorded
history. Check:

- the reported delta and the alert;
- a symlinked subdirectory and other-filesystem content are excluded;
- an unreadable target reports `denied`;
- a symlinked target root reports an error and is not followed.

**Acceptance Scenarios**:

1. **Given** a target that grew by at least its alert size since its baseline, **When**
   `status` runs, **Then** the target is in `warning` with label, size, delta and baseline age.
   The largest growers are listed.
2. **Given** a target that is absent, unreadable, a symbolic link, or not fully measured within
   its time limit, **When** `watch` measures it, **Then** it records `absent`, `denied`, `error`
   or `timeout` instead of a size. Its alert state is `unknown`, and a partial count is never
   reported as a size.
3. **Given** a target defined as a parent directory with a subdirectory pattern, **When** it is
   measured, **Then** each matching subdirectory is reported separately, symlinked
   subdirectories are skipped, and a total is shown under the target's label.
4. **Given** several due targets, **When** `watch` runs, **Then** they are measured one at a
   time, oldest measurement first, while sampling continues at its interval. Targets not yet
   measured keep their last known values and ages.
5. **Given** no growth targets are configured (the default), **When** `status` or `watch` runs,
   **Then** growth is `not applicable` and no directory is walked.
6. **Given** `status`, **When** targets are due, **Then** `status` does not walk them. It shows
   the last values `watch` recorded, with their ages.

---

### User Story 4 - See which agent processes consume resources (Priority: P2)

An operator wants to know which agent harnesses and processes use memory, CPU and open files,
and which have crossed runaway thresholds, without the tool acting on them.

**Why this priority**: Host pressure is actionable only when it can be attributed. Runaway
detection without action (U07) feeds the existing, explicit F02 plan flow.

**Independent Test**: Run disposable fixture agent processes: one holding many open files, one
using memory, one spinning CPU. Check that:

- `status` attributes them to their harness and lists them among the top consumers;
- processes over the runaway thresholds are flagged;
- the `plan --runaway` suggestion appears only for processes that F02 would accept as runaway
  candidates, together with the category-mode requirement;
- nothing is signalled and no plan is created.

**Acceptance Scenarios**:

1. **Given** recognized agent processes, **When** `status` runs, **Then** it shows per-harness
   process counts, session counts and total resident memory, and the top agent processes by
   memory, CPU and open files.
2. **Given** an agent process at or over the runaway memory or open-file threshold that meets
   F02's runaway-candidate conditions, **When** `status` runs, **Then** it is flagged with the
   exceeded threshold. The output suggests `agent-reaper plan --runaway <pid>` and states that
   the `runaways` category must be in `plan` or `apply` mode for the plan to include it.
3. **Given** a flagged process that is protected, **When** `status` runs, **Then** it is shown
   with its protection and a suggestion to use the owning harness's own controls. No plan
   command is suggested.
4. **Given** a flagged process that is neither protected nor a runaway candidate (for example it
   has a live parent or a terminal), **When** `status` runs, **Then** it is shown with the reason
   it is not a candidate. No plan command is suggested.
5. **Given** an agent process at or over the runaway CPU threshold, **When** recorded history
   holds samples of that same process identity spanning the persistence duration, with no gap
   larger than allowed and every one over the threshold, **Then** it is flagged `persistent high
   CPU`. Otherwise it is shown as `high CPU`, not as a runaway.
6. **Given** more agent processes than the per-sample open-file measurement cap, **When** a
   sample is taken, **Then** up to the cap are measured, largest memory first. The rest are
   `not measured`.

---

### User Story 5 - Optional OpenClaw gateway health (Priority: P3)

An operator running an OpenClaw gateway configures its loopback health address. `status` and
`watch` then show whether the gateway reports healthy or ready, and the check's latency. The
probe never uses credentials or administrative interfaces and never reaches beyond the local
host.

**Why this priority**: Useful context on hosts that run a gateway. Optional, and off by default.

**Independent Test**: Start a disposable local HTTP fixture that answers healthy, unhealthy,
slowly, or with a redirect. Configure it and check each result. Check that non-loopback,
credentialed, query-bearing and wrong-path addresses are rejected when the policy loads, and
that no request is made.

**Acceptance Scenarios**:

1. **Given** no probe is configured (the default), **When** `status` or `watch` runs, **Then**
   no network connection of any kind is made. Gateway health is `not applicable`.
2. **Given** a configured loopback health address that answers with a success status, **When**
   `status` runs, **Then** gateway health is `ok`, with latency. The output states that a
   loopback request was made, the address and the timeout.
3. **Given** the endpoint answers with an error status, times out, refuses the connection or
   redirects, **When** `status` runs, **Then** gateway health is `critical`, with the reason. No
   redirect is followed.
4. **Given** a configured address that is not an allowed loopback literal, lacks a port, carries
   credentials, a query or a fragment, or names a path other than `/healthz` or `/readyz`,
   **When** the policy loads, **Then** the policy is rejected. The error does not echo any
   credential. No request is made.

---

### User Story 6 - Kernel memory counters with honest labelling (Priority: P3)

An operator investigating unexplained memory loss sees the kernel-zone counter that upstream
associated with a suspected leak, and its hourly rate. A clear label says the explanation is an
unverified upstream hypothesis, not a diagnosis.

**Why this priority**: Upstream reported the pattern from one host. Showing the counter helps
investigation; presenting it as a diagnosis would mislead (H26).

**Independent Test**: On macOS, `status` shows the counter and, given recorded history, its
rate. Text and JSON carry the unverified-hypothesis label. No output recommends a restart.

**Acceptance Scenarios**:

1. **Given** macOS, **When** `status` runs, **Then** the in-use element count of the 1 KiB
   general-purpose kernel allocation zone is shown: the larger of the `data.kalloc.1024` and
   `data_shared.kalloc.1024` zones. Given a recorded prior sample since the same boot, its hourly
   rate is also shown. Both are labelled as an unverified upstream hypothesis. If neither zone
   exists on this macOS version, the metric is `unavailable` with the reason "zone not present",
   never 0.
2. **Given** a counter lower than the prior sample (for example after a reboot), **When** the
   rate is computed, **Then** the rate is `insufficient history`, never negative.
3. **Given** default policy, **When** the counter is high, **Then** its alert state is
   `not applicable` and no alert is raised. An alert is evaluated only when the operator
   configures a threshold.

---

### Edge Cases

- **Clock moves backwards, or samples carry future timestamps.** Such records are ignored for
  rates, baselines and persistence. They are counted as skipped. Rates are never negative or
  infinite.
- **A monitored filesystem disappears** (for example it is unmounted). It becomes `unavailable`
  with a reason; earlier history remains valid.
- **Disk free space grows** (cleanup happened). The fill rate shows "not filling" and the
  time-to-full state is `ok`.
- **Swap at or under the threshold.** When swap used is at or under 50% of physical memory, the
  swap state is `ok` even if neither pressure signal is readable. Above it, with neither signal
  readable, the state is `unknown`.
- **A metric becomes unreadable while in `warning` or `critical`.** It shows `unknown` and keeps
  its last tier for hysteresis. A single availability event is recorded, subject to the
  cooldown. When readable again, it is evaluated against the retained tier.
- **PID reuse.** A process whose identity changed between samples starts a fresh persistence
  history.
- **Growth target redefined.** A target is identified by its label. Changing its path or pattern
  starts a fresh baseline. History for removed targets ages out through retention, and alert
  state for vanished subjects (targets, subdirectories, processes, filesystems) is dropped from
  the next recorded state.
- **Growth target overlaps the state directory.** It is measured like any other path. Monitoring
  never prunes anything but its own expired history segments.
- **Growth walk changes underneath it.** If a directory is replaced by a symbolic link
  mid-walk, the link is not followed. Entries that vanish mid-walk are skipped and do not fail
  the measurement.
- **Concurrent `watch` runs** serialize recording through the state lock. Neither damages
  history. The one that cannot record says so.
- **Unknown policy keys.** A policy file with unknown monitoring keys or out-of-range values is
  rejected; the tool fails closed.
- **Large probe responses.** At most a small bounded amount is read. The body is never printed
  or stored, only the status and latency.
- **Other users' processes on Linux.** Per-process open-file counts for them are `unavailable`,
  never zero.

## Requirements *(mandatory)*

### Functional Requirements

**Read-only guarantee (constitution Principle I, CC-1, H16)**

- **FR-001**: `status` and `doctor` (including its monitoring checks) MUST NOT:
  - signal any process, except stopping a read-only helper child process the command itself
    started (FR-011) when the helper's time limit expires or on interrupt;
  - create, change, move or delete any file or directory, including inside the state
    directory;
  - take the state lock exclusively (the existing momentary shared probe that `doctor` uses to
    report lock status is unchanged);
  - start any process except bounded read-only helpers (FR-011).
- **FR-002**: `watch` MUST NOT:
  - signal any process other than helper child processes it started itself, which it may stop
    when their time limit expires or on interrupt;
  - create, change, move or delete any file outside the state directory.

  Inside the state directory, it MUST only:
  - create the default state directory and the existing state-lock file when absent, exactly as
    F02 commands do;
  - create the monitoring-history directory and history segment files;
  - append complete records to segment files;
  - delete its own history segment files whose newest record is older than retention, or that
    exceed the size cap (FR-026).

  It MUST NOT rename, rewrite or truncate any file.
- **FR-003**: Neither command may run, trigger or schedule any reclaim, cleanup, restart or
  harness command. Alerts are observations only. The suggestions of FR-016 are display-only text.
  No output recommends a restart. No desktop or OS notification is ever sent, and nothing is
  posted anywhere (H25).
- **FR-004**: Neither command may make any network connection other than the configured loopback
  probe (FR-033…FR-036). Helpers MUST be invoked so that they perform no name resolution or
  network access.

**Host metrics**

- **FR-005**: Each sample MUST report load averages over 1, 5 and 15 minutes, the CPU count, and
  host CPU use as a fraction of total capacity.
- **FR-006**: On macOS, each sample MUST report:
  - physical memory;
  - available memory (free + inactive + speculative pages) as bytes and as a share of physical
    memory;
  - the kernel's memory-pressure level (normal, warning or critical);
  - compressed memory;
  - wired memory;
  - swap used and total;
  - the cumulative swap-out count.

  On Linux, available memory MUST be the kernel's own estimate of available memory.
- **FR-007**: Each sample MUST report total, free and available bytes, and the free share, for
  each monitored filesystem. By default this is the filesystem holding the user's home
  directory. The operator MAY add filesystems by path.
- **FR-008**: Each sample MUST report host-wide open files and the system limit, where the
  platform exposes them.
- **FR-009**: On macOS, each sample MUST report the kernel-zone element count defined in User
  Story 6. It MUST be read in a way that needs no administrator privilege. If the count is
  denied, it is `unavailable` with that reason. The count and its rate MUST carry an "unverified
  upstream hypothesis" label in text and JSON, and no output may recommend a restart.
- **FR-010**: On Linux, metrics with no platform equivalent are `not applicable`: kernel pressure
  level, compressed memory, wired memory and the kernel-zone counter.
- **FR-011**: Any metric that cannot be obtained MUST be `unavailable` with a specific reason,
  such as a missing helper, permission denied, time budget or parse failure. Its alert state is
  `unknown`. The tool MUST NOT substitute zero or a stale value as if it were current.

  External helper programs, where needed, MUST:
  - run only from trusted absolute system paths;
  - have bounded run time and bounded output;
  - be read-only.

  A helper failure makes only its own metrics `unavailable`.

**Agent-process resources (U02, U07 detection)**

- **FR-012**: Using the existing process classification, each sample MUST report, per recognized
  harness:
  - the number of agent processes and sessions;
  - their total resident memory.
- **FR-013**: Each sample MUST list the top agent processes by resident memory, by CPU use and
  by open files. The list size is configurable; the default is 5. Names MUST be redacted and
  display-sanitized as elsewhere in the tool.
- **FR-014**: Open-file counts MUST be measured for at most a configured number of agent
  processes per sample. The default cap is 100, chosen largest memory first. The rest are
  `not measured`. Unreadable counts are `unavailable`, never zero.
- **FR-015**: A process at or over the F02 runaway memory or open-file threshold
  (`cleanup.runaway`) MUST be flagged with the exceeded threshold. A process at or over the
  runaway CPU threshold MUST be flagged `persistent high CPU` only when both hold:
  - recorded samples of the same process identity span at least the persistence duration
    (default 15 minutes), with no two consecutive samples further apart than the maximum gap
    (default 5 minutes);
  - the process is over the threshold in every one of those samples.

  Otherwise it is shown as `high CPU`. A recorded sample whose agent view was available, but in
  which that identity does not appear among the processes over the CPU threshold, counts as
  below the threshold.
- **FR-016**: For each flagged process, the output MUST state:
  - when, on this sample, it meets F02's runaway-candidate conditions (every orphan-candidate
    condition except idleness): the exact `agent-reaper plan --runaway <pid>` command, whether
    the `runaways` category mode currently permits it to be planned, and that `plan` re-checks
    it over its own stability window;
  - when it is protected: the protection, and a suggestion to use the owning harness's own
    controls;
  - otherwise: why it is not a runaway candidate.

  Flagging MUST NOT create a plan, write a ledger record or signal anything.

**Alert states**

- **FR-017**: Every alerting subject has a state: `ok`, `warning`, `critical`, `unknown` (an
  expected value that is unreadable or lacks history), or `not applicable` (absent on this
  platform, or not configured). The overall state is computed in this order:
  1. `critical` if any subject is critical.
  2. Otherwise `warning` if any is warning.
  3. Otherwise `unknown` if any host metric that applies is unreadable.
  4. Otherwise `ok`.

  `not applicable` subjects and `insufficient history` derived values never affect the overall
  state. An unreadable subject that retains a `warning` or `critical` tier (FR-021) counts as
  that tier for the overall state, and is displayed as `unknown` with its retained tier.
- **FR-018**: Default alert rules MUST be generic: capacity fractions, CPU-count multiples and
  time-to-exhaustion. They MUST NOT contain host-specific absolute sizes. The defaults are:

  | Subject | Direction | Warning | Critical |
  | --- | --- | --- | --- |
  | Load (1 min) per CPU | higher is worse | ≥ 2.0 | ≥ 4.0 |
  | Available memory share | lower is worse | < 10% | < 5% while compressed memory > 50% of physical (compound) |
  | Kernel memory-pressure level | categorical | warning | critical |
  | Swap (compound) | — | used > 50% of physical memory while the pressure level is not normal or swap-outs grew since the previous recorded sample | — |
  | Wired memory share | higher is worse | ≥ 50% of physical | — |
  | Filesystem free share | lower is worse | < 15% | < 5% |
  | Time until filesystem full | lower is worse | < 24 h | < 6 h |
  | Host open files share | higher is worse | ≥ 80% of limit | ≥ 95% of limit |
  | Flagged agent process (FR-015) | categorical | flagged | — |
  | Growth target delta | higher is worse | ≥ target alert size | — |
  | Gateway health (when configured) | categorical | — | not healthy |
  | Kernel-zone count or rate | higher is worse | only when configured | — |

- **FR-019**: The operator MAY override every threshold in the policy file. Per filesystem, they
  MAY add:
  - absolute free-space thresholds, which raise that filesystem's free-space subject when free
    bytes fall below them;
  - an absolute fill-rate warning (a `fs.rate` subject).

  They MAY also add kernel-zone count and rate thresholds. Bounds are in
  `contracts/policy.md`. Invalid values MUST be rejected when the policy loads.
- **FR-020**: A subject MUST enter a worse tier as soon as one sample meets that tier's
  condition. It MUST move to a better tier only after a configured number of consecutive
  recorded samples (default 2) meet the current tier's recovery condition. The recovery
  condition depends on the rule type:
  - **Higher-is-worse**: the value is below the threshold minus the recovery margin. The margin
    defaults to 10% of the threshold.
  - **Lower-is-worse**: the value is above the threshold plus the recovery margin. The margin
    defaults to 10% of the threshold.
  - **Categorical**: the category is better than the tier's trigger.
  - **Compound**: the compound condition is false, with each numeric component's margin applied.

  A `critical` subject that recovers moves to `warning`, unless its value also meets the warning
  recovery condition, in which case it moves to `ok`.
- **FR-021**: An unreadable subject MUST show `unknown` while keeping its last tier for
  hysteresis. Becoming unreadable records one availability event, and becoming readable again
  records another. An availability event is suppressed when an unsuppressed availability event of
  the same kind for the same subject was recorded within the cooldown. A subject MUST NOT become
  `ok` without a readable value that satisfies the recovery rule.
- **FR-022**: Each tier change MUST be recorded as an alert event with:
  - time;
  - subject (metric, plus filesystem, target, process identity or address where relevant);
  - previous and new tier;
  - value and threshold;
  - a suppressed flag.

  A move to a worse tier is suppressed when, within the cooldown (default 1 hour), an unsuppressed
  event for the same subject already reported the same or a higher tier. A move to a tier higher
  than any reported within the cooldown is never suppressed. A move to a better tier is suppressed
  exactly when the event that entered the tier being left was suppressed, so entries and
  recoveries stay paired for a notifier.
- **FR-023**: The alert state (per subject: tier, time entered, consecutive recovery count, last
  unsuppressed tier and time) MUST be carried in each recorded record. The latest recorded record
  is the current alert state. Alert state changes only when `watch` records a sample. `status`
  evaluates the fresh sample against the latest recorded state for display only. It MUST label
  the displayed transitions as not recorded.

  Recorded alert state is stale, and MUST be ignored by both commands, when either holds:
  - it comes from another boot;
  - it is older than the larger of the maximum gap (FR-015) and twice the interval recorded with
    it.

  The sample is then evaluated afresh, without hysteresis context, and the output says so.

**History (D-16)**

- **FR-024**: Each recorded sample MUST be appended to the monitoring history as one complete,
  self-describing record: schema version, time, boot identity, `watch` interval, platform, every
  metric's value or
  unavailability, the agent-process data needed for FR-013 and FR-015, the probe
  result, the alert events produced and the resulting alert state. Growth measurements are
  appended in the same recording step to a separate growth series, which is pruned by retention
  only and never by the size cap. Per-process entries hold
  only identity, harness, protection, memory, CPU and open files. A partial record MUST never be
  accepted by a reader. If a segment does not end with a complete record (for example after a
  crash mid-append), `watch` MUST start a new segment instead of appending to it. `status` reads
  without the lock. It treats an incomplete final line of the newest segment as in progress, not
  as damage.
- **FR-025**: Derived values MUST be computed from recorded history plus the current sample:
  - disk fill rate and time-to-full, over a configurable rate window (default 1 hour), needing a
    recorded sample at least a third of the window old;
  - kernel-zone rate, within the same boot;
  - persistent-high-CPU streaks;
  - growth baselines.

  Without enough history, a derived value is `insufficient history`.
- **FR-026**: History MUST be stored in time-ordered segments. It MUST be retained for a
  configurable period (default 14 days; bounds 2 to 90 days) and capped in total size (default
  64 MiB; bounds 1 MiB to 1 GiB). When `watch` records, whole segments past retention are
  deleted, then the oldest segments while over the cap. Pruning MUST NOT delete:
  - the segment being appended;
  - any segment whose UTC day ended less than 48 hours ago;
  - growth-series segments. They are pruned by retention only, so baselines (FR-032) are kept for
    the whole retention period.

  If the cap cannot be met under those limits, the output says so.
- **FR-027**: Damaged, truncated, future-dated or other-boot-inconsistent records MUST be skipped
  and counted in the output. They MUST never stop `status` or `watch` from running, and never
  produce negative or infinite rates. While damaged or invalid records remain in the history
  `watch` reads, it keeps sampling and showing samples but records nothing (and so prunes
  nothing), as constitution v1.2.0 Principle I requires; `status` and `doctor` say so. An
  unterminated final line of the newest segment is the crash remnant handled by starting a new
  segment (FR-024), not damage.
- **FR-028**: `watch` MUST open the state directory with the existing validation: private,
  owned by the invoking user, not a symbolic link. It creates the default location only, as F02
  does; an explicit `--state-dir` must exist. Both of the following MUST be opened without
  following symbolic links and verified as owned by the user:
  - the monitoring-history directory, as an owner-only (0700) directory;
  - history files, as regular files with mode 0600.

  Segment files with more than one hard link MUST be refused, for both appending and deletion.
  Pruning MUST delete only names that match the tool's segment naming pattern. Each MUST be
  verified as a regular file, and the deletion MUST be relative to the already-opened history
  directory. On any failed check, `watch` prints the sample, marks it "not recorded" with the
  reason, and writes nothing. `status` reads history under the same checks. If they fail, it
  shows history as unavailable.
- **FR-029**: History MUST contain no argument values, no environment values and no secrets.
  Paths are stored and shown in the tool's redacted, home-relative form.
- **FR-030**: Recording MUST happen under the state lock, acquired without waiting. While holding
  the lock, `watch` MUST re-read the latest recorded alert state and compute the transitions from
  it, then append and prune. The lock MUST be released promptly; the target is under 1 second.
  If the lock is busy, the sample is not recorded (User Story 2, scenario 8).

**Growth targets (U20)**

- **FR-031**: The operator MAY configure growth targets in the policy file, each with:
  - a unique label;
  - a path (absolute or home-relative);
  - an optional subdirectory pattern, a single path component where `*` matches any run of
    characters (no other wildcard is supported);
  - an alert size (default 5 GiB).

  There are no default targets.
- **FR-032**: Only `watch` measures growth targets. A target is due when its last measurement is
  older than the measurement interval (default 6 hours). Measurement rules:
  - Measurement runs alongside sampling: it never delays the sampling cadence (FR-038).
  - At most one target is measured at a time, oldest measurement first.
  - A started target runs until it finishes or reaches its own time limit (default 60 seconds;
    bounds 1 second to 15 minutes).
  - A completed measurement is recorded with the next recorded sample. A measurement in progress
    when `watch` stops is abandoned and not recorded.
  - Size is the allocated storage of the tree. Each hard-linked file is counted once per
    measurement.
  - Status and size are obtained without following symbolic links, without crossing to another
    filesystem and without reading file contents.
  - A target root that is a symbolic link records `error`, and symlinked subdirectories are
    skipped.
  - A measurement that cannot finish records `absent`, `denied`, `timeout` or `error`.

  Growth is the current size minus a baseline: the newest measurement at least 24 hours old,
  or failing that the oldest at least 3 hours old. Otherwise growth is `insufficient history`.
  The output lists the largest growers (default 3). Labels and subdirectory names MUST be
  display-sanitized.

**OpenClaw health probe (D-19, SC-7)**

- **FR-033**: The probe MUST be off by default. With no probe configured, the tool MUST make no
  network connection.
- **FR-034**: A configured probe address MUST meet all of the following:
  - It uses plain HTTP.
  - Its host is the literal `127.0.0.1` or `[::1]`, or `localhost`, which is treated as
    `127.0.0.1` without any name resolution.
  - It names an explicit port.
  - Its path is exactly `/healthz` or `/readyz`.
  - It has no credentials, query or fragment.

  Anything else MUST be rejected when the policy loads, with an error that does not echo
  credentials.
- **FR-035**: The probe MUST:
  - send a single GET with no credentials, cookies or authorization headers;
  - ignore proxy settings;
  - follow no redirects;
  - time out at the configured bound (default 2 seconds; bounds 0.1 to 10 seconds);
  - read at most 4 KiB of the response.

  A 2xx status is `ok`. Any other status, a timeout, a refused connection or a redirect is
  `critical`, with the reason.
- **FR-036**: Output MUST state that a loopback request was made, its address and its timeout.
  History stores only the outcome, status code, latency and a fixed reason category (`ok`,
  `http_status`, `timeout`, `refused`, `redirect` or `error`), never the body, the address or
  free-form error text. The tool MUST NOT
  invoke any OpenClaw command, read or change OpenClaw configuration, or use any authenticated
  OpenClaw interface.

**Commands, output and policy**

- **FR-037**: `agent-reaper status [--json]` MUST:
  - take one fresh sample;
  - run the probe if configured;
  - read recorded history;
  - render current values, derived values, alert states (evaluated as in FR-023), the overall
    state, last recorded growth values and the most recent recorded alert events within the
    history window (up to 20; older events stay in history for later consumers).

  It records nothing.
- **FR-038**: `agent-reaper watch [--interval <dur>] [--count <n>] [--json]` MUST:
  - sample at the interval (default 60 seconds; bounds 10 seconds to 1 hour);
  - stop after `--count` samples (1 to 1,000,000; unbounded when omitted) or on interrupt;
  - stay in the foreground;
  - print one compact line per sample, or one JSON record per line, marking alert transitions;
  - record each sample (FR-024…FR-030).

  The next sample starts at the next interval boundary after the previous one finished, never
  early.
- **FR-039**: Each host-and-agent sample MUST complete within a sample time budget (default 10
  seconds; bounds 2 to 60 seconds). The budget does not include the probe timeout, and growth
  measurement runs separately (FR-032). Metrics still pending at the budget are `unavailable` (reason: time budget), and the
  overrun is reported.
- **FR-040**: JSON output MUST carry a schema version. Values are in base units: bytes, counts,
  ratios between 0 and 1, and durations in seconds. Only private sample history uses
  integer nanoseconds for `loss_max_gap_ns`. Per-process CPU use is in cores (1.0 = one
  full core) and may exceed 1. Text output uses human units.
- **FR-041**: Alert tiers and suggestions MUST NOT affect exit status. `status` exits 0 when it
  rendered. `watch` exits 0 when it completed its count or was interrupted. A busy lock is not an
  error for either command. The existing exit codes apply to usage, policy and runtime errors.
- **FR-042**: `doctor` MUST report monitoring capability, writing nothing (FR-001):
  - which metrics are available on this host, with reasons for any that are not;
  - helper availability;
  - growth-target configuration validity;
  - whether a probe is configured. It does not contact the probe.
- **FR-043**: Monitoring policy MUST live in a new section of the existing policy file and be
  parsed with its strict rules: unknown keys, wrong types and out-of-range values are errors.
  The section covers thresholds, margins, clear samples, cooldown, persistence, retention, size
  cap, budgets, intervals, monitored filesystems, growth targets and the probe. Effective
  non-default monitoring settings MUST be shown in `status` output. Monitoring settings MUST NOT
  be part of the F02 policy fingerprint, because they affect neither eligibility nor action.
  Changing them never invalidates a cleanup plan.
- **FR-044**: Every output MUST apply the tool's existing redaction and display sanitization:
  text, JSON, history and doctor. That covers process names and arguments, user names in paths,
  labels, and probe-related text.

### Key Entities

- **Sample**: one point-in-time observation.
  - Time, boot identity, platform, CPU count.
  - Host metrics, agent-process summary and entries.
  - Growth measurements taken, if any; probe result.
  - The availability and reason for each value.
- **Metric value**: a value in base units, or `unavailable` with a reason, or `insufficient
  history`, or `not applicable`; plus its alert state.
- **Alert rule**: subject, direction (higher-is-worse, lower-is-worse, categorical or compound),
  warning and critical conditions, recovery margin, clear-sample count and cooldown. It comes
  from defaults or the policy file.
- **Alert state**: per subject: tier, time entered, consecutive recovery count, last unsuppressed
  tier and time, availability. It is carried in each recorded record.
- **Alert event**: a recorded tier or availability change with time, subject, previous and new
  tier, value, threshold and a suppressed flag. Later notification features consume these.
- **Growth target**: unique label, path, optional subdirectory pattern, alert size. Its
  measurements are each a size or a status (`absent`, `denied`, `timeout`, `error`), with a time.
- **Agent resource entry**: process identity, harness, protection, memory, CPU, open files (or
  `not measured` or `unavailable`), flags, candidate status and suggestion.
- **Probe result**: address, outcome (`ok` or `critical`), HTTP status, latency, reason.
- **Monitoring history**: time-ordered, append-only segments of records, bounded by retention and
  size cap. It belongs to the tool and lives in the private state directory.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On a macOS host with at least 700 processes and no growth targets or probe
  configured, `status` renders within 5 seconds. Every metric that `doctor` reports as available
  has a real value (not `unavailable`). Every other metric carries a specific reason.
- **SC-002**: Across every `status` and `doctor` test, 0 processes are signalled and 0 files or
  directories are created, changed, moved or deleted anywhere, including in the state directory.
  The only signals allowed are those stopping the command's own timed-out helpers. Across every
  `watch` test, the only
  filesystem changes inside the state directory are:
  - the default state directory and the lock file, when absent;
  - created and appended history segments;
  - deleted expired history segments.

  Nothing changes outside it, and 0 processes other than the tool's own helpers are signalled.
- **SC-003**: With default policy, 0 network connections are made by `status`, `watch` or
  `doctor`. 100% of non-loopback, portless, credentialed, query-bearing or wrong-path probe
  addresses are rejected at policy load. Redirects are never followed.
- **SC-004**: In 100% of cases where a metric source is missing, denied or unparsable, the
  metric is `unavailable` with a reason and its state is `unknown`. 0 such metrics are `ok`.
- **SC-005**: For a series oscillating around a threshold within the recovery margin, exactly 1
  warning transition is recorded. Repeat breaches within the cooldown are 100% marked suppressed.
  A rise to a tier above any reported within the cooldown is never suppressed.
- **SC-006**: A fixture directory that grows by at least its alert size relative to a baseline of
  the required age is reported as growing, with a delta within ±1% of the fixture's known
  allocated growth, in 100% of runs. Symlinked and other-filesystem content is excluded in 100%
  of runs.
- **SC-007**: A recorded disk-fill series at a known rate yields a fill rate within ±5% and the
  correct time-to-full tier.
- **SC-008**: 0 planted fixture secrets appear in any output or history file.
- **SC-009**: Fixture agent processes over runaway thresholds are flagged with the correct
  threshold in 100% of runs. The `plan --runaway` suggestion appears only for F02 runaway
  candidates. 0 plans are created, 0 ledger records are written and 0 signals are sent.
- **SC-010**: `watch --count 3` records exactly 3 records and exits 0. An interrupt leaves 0
  partial records accepted by a reader and 0 surviving child processes.

## Assumptions

- **Principle I (constitution v1.2.0).** The monitoring-history exception, approved by the
  project owner and merged in PR #21 (ADR 0002), permits exactly what this feature needs from
  `watch`:
  - appending its own history;
  - deleting only its own expired or over-cap history segments, in the dedicated history
    directory;
  - opening, and when absent creating, the state directory and lock under the existing rules.

  `status` and `doctor` stay non-writing, and that is stricter than required. Nothing else is
  deleted.
- **Consequence for `status` alone.** Without `watch`, derived values show `insufficient
  history`, and alert states are evaluated without hysteresis context. The output says that
  history comes from `watch`. How scheduled jobs (F08) obtain history is decided in F08, under its
  own Constitution Check.
- **Thresholds.** Defaults are generic and relative, by design (CC-9). Upstream's absolute
  gigabyte thresholds (60 GB, 20 GB, 18 GB swap, 12 GB wired, 10 GB/h) are not defaults; operators
  can configure absolute values. The 5 GiB growth alert size is generic and applies only to
  targets the operator configures.
- **Time-to-full.** Time-to-full replaces upstream's separate "disk drop" and fixed-rate tiers.
  It is relative to the host's actual free space, and it covers sudden drops within the rate
  window.
- **Linux.** Linux provides the metrics with cheap platform equivalents. macOS-only metrics are
  `not applicable` there.
- **Probe address.** The gateway health address is operator-configured; there is no default
  address or port.
- **Persistence defaults.** The persistent-high-CPU defaults (15 minutes, 5-minute maximum gap)
  are shorter than upstream's 60 minutes, and the operator can raise them. The term
  "persistent" is distinct from F02's stability-window "consistently exceeds" rule, which still
  governs `plan --runaway`.
- **Lock contention.** F02's `plan` and `apply` refuse immediately when the state lock is busy.
  `watch` holds the lock only briefly once per interval. A collision is possible but rare, and
  the refused command reports the lock as busy, as it already does.
- **Notification delivery.** Notifications are out of scope (F08). Alert events carry suppression
  flags so a later notifier can deliver them without re-deriving state.
- **Upstream items not reimplemented.** These remain outside this feature:
  - Docker and VM disk accounting through container tools;
  - browser code-sign clone accounting;
  - upstream's "reclaimer stalled" check, which concerns upstream's own reclaimers.
- **Reuse of F01/F02.** The state directory, state lock, policy file, process classification,
  runaway thresholds and candidate rules, and redaction are reused unchanged. Monitoring settings
  are a new policy section.

## Awake monitoring (#49)

- FR-045: Compare cumulative CPU and resident memory over awake time only. Require
  matching PID, start, UID and executable. Missing evidence or a changed identity breaks
  continuity. A quiet interval never establishes abandonment.
- FR-046: Explain how many additional CPU-heavy jobs might fit using logical CPUs,
  host demand and all recognized heavy processes. Never change limits or cleanup policy.
