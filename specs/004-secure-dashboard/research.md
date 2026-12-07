# Research: Secure Read-Only Dashboard (F04)

Each entry records a decision, why, and the alternatives considered. Requirement IDs refer to
`spec.md`.

## R1 — Server stack

- **Decision:** a new package `internal/dashboard` using the Go standard library only:
  `net/http` (server, handlers), `html/template` (pages, contextual escaping), `embed`
  (templates and one stylesheet). No JavaScript in this feature.
- **Rationale:** constitution Principle X and the technology constraints name exactly this
  stack. `html/template` escapes by context, which covers FR-033. Every page works without
  script (FR-047), so the content security policy can forbid scripts entirely.
- **Alternatives:** a router or session library (rejected: new dependency without need); a
  single-page app (rejected: Node toolchain, larger attack surface).

## R2 — Listen address validation (FR-002…FR-004)

- **Decision:** default `127.0.0.1:7341`. `--listen <ip:port>` takes a literal IP only.
  Accepted: any loopback address (`127.0.0.0/8`, `::1`), or an address that is (a) inside the
  Tailscale ranges `100.64.0.0/10` or `fd7a:115c:a1e0::/48` and (b) assigned to an interface
  of this host at start. Everything else is refused with exit 5 (refused) before listening:
  wildcards, other private, link-local and public addresses, and any hostname. If the
  interface list cannot be read, every non-loopback address is refused with that reason.
- **Rationale:** D-12 and G2. A literal IP avoids DNS answers that change between check and
  bind. Checking that the address is assigned locally prevents binding to a remote tailnet
  peer's address by mistake (the bind would fail anyway) and documents intent.
- **Limitation (recorded):** the CGNAT range `100.64.0.0/10` is also used by some other VPNs
  and carrier networks. An address there that is assigned locally but not by Tailscale would be
  accepted. Login, Host, Origin and CSRF checks still apply. Detecting the Tailscale interface
  by name is not reliable across platforms (`utun*` on macOS) and is not used.
- **Alternatives:** asking the Tailscale daemon (rejected: outbound connection, new
  dependency); allowing any private address with authentication (rejected: D-12 refuses LAN).

## R3 — Login token (FR-007…FR-009, FR-014)

- **Decision:** 32 random bytes from `crypto/rand`, base64url-encoded. Written once, at start,
  under constitution v1.4.0's dashboard-authentication exception (DR-019):
  1. check the state directory with the existing private-directory rules (creating it when
     absent);
  2. take the existing state lock (`state.Dir.Lock`, non-blocking), retrying for at most 2 s;
     still busy → refuse to start (exit 6, "state lock busy", as the existing CLI
     uses for a busy lock), nothing written;
  3. `lstat` `dashboard-token` and `dashboard-token.tmp`: each must be absent or a regular,
     owner-owned file with one hard link, else refuse (exit 5); a valid leftover
     `dashboard-token.tmp` from an interrupted write is removed;
  4. create `dashboard-token.tmp` with `O_WRONLY|O_CREAT|O_EXCL|O_NOFOLLOW`, mode 0600, write,
     `fsync`, rename over `dashboard-token`, `fsync` the directory; on any error remove the
     temporary. The existing `state.ReplaceFileAtomic` is not used: its random temporary
     names could leave several unrecognisable remnants after interruptions, which the
     constitution's fixed-name rule excludes;
  5. release the lock.
  The server keeps only a SHA-256 of its own token and compares with `crypto/subtle`; it never
  accepts a value it did not generate. Valid for one successful login and for 10 minutes;
  consumption and expiry are in memory and never touch the file. `serve` prints the file path,
  never the token. The file is not deleted at exit.
- **Re-issue:** restarting `serve` issues a new token. A second browser needs a restart.
  (An explicit re-issue command would be a writing command outside this read-only scope.)
- **Two servers on one state directory:** the lock serializes the two writes; the later start
  replaces the file; the earlier server's unused token is lost, so it accepts no new logins
  and never accepts the newer value (fail closed). No marker file is added and the lock is not
  held for the server's lifetime, so `watch`, `plan` and `apply` are not blocked (FR-021).
