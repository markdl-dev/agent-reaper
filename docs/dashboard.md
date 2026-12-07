# Dashboard

`agent-reaper serve` starts a read-only browser dashboard in the foreground. It shows the
same data as the CLI: the process inventory (`scan`), one process's explanation
(`explain`), host resources with alert states, the agent view, growth and the optional
gateway check with the recorded history (`status`), and the audit ledger (`audit`). It offers
no actions: it sends no signals, creates no plans and changes no file other than its own
login token file.

## Start and log in

```sh
agent-reaper serve                         # http://127.0.0.1:7341/
agent-reaper serve --listen 127.0.0.1:8080
```

At each start `serve` writes a new one-time login token to `dashboard-token` in the private
state directory (mode 0600; `--state-dir` or the default location) and prints the URL, that
file's path and the token's expiry. It never prints the token. Open the URL, paste the token
from the file and log in. The token works for one login within 10 minutes of start; a second
browser needs a restart of `serve`. Failed logins do not use up the token; after five failures
within a minute, logins are refused for a minute.

After login the pages live under a random per-session path (`/s/<prefix>/`). The session cookie
is `HttpOnly`, `SameSite=Strict` and scoped to that path, so other services on the same host
name (for example a dev server on `localhost:3000`) never receive it. Sessions live only in
memory: they end on logout, after 30 idle minutes, after 12 hours, or when `serve` stops.

Stop with Ctrl-C (exit 0). The token file stays; it is useless once used, expired or replaced.

## What the token file write may do

`serve` follows the constitution's dashboard-authentication exception (DR-019): it may create
the private state directory and its lock when they are absent, and writes the token once per
start through the fixed temporary `dashboard-token.tmp` while briefly holding the state lock.
It refuses to start (exit 5) when the state directory is not private or is a symbolic link, or
when `dashboard-token` or `dashboard-token.tmp` is a symbolic link, not a regular file, owned
by another user or hard-linked; nothing is repaired. If another command (`watch`, `plan`,
`apply`) holds the state lock for more than 2 seconds at start, `serve` exits 6 without
writing a token. Page and login requests never take or probe the state lock, so the dashboard
never blocks the CLI. Without the lock the audit page cannot always tell a write in
progress from damage: anchor problems that stay unchanged while it re-reads the ledger are
listed as unconfirmed, and `agent-reaper audit`, which takes the lock, gives the definitive
answer. `agent-reaper doctor` reports in its `dashboard` row whether `serve` could
start with the current settings, without starting it.

## Where it listens

`--listen` takes a literal IP address and port only:

- any loopback address (`127.0.0.1`, `::1`), the default;
- an exact Tailscale address assigned to this host (`100.64.0.0/10` or `fd7a:115c:a1e0::/48`),
  for a direct tailnet bind.

Everything else is refused at start with exit 5 and nothing listening: the wildcard addresses
`0.0.0.0` and `::`, LAN (private), link-local, multicast and public addresses, and host names.
If the host's interface list cannot be read, every non-loopback address is refused.

Limitation: the range `100.64.0.0/10` is also used by some other VPNs and carrier networks. An
address there that is assigned to this host but not by Tailscale is accepted; every request
still needs the login, Host, Origin and CSRF checks below.

## Remote use through Tailscale

The supported route keeps `serve` on loopback and lets `tailscale serve` provide HTTPS on the
tailnet:

```sh
agent-reaper serve --allow-host <machine>.<tailnet>.ts.net
tailscale serve --bg http://127.0.0.1:7341
```

Open `https://<machine>.<tailnet>.ts.net/` from another device on the tailnet. `--allow-host`
(repeatable) adds that DNS name to the accepted `Host` values; the browser's `Origin` must then
be `https://<name>`. The name must be a full DNS name with at least one dot; wildcards and IP
addresses are refused (exit 2).

Alternatively, bind directly to this host's own tailnet address
(`--listen 100.x.y.z:7341`); the connection is then plain HTTP inside the tailnet.

Unsupported and refused:

- **Tailscale Funnel** or any other public exposure: the dashboard is for one operator on their
  own machine or tailnet.
- **LAN or wildcard binds**: refused at start.
- **TLS in `serve` itself**: HTTPS comes from `tailscale serve`.

## Why the cookie has no `Secure` flag

On loopback the server speaks plain HTTP, and browsers would not send a `Secure` cookie back.
Behind `tailscale serve` the browser connection is HTTPS, but the server cannot know that
without trusting a forwarded header. The cookie is instead confined by `HttpOnly`,
`SameSite=Strict`, no `Domain` and the secret per-session path.

## Request checks

Every request passes, in order: the Host check (421 for any other host name), the method rules
(405), for form submissions the Origin check and the CSRF token (403), and the session (401 with
the login page, which shows nothing about the host). Every response the dashboard writes carries
a restrictive content security policy (no scripts, no other-origin content, no framing), no
caching, no referrer and no content sniffing. Request bodies are limited to 4 KiB and the
request line and headers, as parsed, to 16 KiB; the Go standard library refuses request heads
over 68 KiB itself (DR-020). The pages need no JavaScript.

Contract and details: `specs/004-secure-dashboard/contracts/serve.md`.
