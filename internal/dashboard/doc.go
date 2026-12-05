// Package dashboard implements `agent-reaper serve`: a server-rendered,
// read-only dashboard (spec 004). Its contract:
//
//   - It listens only on a loopback address or an exact tailnet address
//     assigned to this host (listen.go); it never opens an outbound
//     connection (test/lint TestDashboardHasNoOutboundClient).
//   - Every request passes the Host check first, every POST passes the Origin
//     and CSRF checks, and every page except the login form and the
//     stylesheet needs a session obtained with the one-time login token
//     (guard.go, auth.go).
//   - The only file it writes is its own token file, once at start, under the
//     state lock (constitution v1.4.0 dashboard-authentication exception;
//     FR-020…FR-022, FR-055). Page and authentication requests never take or
//     probe the state lock, send no signals and change no other file.
//   - Pages render the CLI's own redacted report documents, so the dashboard
//     shows the same data as scan and explain (FR-030…FR-033, FR-040…FR-045).
package dashboard
