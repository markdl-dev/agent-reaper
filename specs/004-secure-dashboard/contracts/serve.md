# Contract: `agent-reaper serve` and the dashboard HTTP surface

## Command

```text
agent-reaper serve [--listen <ip:port>] [--allow-host <name>]... [--state-dir <dir>] [--policy <path>]
```

- Foreground; stops on interrupt (SIGINT/SIGTERM): stops listening, ends sessions, exits 0.
  An interrupt while start-up waits for the state lock also exits 0, with nothing written.
- Prints, to stdout, one line each: the URL it listens on (`http://127.0.0.1:7341/`), the
  token file path, the token expiry. Never the token. With port `0` the system picks a free
  port; the printed URL and the allowed hosts use the port actually bound.
- There is no `--allow-actions` and no option that disables a check (FR-005, FR-020).

Exit codes (existing table):

| Code | When |
| --- | --- |
| 0 | stopped by interrupt |
| 1 | runtime error (port in use, listener failure) |
| 2 | usage error (bad flag, invalid `--allow-host`, `--listen` not of the form `<host>:<port>` or a port outside 0–65535) |
| 4 | policy invalid |
| 6 | busy: the state lock was still held by another command after 2 s at start; nothing written |
| 5 | refused: listen address not allowed (including a well-formed `<host>:<port>` whose host is not a literal IP); tailnet interfaces unknown for a non-loopback address; state directory not private; token file or `dashboard-token.tmp` is a link, not a regular file, not owned by the user, or multiply linked |

## HTTP routes

| Method | Path | Auth | Response |
| --- | --- | --- | --- |
| GET | `/login` | none | login form (CSRF field, sets `agent_reaper_login`) |
| POST | `/login` | Origin + login CSRF | success: sets `agent_reaper_session`, 303 to `/s/<prefix>/`; bad token: 401 with form; rate-limited: 429 |
| POST | `/s/<prefix>/logout` | session + Origin + session CSRF | 303 to `/login`; session ended; without a valid session for that prefix the CSRF field cannot be validated: 403 |
| GET | `/` | session | always the login page (401): the session cookie is never sent here |
| GET | `/s/<prefix>/` | session | process inventory |
| GET | `/s/<prefix>/process/<pid>-<start>` | session | explanation; unknown reference 404 |
| GET | `/status` | session | resources, alert states, history summary |
| GET | `/audit?page=<n>` | session | audit records, newest first, 100 per page |
| GET | `/static/style.css` | none | embedded stylesheet |
| any other | | | 404 (after the Host and auth checks) |

`<prefix>` is the session's own secret path prefix (32 random bytes, base64url), issued at
login. A session is accepted only under its own prefix; anywhere else the request is
unauthenticated (401). Browsers send cookies to every port of a host name, so scoping the
session cookie to this path keeps it from other services on `127.0.0.1` or `localhost`
(DR-021). Status and audit pages (increment B) live under the same prefix.

## Refusals (AP-5)

| Condition | Status | Body |
| --- | --- | --- |
| `Host` not allowed (any route) | 421 | plain text, no host data |
| no valid session (protected route) | 401 | login page, no host data |
| `POST` with missing or foreign `Origin` | 403 | plain text |
| `POST` with missing or wrong CSRF field | 403 | plain text |
| method not allowed for route | 405 | plain text |
| request line and headers over 16 KiB as parsed / body over 4 KiB (any method) / absolute-form target | 431 / 413 / 400 | plain text |

Header limits (DR-020): 16 KiB applies to the request line and headers as parsed
(whitespace trimmed from values is not counted); the raw request head is bounded by the Go
standard library at 68 KiB (`MaxHeaderBytes` 64 KiB plus its 4 KiB allowance).

The security headers below are on every response the dashboard writes. Exception: a request
the Go standard library rejects itself before any dashboard code runs (a raw head over
68 KiB, or a malformed request) gets its fixed plain-text 431 or 400, which has no content
and none of these headers.

Checks run in the order Host → method → Origin/CSRF (POST) → session → handler.

## Response headers (every response the dashboard writes)

`Content-Security-Policy: default-src 'none'; style-src 'self'; img-src 'self';
form-action 'self'; frame-ancestors 'none'; base-uri 'none'`, `X-Content-Type-Options:
nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`,
`Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`,
`Cache-Control: no-store`, `Permissions-Policy` denying every feature.

## Cookies

| Name | Attributes |
| --- | --- |
| `agent_reaper_login` | `HttpOnly; SameSite=Strict; Path=/login; Max-Age=600` |
| `agent_reaper_session` | `HttpOnly; SameSite=Strict; Path=/s/<prefix>/` (no `Domain`, no `Secure`; see research R4 and DR-021) |

## Pages

Every page shows its collection time and renders availability states (`ok`, `partial`,
`unavailable`, `unknown`, `insufficient_history`, stale) as text, never as healthy. All data
comes from the same documents as the CLI JSON output and is escaped by context.

## `doctor`

New row `dashboard`: `available` when the state directory can hold a private token file and
the default listen address is allowed; otherwise `unavailable` with the reason. Nothing is
started or written.
