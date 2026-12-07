# Data Model: Secure Read-Only Dashboard (F04)

All dashboard state is in memory except the token file (written once at start). Nothing here is persisted by the
dashboard other than `dashboard-token` (plus the private state directory and its `lock` file when they did not exist).

## ListenAddress

| Field | Rules |
| --- | --- |
| `IP` | Literal IP. Loopback (`127.0.0.0/8`, `::1`), or inside `100.64.0.0/10` or `fd7a:115c:a1e0::/48` **and** assigned to a local interface at start. Anything else is refused (exit 5). |
| `Port` | 0–65535. Default `7341`. `0` lets the system choose a free port (used by tests); the allowed hosts and printed URL use the bound port. |
| `Kind` | `loopback` or `tailnet`. |

Validation happens before any listener is created (FR-003, FR-004).

## AllowedHosts

| Field | Rules |
| --- | --- |
| `Hosts` | Set of lower-case `host[:port]` values derived from `ListenAddress` (R5a) plus each `--allow-host` name. |
| `AllowHost` (input) | DNS name, lower case, at least one dot, no `*`, not an IP literal, at most 253 bytes. Invalid values are a usage error (exit 2). |

## LoginToken

| Field | Rules |
| --- | --- |
| `Secret` | 32 random bytes, base64url. Never logged or rendered. |
| `Digest` | SHA-256 of the secret, kept in memory for comparison (`crypto/subtle`). |
| `IssuedAt` | Start time. |
| `ExpiresAt` | `IssuedAt` + 10 minutes. |
| `Used` | Set on the first successful login. |
| File | `<state>/dashboard-token`, mode 0600, regular file, one hard link, owner = invoking user. Replaced once at each start by an atomic write through `<state>/dashboard-token.tmp` (exclusive, no-follow, 0600) under the state lock (research R3); never deleted. A leftover temporary passing the same checks is removed by the next write. |

States: `issued` → `used` (successful login) or `expired` (time). Failed logins leave it
`issued`. State changes are in memory only; the file is not rewritten. A server accepts only
its own `Digest`; a file replaced by another server leaves this token unusable (fail closed).

## LoginNonce

| Field | Rules |
| --- | --- |
| `Value` | 32 random bytes, sent as cookie `agent_reaper_login` and hidden form field. |
| `ExpiresAt` | 10 minutes after issue. At most 64 outstanding; oldest dropped first. |

Consumed by the login attempt that presents it, successful or not.

## Session

| Field | Rules |
| --- | --- |
| `ID` | 32 random bytes in cookie `agent_reaper_session`; stored only as SHA-256. |
| `CSRF` | 32 random bytes; required in every state-changing form of the session. |
| `Prefix` | 32 random bytes; the session's pages live under `/s/<Prefix>/`, its cookie has that path, and it is accepted nowhere else (DR-021). |
| `CreatedAt`, `LastSeen` | Idle expiry 30 minutes; total lifetime 12 hours. |

Limits: at most 16 sessions (oldest ended first). Ended by logout, expiry or server stop.

## LoginLimiter

| Field | Rules |
| --- | --- |
| `Failures` | Failed login times within the last minute. |
| `BlockedUntil` | Set to now + 60 s after the 5th failure within a minute; logins get 429 until then. |

## PageData

| Kind | Source (existing code) | Reuse window |
| --- | --- | --- |
| `inventory` | `report.BuildDocument` over one collection + classification | 5 s, single flight |
| `process` | `report.BuildExplainDocument` over the same inventory collection, looked up by `ProcessRef` | inventory's |
| `status` | `report.Status` over `monitor.Status` (history read-only) | 5 s, single flight |
| `audit` | new exported audit document builder (from `report.WriteAudit`), ledger read without lock probe | 5 s, single flight |

Every `PageData` carries `CollectedAt` and its availability states unchanged (FR-044).

## ProcessRef

`<pid>-<start>` where `<start>` is the process start time from the current inventory
document as decimal Unix nanoseconds. A reference that is not in
the current inventory gives 404 (FR-045). A reference whose process changed identity shows
"changed identity", as `explain` does.

## AuditPage

| Field | Rules |
| --- | --- |
| `Page` | Integer ≥ 1 from the query string; invalid → 400. |
| `Size` | 100 records per page, newest first. |
| `InProgress` | Incomplete final line present, or anchor problems while the ledger grew between re-reads (shown as possibly in progress). |
| `Unconfirmed` | Only anchor problems that a concurrent append could cause, unchanged across the re-reads: every problem is listed, marked unconfirmed, with a pointer to the locked `audit` (DR-022). |
| `Problems` | Damage reports as in `audit`. |