- **Alternatives:** printing the token (rejected: FR-008, SC-8); a token in the URL (rejected:
  history, referrer and log leakage); a long-lived password (rejected: D-12 one-time token).

## R4 — Sessions and cookies (FR-010…FR-012)

- **Decision:** in-memory map from a SHA-256 of a 32-byte random session ID to a session (CSRF
  token, created, last seen). Idle expiry 30 minutes, total lifetime 12 hours, at most 16
  sessions (oldest ended first). Cookie `agent_reaper_session`: `HttpOnly`,
  `SameSite=Strict`, no `Domain`, no `Max-Age` (session cookie), and
  `Path=/s/<prefix>/`, where `<prefix>` is a second 32-byte random value per session.
  Authenticated pages live only under that prefix and a session is accepted only there.
- **Port isolation (DR-021):** browsers ignore ports when matching cookies, so a `Path=/`
  cookie would also be sent to any other service on the same host name (for example a dev
  server on `localhost:3000`), which could replay it. The `__Host-` prefix needs `Secure`
  and so cannot be used on plain loopback HTTP; a per-port cookie name is still sent to every
  port. Scoping the cookie to a secret path means the browser sends it only when it requests
  that path, which other services never see (no other-origin links, `Referrer-Policy:
  no-referrer`). The prefix appears in the address bar and history; it is not a credential
  on its own (the cookie is still required).
- **Secure flag:** not set. On loopback the server speaks plain HTTP, and browsers would not
  send a `Secure` cookie back. Behind `tailscale serve` the browser connection is HTTPS but the
  server cannot know that without trusting a forwarded header. The cookie is still confined to
  the exact host by having no `Domain` and is never sent cross-site.
- **Alternatives:** signed stateless cookies (rejected: cannot be revoked by logout);
  persistent sessions (rejected: writes files).

## R5 — Request checks and their order (FR-015…FR-019)

Handler chain, outermost first:

1. Security headers on every response (R6).
2. Request limits (R8).
3. Host check: the `Host` header, lower-cased, must equal one of the allowed hosts (R5a),
   else **421** with a plain body. Runs before any routing, so a rebinding page gets nothing.
4. Method rules: only `GET`/`HEAD` for pages and assets, `POST` for `/login` and `/logout`;
   others 405.
5. For `POST`: Origin check, then CSRF check. A missing or non-matching `Origin` → **403**.
   The `Origin` must equal `http://<host>` for loopback hosts or `https://<name>` for allowed
   tailnet names. A missing or wrong CSRF form field → **403**.
6. Authentication: everything except `GET /login`, `POST /login` and `/static/*` needs a
   valid session, else **401** with the login page body (no host data).
7. Login rate limit (R7) on `POST /login`.

### R5a — Allowed hosts

- Listener `127.0.0.1:P`: `127.0.0.1:P` and `localhost:P`. Listener `[::1]:P`: `[::1]:P` and
  `localhost:P`. A tailnet listener `ip:P`: that exact `ip:P`. On port 80 the same names
  without the port are accepted too (browsers omit the default port from `Host` and
  `Origin`).
- `--allow-host <name>` (repeatable) adds a DNS name for the `tailscale serve` route, accepted
  with no port (HTTPS default) or with the listen port. Validated as a lower-case DNS name with
  at least one dot, no wildcard, no IP literal.

### R5b — CSRF tokens

