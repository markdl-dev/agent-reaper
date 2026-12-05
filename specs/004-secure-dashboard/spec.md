# Feature Specification: Secure Read-Only Dashboard

**Feature Branch**: `004-secure-dashboard`

**Created**: 2026-12-04

**Status**: Draft

**Input**: User description: "Roadmap F04 — Secure read-only dashboard: an operator opens a loopback (or tailnet-served) browser dashboard, authenticates with a one-time token, and views processes, explanations, resources and audit history with honest stale/partial/unknown states, while unauthenticated, cross-origin and rebinding requests are refused. Includes a `serve` command, embedded pages, loopback default and bind refusal rules, one-time token login to a session, Host allowlist, Origin and CSRF checks, security headers, redaction, `tailscale serve` documentation and real-request security tests. Excludes any state-changing action other than login and logout."

## Source Provenance

- Roadmap: `docs/spec-kit-feature-roadmap.md` § F04 (stable ID **F04**; parent GitHub issue #4).
  It depends on F01 (process inventory, explanations, redaction, `doctor`) and F03 (host
  monitoring, history, `status`), both merged with aggregate acceptance (issues #1 and #3
  closed). It also reads the F02 audit ledger.
- Roadmap decision gate **G2**: the remote route is a loopback bind plus `tailscale serve` to
  loopback. A direct bind to an exact tailnet address is allowed only with authentication;
  public, LAN and funnel exposure are refused.
- Product plan: `docs/plans/agent-reaper-product-plan.md`:
  - §4 D-12: server-rendered embedded dashboard; loopback default; non-loopback bind only to a
    Tailscale interface address with authentication; Host allowlist; Origin check and CSRF
    token on every state change; session cookie not readable by scripts and not sent
    cross-site; token stored owner-only; actions disabled unless enabled at start.
  - §5 T8: remote abuse of the dashboard (LAN or tailnet peer, malicious web page, DNS
    rebinding).
  - §5 T10: secret disclosure in output.
  - §7 SC-1: `serve` without actions is read-only.
  - §7 SC-8: no secrets in outputs.
  - §8 AP-5: a request without a token, with a bad Host, from a cross origin or without a CSRF
    token is refused with 401, 421 or 403, 403 and 403, proven with real HTTP requests against
    the built binary.
- Upstream inventory: `docs/research/upstream-inventory.md` U27 (the menu-bar companion becomes
  an embedded browser dashboard on loopback or the tailnet) and §4 (OpenClaw's precedent:
  loopback or exact tailnet binds, token even on loopback, Origin and Host checks, a one-time
  token exchanged for a cookie, public funnel exposure refused).
- Constitution v1.4.0 (amended from v1.3.0 by DR-019 for the token file): Principles I
  (observe first), V (explicit, bounded side effects), VI (secrets never leak), VIII (secure
  remote surface) and X (simplicity; server-rendered, embedded, standard library first).
- Delivery note (advisory planning input, not a requirement): consider a first increment that
  lands `serve` with the whole security envelope (bind rules, login and session, Host, Origin
  and CSRF checks, headers, AP-5 tests) and at least one read-only page, before the remaining
  pages, so that no page ships without every control.

Source items and where they are covered:

| Source item | Covered by |
| --- | --- |
| D-12 loopback default, bind refusal, tailnet exception | FR-001…FR-006 |
| D-12 one-time token, owner-only storage, session cookie | FR-007…FR-014 |
| D-12 Host allowlist; T8 DNS rebinding | FR-015, FR-016 |
| D-12 Origin and CSRF on every state change; T8 CSRF | FR-017…FR-019 |
| D-12 actions disabled; SC-1 read-only | FR-020…FR-023 |
| T10, SC-8 redaction | FR-030…FR-033 |
| U27 views (processes, explanations, resources, audit) | FR-040…FR-047 |
| D-12 embedded server-rendered pages; Principle X | FR-050, FR-051 |
| Principle V bounded resources | FR-052…FR-055 |
| G2 and §4 documentation of the remote route | FR-060, FR-061 |
| AP-5 real-request proof and visual check | SC-001, SC-002, SC-010 |

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Log in to a dashboard that refuses everyone else (Priority: P1)

An operator starts `agent-reaper serve` on their machine. It listens on loopback only and
tells them where the login token is stored. They open the address in a browser, paste the
token once, and get a session. Anyone or anything else is refused: a request without a session,
a request naming another host (DNS rebinding), a cross-origin form post from a malicious page,
or a login without its CSRF token. Starting on a wildcard, LAN or public address is refused
before anything listens.

**Why this priority**: every page depends on this envelope. A dashboard without it would turn
a read-only tool into an attack surface (T8).

**Independent Test**: start the built binary with a temporary state directory, then send real
HTTP requests: without a session (401), with a bad Host (421 or 403), a cross-origin login
(403), a login without a CSRF token (403), a valid login (session issued), a second use of the
same token (refused), and a start on `0.0.0.0` (refused, nothing listening).

**Acceptance Scenarios**:

1. **Given** no options, **When** the operator runs `serve`, **Then** it listens only on a
   loopback address, prints the address and the path of the owner-only token file, and never
   prints the token itself.
2. **Given** a running dashboard, **When** a request without a valid session asks for any page
   other than the login page or its static assets, **Then** it is refused with 401 and shows
   no data.
3. **Given** a running dashboard, **When** a request carries a Host header that is not on the
   allowlist, **Then** it is refused with 421 or 403 before any other handling, whatever the
   session.
4. **Given** a login form, **When** it is submitted with a missing or foreign Origin, **Then**
   it is refused with 403, and the token is not consumed.
5. **Given** a login form, **When** it is submitted without its CSRF token or with a wrong one,
   **Then** it is refused with 403, and the token is not consumed.
6. **Given** a valid login, **When** it succeeds, **Then** the token is consumed, a session
   cookie is set that page scripts cannot read and the browser does not send cross-site, and a
   second login with the same token is refused.
7. **Given** a `--listen` value of a wildcard, LAN, public or non-tailnet address, or a
   hostname, **When** `serve` starts, **Then** it exits with a clear error and a non-zero
   status, and nothing listens.
8. **Given** a session, **When** the operator logs out (a state change with Origin and CSRF
   checks), **Then** the session ends and later requests with that cookie get 401.

---

### User Story 2 - See the process inventory and explanations (Priority: P1)

After logging in, the operator sees the agent processes the CLI `scan` would show: harness,
classification, ownership, protection and evidence, with redacted arguments. Opening a process
shows the same explanation as `explain <pid>`. Each page says when its data was collected, and
states that could not be determined are shown as unknown or partial, never as fine.

**Why this priority**: this is the main reason to open the dashboard; it replaces the
upstream menu-bar overview (U27).

**Independent Test**: start disposable fixture processes (an orphan candidate, a protected
multiplexer, a process whose arguments contain a planted secret), log in, load the inventory
and one explanation, and compare them with `scan --json` and `explain --json` for the same
fixtures; the planted secret appears nowhere; no process is signalled.

**Acceptance Scenarios**:

1. **Given** a session and fixture processes, **When** the operator opens the inventory,
   **Then** each fixture appears with the same classification and reasons as `scan`, and the
   page shows the collection time.
2. **Given** a fixture with a secret in its arguments, **When** it is shown in the inventory or
   its explanation, **Then** the secret is redacted exactly as in the CLI.
3. **Given** the operator opens an explanation for a process that has exited or changed
   identity, **Then** the page says so (gone, or changed identity), as `explain` does.
4. **Given** a collection that partly failed (for example a helper timed out), **Then** the
   affected fields are shown as unavailable or unknown with the reason.

---

### User Story 3 - See host resources and recent history (Priority: P2)

The operator sees the host pressure that `status` shows (load, CPU, memory, swap, disk, open
files, kernel zone, agent resource view, growth and the optional gateway check) with alert
states, and the recorded history that `watch` wrote. Missing history is reported as such.

**Why this priority**: valuable but secondary to the inventory; it reuses F03 data unchanged.

**Independent Test**: with a temporary state directory holding a short recorded history,
load the resources page and compare its states and values with `status --json`; the state
directory is byte-for-byte unchanged afterwards.

**Acceptance Scenarios**:

1. **Given** a session, **When** the operator opens the resources page, **Then** it shows the
   same metrics, states and reasons as `status`, with the sample time.
2. **Given** no recorded history, **Then** the history section says that no history is
   recorded and how to record it (`watch`), and rates show insufficient history.
3. **Given** a configured loopback gateway probe, **Then** the page shows the probe result
   that `status` would show and the dashboard makes no other outbound request.

---

### User Story 4 - See the audit history (Priority: P2)

The operator browses the audit ledger: which plans were created and executed, which actions
were taken or skipped, and their outcomes, as `audit` shows them. A damaged ledger is reported,
never repaired or hidden.

**Why this priority**: auditability is a core safety property (Principle VII); seeing it in
the dashboard prepares the ground for F07 without adding any action.

**Independent Test**: with a temporary state directory holding plans and audit records made by
the CLI against fixtures, load the audit page and compare it with `audit --json`; then damage
a ledger line and check the page reports the damage.

**Acceptance Scenarios**:

1. **Given** a session and a ledger, **When** the operator opens the audit page, **Then** the
   records match `audit` in order, with outcomes and redacted details.
2. **Given** a damaged ledger, **Then** the page reports where it is damaged, as `audit` does,
   and nothing is written.
3. **Given** a long ledger, **Then** the page shows a bounded number of records per page with
   a way to see older ones.

---

### User Story 5 - Use the dashboard remotely through Tailscale (Priority: P3)

The operator wants to check a machine from their laptop. The documentation shows how to run
`serve` on loopback and expose it to their own tailnet with `tailscale serve`. A direct bind to
the machine's exact tailnet address is also possible. Public exposure (funnel), LAN addresses
and wildcards are refused or documented as unsupported.

**Why this priority**: remote use matters for headless hosts but adds no new code path beyond
the bind rules and Host allowlist of User Story 1.

**Independent Test**: documentation review plus tests that a non-tailnet, non-loopback
`--listen` value is refused and that the Host allowlist accepts the names the documented route
uses. A live tailnet check is optional and recorded as unverified when no tailnet is available.

**Acceptance Scenarios**:

1. **Given** the documentation, **When** an operator follows it, **Then** the dashboard is
   reachable only from their tailnet through `tailscale serve`, still behind login.
2. **Given** `--listen` set to an address of a Tailscale interface on this host, **Then**
   `serve` starts there with every control of User Story 1; **Given** any other non-loopback
   address, **Then** it refuses.
3. **Given** a host where tailnet interfaces cannot be determined, **Then** a non-loopback
   `--listen` is refused with that reason.

### Edge Cases

- The token file exists from an earlier run: `serve` replaces its content with a new token;
  the old token no longer works.
- The token is not used within its validity period: login with it is refused; restarting
  `serve` issues a new one.
- The token file location is not private (wrong owner or mode) or cannot be written: `serve`
  refuses to start.
- Two `serve` processes on the same state directory: each start writes a new token, so the
  token file only ever holds the latest one. No token works for a server that did not create
  it (see Assumptions).
- The port is in use: `serve` exits with a clear error.
- The state lock is held by another command at start (for example `watch` recording or
  `apply` running): `serve` retries briefly, then exits with "state lock busy" (exit 6, as other commands do)
  without writing a token.
- A request with an absolute-form target, an over-long header or body, or a slow client: it is
  refused or times out within the limits.
- Many page loads at once: collections are shared and bounded; the dashboard does not start one
  collection per request.
- The browser has JavaScript disabled: every page still works.
- The audit ledger or history is being written by the CLI while the page loads: the page shows
  what is complete and marks an in-progress tail, without taking the state lock.
- Repeated failed logins: they are slowed or refused for a while; the token is not consumed by
  failed attempts.
- `serve` is interrupted: it stops listening, ends all sessions and exits; it deletes nothing.
- A request names a path outside the dashboard (for example `../`), or a process id that is
  not in the current inventory: 404, with no file access outside embedded assets.

## Requirements *(mandatory)*

### Functional Requirements

#### Listening and bind rules

- **FR-001**: The system MUST provide a `serve` command that starts the dashboard in the
  foreground and stops on interrupt.
- **FR-002**: By default `serve` MUST listen only on a loopback address (127.0.0.1) and the
  `--listen` port (default 7341), and MUST print the address it listens on.
- **FR-003**: `serve` MUST accept a listen address option. It MUST accept a loopback address,
  or an exact address currently assigned to a Tailscale interface on this host. It MUST refuse
  wildcard addresses, any other private, link-local or public address, and hostnames, before
  listening, with a clear error and a non-zero exit status.
- **FR-004**: When tailnet interfaces cannot be determined on the host, `serve` MUST refuse any
  non-loopback listen address and say why (fail closed).
- **FR-005**: `serve` MUST NOT offer a way to disable authentication or the Host, Origin or
  CSRF checks.
- **FR-006**: `serve` MUST NOT start any outbound network connection of its own. The optional
  loopback gateway probe configured for `status` (F03) is the only outbound request, and only
  when configured.

#### Login token and sessions

- **FR-007**: At each start, `serve` MUST create a new login token with at least 128 bits of
  randomness and write it to the owner-only token file in the private state directory,
  replacing any earlier token (constitution v1.4.0 dashboard-authentication exception).
- **FR-008**: `serve` MUST print the token file's path, never the token. The token MUST NOT
  appear in any page, URL, log, error message or command output.
- **FR-009**: A token MUST be usable for exactly one successful login and MUST expire if it is
  not used within a bounded period. Failed login attempts MUST NOT consume it.
- **FR-010**: A successful login MUST issue a session identified by a random cookie that page
  scripts cannot read and that browsers do not send on cross-site requests.
- **FR-011**: Sessions MUST live only in the server's memory, MUST expire after a bounded idle
  period and a bounded total lifetime, and MUST all end when `serve` stops.
- **FR-012**: Logout MUST end the session immediately.
- **FR-013**: Repeated failed login attempts MUST be limited (slowed or refused for a period).
- **FR-014**: A token or session comparison MUST NOT reveal through timing how much of a guess
  was right.

#### Request checks

- **FR-015**: Every request MUST pass a Host check before anything else: the Host header must
  name the listen address and port, `localhost` with that port for loopback listeners, or the
  host names of the documented Tailscale route. Other requests MUST be refused with 421 or 403.
- **FR-016**: Every request other than the login page, the login submission and embedded
  static assets MUST require a valid session; without one it MUST be refused with 401 and no
  data. Unauthenticated pages MUST show nothing about the host.
- **FR-017**: Every state-changing request (in this feature only login and logout) MUST carry
  an Origin header naming the dashboard itself; a missing or other Origin MUST be refused with
  403.
- **FR-018**: Every state-changing request MUST carry a valid CSRF token tied to the session
  (or, for login, to the login form); a missing or invalid token MUST be refused with 403.
- **FR-019**: Every state change MUST use a method other than GET; GET requests MUST NOT change
  any state.

#### Read-only behaviour

- **FR-020**: The dashboard MUST NOT offer any action other than login and logout: no signals,
  plan creation or execution, file changes, configuration changes or remote requests. An
  option to enable actions MUST NOT exist in this feature.
- **FR-021**: Apart from the token write allowed by constitution v1.4.0 (creating the private
  state directory and its lock under the existing rules when absent, and one atomic write of
  its own token file through the fixed temporary `dashboard-token.tmp`, serialized by the state
  lock taken without waiting and released when the write ends), `serve` MUST NOT create,
  change, move or delete any file. Page and authentication requests MUST NOT take or probe the
  state lock.
- **FR-022**: `serve` MUST NOT send signals to any process other than its own short-lived
  read-only helpers (the existing helper rules of F01 and F03).
- **FR-023**: Read-only behaviour MUST be proven by tests against the built binary (state
  directory and HOME unchanged except the token file, and the state directory and lock file
  when absent before; fixtures unsignalled), not by naming.

#### Redaction

- **FR-030**: Every page MUST apply the same redaction as the CLI to process arguments,
  executable paths, environment information, URLs with credentials and secret-bearing paths.
- **FR-031**: Environment values of other processes MUST NOT be shown (names only, as in the
  CLI).
- **FR-032**: Error pages and any server log MUST NOT include request bodies, cookies, tokens
  or unredacted process details.
- **FR-033**: Every page MUST escape all data it shows, so that process names or arguments
  cannot inject markup or script.

#### Views

- **FR-040**: The dashboard MUST show the process inventory with the same information as
  `scan`: harness, classification, protection, ownership, reasons and evidence, with redaction.
- **FR-041**: The dashboard MUST show one process's explanation with the same information as
  `explain`, including when the process is gone or changed identity.
- **FR-042**: The dashboard MUST show host resources, alert states, agent resource view,
  growth and the optional gateway check with the same information as `status`, and the
  recorded history summary.
- **FR-043**: The dashboard MUST show the audit history with the same information as `audit`,
  including damage reports, in bounded pages.
- **FR-044**: Every page MUST state when its data was collected. Unavailable, partial,
  unknown and stale data MUST be shown as such, with the reason, and never as healthy.
- **FR-045**: Pages MUST refer to processes and records only by references from the current
  data (for example a process identity from the current inventory); an unknown reference MUST
  give 404.
- **FR-046**: The dashboard MUST read the state directory (history and audit) without writing
  to it or taking the lock, and MUST tolerate concurrent writers: an incomplete final record is
  shown as possibly in progress, never as damage and never hidden.
- **FR-047**: Pages MUST work without JavaScript; any script MUST only enhance a page that
  already works.

#### Pages and resources

- **FR-050**: All pages, styles and scripts MUST be embedded in the binary; no page MUST load
  anything from another origin.
- **FR-051**: Every response MUST carry headers that forbid framing, content sniffing and
  referrer leakage, set a restrictive content security policy (no inline script, no
  other-origin content), and forbid caching of authenticated pages.
- **FR-052**: The server MUST bound request header size, body size, read and write time and
  idle connection time.
- **FR-053**: Data collection MUST be shared: concurrent page loads MUST reuse one collection,
  and a collection MUST be reused for a short bounded interval before a new one starts.
- **FR-054**: The number of concurrent collections MUST be bounded (one per data kind), each
  with the existing time limits.
- **FR-055**: `serve` MUST refuse to start when the token location or state directory is not
  private, as the other state commands do, or when the existing token file or a leftover
  temporary is a symbolic link, not a regular file, not owned by the user, or has more than one
  hard link (fail closed; nothing is repaired or widened).

#### Documentation and diagnostics

- **FR-060**: The documentation MUST describe the remote route (`serve` on loopback, exposed
  to the operator's tailnet with `tailscale serve`), the direct tailnet bind, and that public
  exposure (Tailscale Funnel), LAN and wildcard binds are unsupported and refused.
- **FR-061**: `doctor` MUST report whether a dashboard can start with the current settings
  (state directory and token location private, listen address allowed) without starting one.

### Key Entities

- **Login token**: a random secret created at each start; owner-only file; single successful
  use; expiry.
- **Session**: an in-memory record created by login; random identifier in a cookie; CSRF
  token; idle and total expiry; ended by logout or stop.
- **Listen address**: loopback by default; or an exact local Tailscale interface address;
  everything else refused.
- **Allowed hosts**: the Host values accepted for the listen address and the documented route.
- **Page data**: a collection result (inventory, explanation, status, audit page) with its
  collection time and availability states; shared between requests for a short interval.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: Against the built binary, 100% of AP-5 probes give the required result: no
  session → 401; bad Host → 421 or 403; cross-origin login or logout → 403; missing or wrong
  CSRF token → 403. Each refused request returns no host data.
- **SC-002**: 100% of disallowed listen values in the test set (wildcards, LAN, link-local,
  public, hostnames, a non-tailnet address) are refused before listening, and nothing accepts
  connections afterwards.
- **SC-003**: A login token works exactly once; 0 logins succeed with a used, expired or
  replaced token.
- **SC-004**: Across every dashboard test, 0 processes are signalled and 0 files change in the
  state directory or HOME other than the token file (and the state directory and its lock file
  when they did not exist); no `dashboard-token.tmp` remains.
- **SC-005**: 0 planted fixture secrets (in arguments, executable paths and URLs) appear in any
  page, response header, log or command output; the login token appears in none of them.
- **SC-006**: For the same fixtures, the inventory, explanation, resources and audit pages show
  the same classifications, states and records as `scan`, `explain`, `status` and `audit`.
- **SC-007**: With 50 concurrent page loads, at most one collection per data kind runs at a
  time, and every page loads within 10 seconds on a host with at least 700 processes.
- **SC-008**: Every page states its collection time, and 100% of unavailable or unknown values
  in the test fixtures are shown as such, never as healthy.
- **SC-009**: Every response carries the required security headers, and no page references
  another origin.
- **SC-010**: A browser visual check of each page (logged out and logged in) shows readable,
  correctly rendered pages without script errors, recorded as screenshots.

## Assumptions

- Token lifecycle (settled in research R3): a new token at each start replaces the previous
  one; it expires after 10 unused minutes; logging in from a second browser needs a new token,
  which means restarting `serve` (there is no re-issue command).
- The token file is written once, at start, and is neither deleted nor rewritten when `serve`
  stops (constitution v1.4.0 allows only the start-up write); a stale token is useless because
  it was consumed, expired or replaced, and consumption and expiry live in memory (research R3).
- Sessions are in memory only; restarting `serve` logs everyone out.
- Running two dashboards on one state directory is not a supported use. Each start writes its
  own new token; the earlier server keeps its sessions but its unused token is lost from the
  file, so it accepts no new logins (fail closed: it never accepts the newer value). No marker
  file is created (FR-021).
- The server speaks plain HTTP on loopback; HTTPS for remote use comes from `tailscale serve`.
  The server does not terminate TLS itself.
- Plans are visible through the audit history only; separate plan pages are left to F07.
- Linux: `serve` works on loopback; tailnet address detection may be partial and fails closed.
- One operator per machine; there are no user accounts or roles.
- The browser visual check is run locally against the built binary; CI runs the HTTP-level
  checks.

## Out of Scope

- Any action other than login and logout, including enabling actions (F07).
- Notifications and scheduled monitoring (F08); remote providers (F10).
- TLS termination by the server, multi-user accounts, single sign-on.
- Public exposure (Tailscale Funnel or any public bind).
