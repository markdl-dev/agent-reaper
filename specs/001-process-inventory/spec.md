# Feature Specification: Read-only Agent Process Inventory and Explanation

**Feature Branch**: `001-process-inventory`

**Created**: 2026-11-28

**Status**: Draft

**Input**: User description: "Roadmap F01 — Read-only agent process inventory and explanation: an operator runs `agent-reaper scan` / `explain <pid>` / `doctor` and sees every process classified by harness, role, ownership, liveness and protection with explicit evidence and missing evidence, with secrets redacted, and nothing on the host is changed."

## Source Provenance

- Roadmap: `docs/spec-kit-feature-roadmap.md` § F01 (stable ID **F01**; GitHub issue #1).
- Product plan: `docs/plans/agent-reaper-product-plan.md` §2 (value loop: observe/explain),
  §4 D-1…D-6, D-16, D-17, D-19; §5 T1, T4, T10, T11; §7 SC-1, SC-4, SC-5, SC-8;
  §8 AP-1, AP-8, AP-10.
- Upstream inventory: `docs/research/upstream-inventory.md` U01, U02, U08, U09, U10,
  U11 (process detection), U24; hazards H03, H05, H08, H22; §3 harness gaps; §4 OpenClaw.
- Cross-cutting constraints: roadmap CC-1…CC-12.
- Constitution: Principles I, III, IV, VI, IX, X.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - See what agent processes are running and their safety verdict (Priority: P1)

An operator of an always-on agent host runs a scan and gets a list of agent-related
processes (agent sessions, gateways, MCP servers, headless browsers, dev servers,
container/VM runtimes, terminal multiplexers and their helpers). Each row shows the
recognised harness, the process role, who owns it, whether it is attached to a live
parent or detached, whether it is busy or idle, its memory and age, and one verdict:
`protected`, `in-use`, `orphan-candidate`, or `unknown`. The scan changes nothing on the
host.

**Why this priority**: Observation is the product's core value and every later cleanup
feature depends on trustworthy classification.

**Independent Test**: Start disposable fixture processes (a detached worker carrying a
harness marker, decoys such as an MCP-like server with a live parent, a gateway-like
service, a process whose arguments merely mention an agent name, a multiplexer-like
session), run the scan, and compare verdicts with expectations; confirm no fixture
received a signal and no file was created or modified.

**Acceptance Scenarios**:

1. **Given** a host with running agent harnesses, **When** the operator runs a scan,
   **Then** every agent-related process appears with harness, role, owner, lineage
   state, activity state, resident memory, age and verdict, and the command exits
   successfully.
2. **Given** a worker that a harness started and whose launching parent has exited, that
   belongs to the operator, is idle, is past the start-up grace period and matches no
   protected class, **When** the operator scans, **Then** it is reported as
   `orphan-candidate` with the evidence that supports that verdict.
3. **Given** an MCP-like server whose parent session is alive and has no terminal and is
   many hours old, **When** the operator scans, **Then** it is **not** an
   `orphan-candidate` (age, lack of a terminal and memory are not abandonment proof).
4. **Given** a process whose command-line text contains words like "claude", "mcp" or
   "stream-json" but whose executable is unrelated, **When** the operator scans,
   **Then** it is not recognised as that harness on the basis of the text alone.
5. **Given** an agent gateway service or a terminal multiplexer, **When** the operator
   scans, **Then** it and its live descendants are `protected` with the protecting class
   named.
6. **Given** a request for machine-readable output, **When** the operator scans,
   **Then** the same information is emitted as a versioned structured document.
7. **Given** any scan, **When** it completes, **Then** no process was signalled and no
   file outside the operator's terminal output was created, modified or deleted.

---

### User Story 2 - Understand why a process received its verdict (Priority: P1)

The operator asks for an explanation of one process and sees its identity (process id,
start time, owner, executable), its ancestry chain, recognised harness and role, every
piece of evidence considered with its source, every piece of evidence that was needed
but missing, any protection class that applies, and the decisive reason for the verdict.

**Why this priority**: Operators must be able to trust or challenge a verdict before any
later feature acts on it; explanations are also how misclassification is caught.

**Independent Test**: For each fixture from Story 1, request an explanation and verify
that the decisive reason and the evidence list match the fixture's construction.

**Acceptance Scenarios**:

1. **Given** a process classified `unknown` because its details could not be read,
   **When** the operator asks for an explanation, **Then** the missing evidence and the
   reason it is missing (for example, owned by another user or permission denied) are
   listed.
2. **Given** a process id that no longer exists, or that now belongs to a different
   process than an earlier scan saw, **When** the operator asks for an explanation,
   **Then** the tool reports that the process is gone or that its identity changed,
   rather than explaining a different process.
3. **Given** a process protected by an operator rule, **When** explained, **Then** the
   rule's name and source are shown.

---

### User Story 3 - Tell the tool what must never be touched (Priority: P2)

The operator keeps one policy file in which they can add protections (by executable,
service label, harness or role) and can see the built-in protected classes. Removing a
built-in protection requires a named override with a reason, and every scan prominently
lists active overrides. A malformed policy stops the scan with a clear error instead of
being ignored.

**Why this priority**: Every host has its own long-lived services; the operator must be
able to extend protection without code changes, and unsafe edits must be visible.

**Independent Test**: Run scans with no policy file, with a policy that adds a protection
for a fixture, with a policy containing a named override, and with a malformed policy;
check verdicts, the override banner, and the failure exit status.

**Acceptance Scenarios**:

1. **Given** no policy file, **When** scanning, **Then** built-in defaults apply and the
   output states that defaults are in use.
2. **Given** a policy adding protection for a fixture's executable, **When** scanning,
   **Then** that fixture becomes `protected` with the rule named.
3. **Given** a policy that is syntactically invalid or contains an unknown setting,
   **When** scanning, **Then** the command fails with an error that names the problem and
   produces no verdicts.
4. **Given** a named override that disables a built-in protected class, **When**
   scanning, **Then** every output includes a visible notice naming the override and its
   reason.

---

### User Story 4 - Know what the tool can and cannot see on this host (Priority: P3)

The operator runs a self-check that reports which observations are available on this
host: whether process details of the operator's own and other users' processes are
readable, whether protected user folders are readable by this process (privacy
permissions), which optional helper programs are available, where configuration and
state would live and whether their permissions are safe, and the platform's support
level.

**Why this priority**: Honest visibility limits prevent false confidence; verdicts that
depend on unavailable evidence must be `unknown`.

**Independent Test**: Run the self-check on the development host and in CI; confirm
each capability is reported as available, unavailable or partial with a reason, and that
nothing is written.

**Acceptance Scenarios**:

1. **Given** the operator's own processes, **When** running the self-check, **Then**
   argument/environment visibility is reported as available.
2. **Given** processes owned by other users, **When** running the self-check, **Then**
   their limited visibility is reported, and the scan classifies such processes as
   `unknown` or `protected`, never `orphan-candidate`.
3. **Given** a platform without full support, **When** running the self-check, **Then**
   unsupported observations are reported as unavailable rather than guessed.

### Edge Cases

- A process exits between being listed and having its details read: it is dropped
  or reported as gone, never reported with another process's details.
- A process id is reused between listing and detail read (start time differs): the new
  process is treated as a different identity.
- Zombie or stopped processes: reported with their state; never `orphan-candidate`.
- Very long, binary or non-UTF-8 command lines: truncated and sanitised for display after
  redaction.
- Processes younger than the start-up grace period (helpers of a dying parent may still be
  exiting on their own): not `orphan-candidate`.
- Processes managed by the operating system's service manager (launch agents/daemons):
  classified as services, never as orphans merely because their parent is the init
  process.
- The tool's own process, its parent shell and terminal: always `protected`.
- Busy detached workers (CPU activity during the sampling window): `in-use`, not
  `orphan-candidate`.
- Detached helpers that a still-running harness supervisor deliberately keeps (for
  example Hermes browser-harness daemons): `protected` with the supervisor named; any
  harness-native cleanup is that harness's responsibility (suggestions arrive in F09).
- Descendants of an orphan candidate: part of the same orphan tree; the root is an
  `orphan-candidate` only if every descendant is also eligible, otherwise the root is
  `in-use` or `unknown` with the blocking descendant named.
- Process details unreadable due to permissions: `unknown`, with reason.
- Secrets in arguments (tokens, API keys, passwords, credentialed URLs, bearer headers,
  `KEY=value` style assignments): never appear in any output.
- Policy file present but unreadable: treated like a malformed policy (fail closed).

## Requirements *(mandatory)*

### Functional Requirements

**Collection and identity**

- **FR-001**: The system MUST enumerate all processes visible to the invoking user and
  record for each: process id, parent id, process-group id, owning user, start time
  (sub-second precision where the platform provides it), executable path, terminal
  association, state, resident memory, and elapsed age.
- **FR-002**: The system MUST treat a process identity as the combination of process id,
  start time, owner and executable, and MUST discard or mark as gone any process whose
  identity changes between enumeration and detail collection.
- **FR-003**: The system MUST read command-line arguments and environment variable
  **names** of processes owned by the invoking user where the platform allows; it MUST
  read environment **values** only for an explicit allowlist of non-secret identifier keys
  (for example, the operating system's service label), and MUST NOT store or display any
  other environment value.
- **FR-004**: The system MUST estimate whether each agent-related process is busy or idle
  by sampling CPU time over a short, configurable window; when sampling is disabled or
  fails, activity MUST be `unknown`.
- **FR-005**: The system MUST identify processes that are managed by the operating
  system's service manager for the invoking user, using a read-only query, and record the
  service label as evidence.

**Recognition and classification**

- **FR-006**: The system MUST recognise, at minimum, these harnesses and roles: Claude
  Code sessions and subprocesses; Codex sessions and subprocesses; OpenClaw gateway
  services, their helpers and their managed browser; Hermes agent processes; Herdr,
  tmux, screen and zellij multiplexers; MCP servers; headless or automation browsers
  (Chrome/Chromium including Puppeteer and Playwright profiles); common development
  servers; container and VM runtimes (Docker, Colima, OrbStack, Lima, QEMU and the
  platform virtualisation service).
- **FR-007**: Recognition MUST be based on executable identity (path/name of the
  executable and, for interpreters, the script being run), ancestry, and environment
  marker key names. Free-text matching anywhere in the argument list MUST NOT by itself
  establish a harness, role or protection.
- **FR-008**: Each agent-related process MUST receive exactly one verdict:
  `protected`, `in-use`, `orphan-candidate`, or `unknown`; non-agent processes MUST be
  reported as `not-agent` and are hidden from the default view.
- **FR-009**: A process MUST be `orphan-candidate` only if all of the following hold:
  it is agent-related with a worker role (agent subprocess, helper, MCP server, browser,
  or dev server — never an agent session, gateway, multiplexer or runtime itself, since a
  detached session may be a deliberate background run); it is owned by the invoking user;
  its details were fully read; it
  is detached (its launching parent has exited and it has been reparented to the init
  process); it is not managed by the service manager; it is idle over the sampling
  window; it is older than the start-up grace period; it has no controlling terminal; and
  no protected class or operator protection rule applies to it or to any live ancestor.
  Each condition MUST appear as evidence.
- **FR-010**: Age, memory use, absence of a terminal, parent being the init process, or a
  textual match MUST NOT individually be sufficient for `orphan-candidate`.
- **FR-011**: Any condition in FR-009 that cannot be established (missing permission,
  read error, sampling unavailable, ambiguous ancestry) MUST yield `unknown` (or
  `protected` where a protection applies) and MUST be listed as missing evidence.
- **FR-012**: Built-in protected classes MUST include: agent gateway services and their
  live descendants; MCP servers and agent subprocesses whose parent session is alive;
  harness-managed browsers while their harness is alive; container and VM runtimes;
  terminal multiplexers and their sessions; service-manager-managed processes; the tool's
  own process and its ancestors; processes owned by other users; and detached processes
  that carry a harness's supervised-child marker while a supervisor process of that harness
  is running (ownership is claimed by a live supervisor, for example Hermes or OpenClaw
  detached helpers).
- **FR-013**: The verdict for each process MUST carry a single decisive reason plus the
  full list of evidence items (each with a fact and its source) and missing-evidence items.

**Policy**

- **FR-014**: The system MUST load an optional operator policy file from a documented
  per-user configuration location (overridable by a command-line option) that can add
  protection rules by executable, service label, harness, or role, and can adjust the
  sampling window and start-up grace period within documented bounds.
- **FR-015**: Removing a built-in protected class MUST require a named override with a
  reason; active overrides MUST be listed in every human and machine-readable output.
- **FR-016**: A malformed, unreadable or unknown-setting policy MUST cause the command to
  fail with a non-zero exit status and a precise error, producing no verdicts.
- **FR-017**: Defaults MUST NOT contain host-, author- or machine-specific process ids,
  paths, hosts, projects or labels.

**Commands and output**

- **FR-018**: `scan` MUST list agent-related processes (all processes with an explicit
  option) in a human-readable table and, on request, as a versioned machine-readable
  document containing the same fields, verdicts, evidence and policy summary.
- **FR-019**: `explain <pid>` MUST show identity, ancestry chain, harness, role, verdict,
  decisive reason, evidence, missing evidence and applicable protections for one process,
  and MUST report clearly when the process is gone or its identity changed.
- **FR-020**: `doctor` MUST report observation capabilities (own-process detail access,
  other-user visibility, privacy-protected folder readability, service-manager query,
  optional helper availability, configuration/state locations and their permissions,
  platform support level), each as available / partial / unavailable with a reason.
- **FR-021**: All commands in this feature MUST be read-only: they MUST NOT send signals,
  create, modify or delete files or directories, change Git state, or perform network
  access.

**Redaction**

- **FR-022**: Every output MUST redact secrets in command lines, including values of
  options whose names suggest secrets (token, key, secret, password, auth, credential,
  cookie, session), well-known credential formats, credentials embedded in URLs,
  authorization headers, and `NAME=value` assignments whose name suggests a secret.
- **FR-023**: Paths under the operator's home directory MUST be displayed relative to
  `~`.

**Platform**

- **FR-024**: Full functionality MUST be provided on macOS; on Linux the commands MUST run
  and provide the observations the platform supports, reporting other observations as
  unavailable. Where service-manager membership cannot be established (including on
  Linux), detached processes MUST be `unknown`.

### Key Entities

- **Process Identity**: process id, start time, owner, executable — the stable key used to
  decide whether two observations refer to the same process.
- **Process Observation**: identity plus parent, group, terminal, state, memory, age,
  redacted command line, environment key names, allowlisted identifier values, activity.
- **Harness / Role**: recognised agent harness (Claude Code, Codex, OpenClaw, Hermes,
  multiplexer, container/VM runtime, browser, dev server, MCP) and the process's role
  within it (gateway, session, helper, MCP server, browser, dev server, runtime,
  multiplexer).
- **Evidence Item**: a fact (for example "parent exited; reparented to init"), its source
  (for example "process table"), and whether it supports or blocks a verdict.
- **Verdict**: `protected` | `in-use` | `orphan-candidate` | `unknown` | `not-agent`,
  decisive reason, evidence list, missing-evidence list, protection class.
- **Policy**: built-in protected classes, operator protection rules, named overrides with
  reasons, sampling window, start-up grace period.
- **Capability Report**: observation capabilities with status and reason.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A full scan of a host with at least 700 processes completes in under 5
  seconds including the activity-sampling window.
- **SC-002**: Across the fixture suite, 100% of decoys (live-parent MCP-like server,
  service-managed daemon, text-only name match, multiplexer session, young detached
  helper, busy detached worker, other-user process) are never `orphan-candidate`, and
  100% of genuine orphan fixtures are `orphan-candidate`.
- **SC-003**: Across every output format, 0 occurrences of the secret strings planted in
  fixture command lines appear.
- **SC-004**: Running scan, explain and doctor causes 0 signals to fixture processes and 0
  file-system changes (verified by before/after comparison of the configuration and state
  locations and fixture directories).
- **SC-005**: For 100% of agent-related processes, the explanation contains a decisive
  reason and at least one evidence item.
- **SC-006**: A live scan of the development host completes and its report shows every
  running agent gateway service and multiplexer as `protected`.

## Assumptions

- The start-up grace period defaults to 10 minutes (configurable from 5 seconds to 24
  hours) and the activity-sampling window to 1 second (0–10 seconds); both are
  configurable within documented bounds. These defaults are assumptions
  chosen to cover helpers that exit on their own shortly after losing their parent.
- "Idle" means CPU time consumed during the sampling window is below a small threshold
  (default 1% of one core); the threshold is configurable.
- Recognition rules for harnesses are maintained in the product and may be extended by
  operator protection rules; they do not need to be exhaustive for unknown tools, which
  are reported as `not-agent` or `unknown`.
- Session-end evidence from harness hooks arrives in a later feature (F09); this feature
  works without it.
- Resource/pressure monitoring (F03), cleanup execution (F02), disk and worktree
  categories (F05/F06) and the dashboard (F04) are out of scope here.
- Reading other processes' environment key names and argument lists is permitted for the
  invoking user's own processes on macOS; other users' processes are visible only at the
  process-table level.