- Login form: a random token placed in a short-lived pre-session cookie
  (`agent_reaper_login`, `HttpOnly`, `SameSite=Strict`, 10 minutes) and in a hidden field;
  both must match (double submit, bound to the server's memory of issued login nonces).
- Logout and any later state change: the session's CSRF token in a hidden field.

## R6 — Security headers (FR-051)

On every response: `Content-Security-Policy: default-src 'none'; style-src 'self';
img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'`,
`X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`,
`Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`,
`Cache-Control: no-store` (assets: `no-store` too, for simplicity), and
`Permissions-Policy` with every feature denied.

## R7 — Login rate limiting (FR-013)

- **Decision:** a single global limiter: after 5 failed logins within 1 minute, every login is
  refused with 429 for 60 seconds. Failed attempts never consume the token.
- **Rationale:** there is one operator; a 256-bit token cannot be guessed, so the limiter
  mainly bounds work and log noise.

## R8 — Bounded resources (FR-052…FR-054)

- **Server:** `ReadHeaderTimeout` 5 s, `ReadTimeout` 10 s, `WriteTimeout` 30 s,
  `IdleTimeout` 60 s. Two header limits (DR-020): the dashboard's handler limits the request
  line and headers *as parsed* to 16 KiB (whitespace net/http trims from values is not
  counted) and answers 431 with the security headers; net/http's `MaxHeaderBytes` (64 KiB,
  plus its fixed 4 KiB allowance, so 68 KiB of raw request head) is the raw backstop. Bodies
  are limited to 4 KiB (read in full, bounded, before routing, whatever the method);
  absolute-form request targets are refused. Requests net/http rejects itself before any
  dashboard code runs (a raw head over 68 KiB, or a malformed request) get its fixed
  plain-text 431 or 400, with no content and without the dashboard's security headers. A
  custom HTTP parser to close that gap was rejected (more risk than it removes).
- **Collections:** one shared cache per data kind (inventory, status, audit). A request
  reuses a result younger than 5 seconds; otherwise it joins an in-flight collection or
  starts one (single flight). At most one collection per kind runs. Each uses the existing
  collector budgets under a server-owned context limited to 20 seconds (below the
  30-second write timeout), not tied to any single request, so one client disconnecting
  never cancels a collection other requests are waiting for.
- **Rationale:** a refresh storm cannot start unbounded scans (SC-007).

## R9 — Read-only state access (FR-021, FR-046)

- **Decision:** history is read through the existing `monitor.Status` view (read-only, no
  lock). The audit ledger is read with the existing ledger reader, but without
  `LockHeld`: an incomplete final line is shown as "possibly in progress", a complete
  invalid line as damage. Anchor problems that a concurrent append could cause are re-read
  briefly: growth between re-reads means a writer is active; unchanged, they are listed as
  unconfirmed, with a pointer to the locked `audit` for the definitive check (DR-022).
- **Rationale:** `LockHeld` takes a brief shared `flock` probe. Repeated page loads could make
  a CLI `apply` or `plan` fail with "state lock busy". Page and authentication requests must
  not take or probe the lock (FR-021); only the start-up token write takes it (R3).
- **Alternatives:** reusing the CLI `audit` path unchanged (rejected for the reason above).

## R10 — Page data and redaction (FR-030…FR-033, FR-040…FR-045)

- **Decision:** pages render the existing report documents, which are already redacted and
  shortened by the CLI code: `report.BuildDocument` (scan), `report.BuildExplainDocument` (explain; exported from
  `report.WriteExplainJSON` without output change),
  `report.Status` (status), and a new exported audit document builder extracted from
  `report.WriteAudit` (no output change for the CLI). Process pages use the reference
  `<pid>-<start time>` from the current inventory; anything else is 404.
- **Rationale:** one redaction path for CLI and dashboard; SC-006 compares like with like.

## R11 — Network lint (Principle V)

- **Decision:** extend `test/lint` `netAllowed` with the dashboard's HTTP-facing files only:
  `net`/`net/netip` in `listen.go`; `net/http` in `server.go`, `guard.go` and `pages.go`
  (task T002). The existing guard keeps every other file free of
  network packages; a new lint test asserts the dashboard has no outbound client
  (`http.Client`, `http.Get`, `net.Dial*`).

## R12 — Diagnostics and documentation (FR-060, FR-061)

- `doctor` gains a `dashboard` row: whether the state directory is usable for the token file
  and whether the default listen address is allowed; it starts nothing.
- `docs/dashboard.md` describes `serve`, the token file, the `tailscale serve` route
  (`tailscale serve --bg http://127.0.0.1:7341` with `--allow-host <machine>.<tailnet>.ts.net`),
  the direct tailnet bind, and that Funnel, LAN and wildcard binds are unsupported.

## R13 — Visual check (SC-010)

- **Decision:** a local browser check against the built binary with screenshots of each page,
  logged out and logged in, using a browser already on the machine (no installation). If no
  browser automation is available, the check is recorded as not run with that reason. CI runs
  the HTTP-level checks.
