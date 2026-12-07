# Dashboard

`serve` starts a read-only browser dashboard in the foreground. At each start it writes a new
one-time login token to `dashboard-token` in the state directory (0600) and prints that file's
path, never the token. After login the pages live under a secret per-session path
`/s/<prefix>/`: the process inventory (the same data as `scan`), one process's explanation
(the same as `explain`), host status with alert states and history (the same view as
`status`) and the audit ledger (the same records as `audit`). It offers no actions and refuses
unauthenticated, cross-origin and rebinding requests (F04 increment A, PR #36; increment B,
PR #38).

## Sub-features

- `listen-rules`: loopback (default `127.0.0.1:7341`) or this host's own Tailscale address;
  wildcard, LAN, link-local, public addresses and host names exit 5 before listening;
  `127.0.0.1:0` picks a free port and the printed URL shows it.
- `token-login`: the login form plus the token from the file gives a session (303 to
  `/s/<prefix>/`); the cookie is `HttpOnly; SameSite=Strict; Path=/s/<prefix>/`; the token
  works once, for 10 minutes.
- `inventory` and `explanation`: the `scan` and `explain` documents rendered as pages, with
  the collection time; only inventory rows can be opened.
- `status`: overall state, gateway check, history summary and alert states from the same
  `monitor.Status` view as `status`; no history shows "no history recorded yet".
- `audit`: the run's ledger newest first, 100 per page, details as `audit` prints them;
  `page` outside digits ≥ 1 is 400. Read without the state lock: an unfinished write shows as
  possibly in progress, unchanged anchor problems as unconfirmed (DR-022).
- `refusals` (AP-5): no session 401; the session cookie outside its prefix 401; a foreign
  Host 421; a cross-origin or CSRF-less POST 403.
- `logout`: ends the session; the old cookie then gets 401.
- `interrupt-stop`: SIGINT stops listening and exits 0; a busy state lock at start exits 6.
- `read-only`: the state directory gains only `dashboard-token` (and `lock` when it was
  absent); no fixture is signalled.

## How to get to it (user POV)

- `agent-reaper serve [--listen <ip:port>] [--allow-host <name>]... [--state-dir <dir>] [--policy <path>]`
- Open the printed URL, paste the token from the printed file path, browse, log out, Ctrl-C.

## Driving it with verify-reaper

Preconditions: `$V launch` and `$V doctor` passed; `curl` is installed. `$V cli -- serve` is
refused; use the dashboard commands below. Requests go only to the run's own loopback
listener.

- **Start.** `$V serve-start` (optionally `--policy @REPORT_POLICY@`, `--allow-host <name>`)
  runs `serve --listen 127.0.0.1:0 --state-dir @STATE@` in the background and prints its four
  start-up lines (URL, token-file path, expiry, read-only note). Evidence: `NNN-serve.*`.
- **Login.** `$V dash login` reads the token file through curl only (never printed or kept),
  and prints `POST /login 303 Location /s/<prefix>/` and the cookie attributes. The session
  cookie and prefix stay in run scratch; evidence shows `<prefix>` instead.
- **Inventory.** Start fixtures first (`$V fixture o orphan`, `mux`, `daemon`). `$V dash get
  inventory` prints the collection time and the rows of this run's fixtures only (other host
  processes never reach the evidence). Compare verdicts with `$V cli -- scan --json`.
- **Explanation.** `$V dash get process <label>` opens the fixture's link from the inventory
  page; status 200, the verdict, reason, protection and environment-name count.
- **Status.** `$V dash get status` prints the overall state, gateway check, history and the
  alert-state rows. Host-wide rows (memory, swap, load, file systems) stay; `agent:` rows are
  kept only for this run's live fixtures (full identity) and the embedded full report is
  withheld (it lists host processes). Compare with `$V cli -- status --json --state-dir @STATE@`.
- **Audit.** Make a plan first so the ledger has records:
  `$V cli -- plan --policy @APPLY_POLICY@ --state-dir @STATE@ --only <fixture pid>` (not
  applied). `$V dash get audit [page]` prints the page's records; compare with
  `$V cli -- audit --state-dir @STATE@`. `$V dash get audit 0` gives 400 (exit 1).
- **Refusals.** `$V dash probe` sends eight AP-5 requests and prints `ok` for each:
  `no-session 401`, `cookie-outside-prefix 401`, `bad-host 421`, `cross-origin-logout 403`,
  `missing-csrf-logout 403`, `wrong-csrf-logout 403`, `cross-origin-login 403`,
  `wrong-csrf-login 403`; no refused body carries a process row.
- **Logout and stop.** `$V dash logout` prints `303; the old session then gets 401`.
  `$V serve-stop` prints `stopped after INT: exit 0` (it escalates to TERM, then KILL, only
  while the recorded pid, start time and command line still match, and keeps tracking until
  the server is gone).
- **Read-only.** `$V state before` before `serve-start`, `$V state after` after `serve-stop`:
  the diff adds only `./dashboard-token` and `./lock`. `$V signals`: every fixture alive with
  `signals: none`. `$V cleanup` also stops a server still running.

## Gotchas

- One server per run: `serve-start` takes an atomic claim and refuses a second (even a concurrent one) until `serve-stop`.
- Stored explanation pages withhold ancestry entries that are not this run's fixtures.
- The token expires 10 minutes after start and works for one login: run `dash login` once per
  `serve-start`.
- The busy-lock refusal (exit 6) and the listen refusals are covered by the Go end-to-end tests
  (`test/e2e/dashboard_test.go`); `serve-start` always uses `127.0.0.1:0`.
- The printed token-file path is redacted like all output: a long random-looking path segment
  shows as `[REDACTED]`; the file is always `dashboard-token` in the state directory.
- Fixtures younger than the default grace period show `in-use`, as in `scan`.
- Take `$V state before` after any `plan` you make for the audit page; otherwise the diff also
  shows the plan's own `plans/` and `audit.*` files.
- Pages reuse a collection for 5 seconds: wait that long after a `plan` before
  `dash get audit`.
- The unconfirmed and in-progress audit states need a damaged or half-written ledger; they are
  covered by the Go tests (`TestAuditUnconfirmedTransientState`,
  `TestDashboardAuditMatchesCLI`), not driven here.
