# 0003. Local disk evidence

Proposed 2027-01-02 for #43 H. The operator approved a local SQLite
timeline. Constitution 1.6.0 and the choice of driver need review.

History tells us when space fell. It cannot tell us who had a growing
file open for writing. Keep those observations in a separate, opt-in
store with its own short lifetime. A matching writable handle shows
access. The task declaration remains a claim.

The system SQLite shell reopens a pathname after validation. On the
test Mac it also returned zero for a requested hard heap limit. Use
`modernc.org/sqlite` v1.37.0 with `modernc.org/libc` v1.65.0 to enable
memory accounting before SQLite opens a connection. Check the 32 MiB
hard limit before attaching a read-only snapshot. This keeps CGO off
and adds the modules pinned in go.mod and go.sum to every build.

Watch holds the state lock and keeps the directory and database open.
It checks the schema and every row before deciding what can expire.
SQLite builds the next image in memory. Go syncs the old image to an
exclusively created journal, rechecks the names and contents, then
writes through the original database descriptor. It removes the journal
only after syncing the database and checking identities again. An
interrupted write can leave a journal. Readers and writers refuse it.
There is no automatic recovery or migration.

Each append can read and rewrite the full database. Revisit the driver
and journal design if that cost disrupts sampling or the engine can no
longer enforce its heap limit. See the [limits](../../specs/005-disk-requests/data-model.md#h)
and [fixture results](../../specs/005-disk-requests/verification.md).
Reverting leaves the directory inert. G can read the v1 sample history.
