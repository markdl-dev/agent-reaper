# Records and transitions

A filesystem incident binds stable volume identity, opening time and F03 evidence.
A request binds incident, volume, exact candidate identity, owner, correlation,
cooldown, evidence time, deadline, transition time and reason. Unknown facts block contact.
Reserve once under lock. Dispatch once. An interrupted reservation becomes unresolved.
Delivered → acknowledged or deferred → completion-claimed. Refusal or timeout escalates.
Only authenticated newer replies for this exact request may advance it. Verification
requires a later independent measurement. Incident recovery is separate from verification.

Future private snapshot limited to 1 MiB and 256 records, 14 days closed retention
or cooldown if longer. Lock without waiting. Reject malformed state, unsafe paths and
overflow. Never evict unresolved work. Limit a scan to 60 seconds and 10,000 entries,
a redacted request to 4 KiB and delivery to 5 seconds. Fail closed on any limit.
Audit intent and outcome separately. Retain no raw arguments, credentials or paths.

## Constraint references

- Storage.snapshot uses the private size, retention and record bounds above.
- Request.key combines incident, filesystem, candidate identity and owner. Record
  correlation, reservation time, cooldown expiry and deadline before sending.
- Delivery.payload is the authorized redacted review request subject to the byte
  and delivery time limits above.
- Reply.sequence starts at one and advances by exactly one per authenticated reply.
  Bind the recipient and request identifier before considering sequence or status.
- Measurement.identity must match the request's volume and candidate and the original
  baseline completion time. Record capacity before traversal and scan completion
  separately. To verify a claim, the baseline scan must finish before the claim,
  the next capacity reading must follow it and the scan must finish before expiry.
  Unknown allocation, removal, quarantine or availability cannot verify a claim.

- Sweep.bounds applies the scan ceilings above across up to 16 roots, depth
  1–64, ten largest files per root. A skipped entry makes coverage incomplete.
- Attribution.sources joins a fresh unique record to matching live process
  identity and working directory or handle evidence for the same target.
  Usage categories carry no authority.
- Review.id binds a single foreground snapshot and scope to approval and
  subsequent local responses. Stop after one hour or on invalid input.
  Local comparison requires complete observations and matching root identities.
  Each capacity timestamp must be present and no later than its scan completion.
  The local claim receipt time must fall strictly between completion of the
  first scan and the second capacity reading.

- Checkpoint.cursor binds the version, ordered scope, depth and next root.
  Each root carries a mount and identity digest, a stack of directory
  pages, inode ranges, pass totals, start time and metadata digests.
  A page stores a hashed component and inode, directory stamp, name
  count and digest, EOF flag and up to 32 child hints. No raw names.
  Fixed-width records bound decoding. See the [CLI limits](contracts/cli.md#increment-f).
