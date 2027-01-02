# F13 plan

One PR against main. Replay bounded stdin in internal/capacity. Dispatch
from internal/cli before policy lookup. Use Go's standard library on macOS
and Linux. Test the event trace before wiring the command. Revert the PR
to remove the command; there is no migration.

## Constitution check

I–II: no writes or plans. III–IV: require complete evidence and matching
identities; no process access. V–VI: cap input and event count, no network
or free-form output. VII–VIII: no executed actions, ledger or dashboard
changes. IX: synthetic fixtures first. X: a sequential event loop makes
the check and charge indivisible without locks. No exceptions needed.

Run the quickstart, race suite, formatting, vet, staticcheck and all three
cross builds. Require independent review and CI on the final head.
