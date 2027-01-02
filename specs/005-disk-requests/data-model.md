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

## Rapid loss

Watch stores the effective `max_gap` in each v1 sample record as
`loss_max_gap_ns` (integer nanoseconds, 10 seconds through one hour).
This is the only exception to the [history duration rule](../003-resource-monitoring/data-model.md).
For example, five minutes maps to `300000000000`. Both `interval` and
`state.interval` use seconds. Readers round both to the nearest nanosecond
and reject the record if they differ. The freshness check doubles the
rounded interval.
Older records without `loss_max_gap_ns` can supply readings but cannot
establish a previous crossing. The optional `loss_scopes` array holds up to eight entries.
Reject `null` and duplicate fields for both settings and inside each scope.
Reject unknown scope fields and any mix of gap and measurement fields,
even if a measurement field contains zero or an empty string.
Each scope in policy order stores an allowed kind and either a gap
(`budget_exhausted`, `timeout`, `disabled_after_timeout` or `incomplete`)
or a device, nonnegative allocated file bytes and a 16-digit hex digest
of path, device, inode and mount. Records without scopes still
supply filesystem readings. Existing lock, validation, line limit,
permissions, retention and pruning rules apply.

At 2^53 bytes, the next integer rounds to the same floating point value.
Store `exact_total_bytes` and `exact_available_bytes` whenever the respective
count reaches that boundary. Older records missing a required count still
feed pressure evaluation but break rapid-loss continuity. Each filesystem
object may supply each exact count once as an unsigned integer of at least
2^53. Omitted counts never carry over from an earlier sample. The decoder
rejects unknown fields in filesystem objects.
Zero and `null` invalidate the record. Reject counts that disagree with
the rounded reading or put exact available bytes above exact capacity.

When both readings exist, reject a record if available space exceeds
free space. Compare the rounded values because history has no exact free
count. A missing free reading leaves the record readable for pressure
but breaks rapid-loss continuity.

Use the first readable target per nonzero device. Walk backwards up to
15 minutes on the same boot and platform. Stop at a missing reading,
changed key, device or capacity, or a gap longer than the greater of
`max_gap` and twice the preceding interval. Use the newest tied peak.
Keep the device active while the fall exceeds 2,147,483,648 bytes.
Emit only on entry. A lost baseline starts a new comparison.

Watch uses the current policy for the current window. To suppress a repeat,
the previous sample must exceed the limit on the same device under both
its recorded policy and the current policy. For that sample's 15-minute
window, use the smaller `max_gap` before applying the twice-interval rule
at each step. This can require 30 minutes of history. Only the previous
comparison uses the extra 15 minutes. Watch ignores any `active_loss`
field in earlier records.

A crossing sample carries an optional `loss_claims` array in the same
v1 history line. Each entry pairs a readable device number (`device`)
with a random 128-bit `alert_id` in lowercase hexadecimal. A claim
reserves that alert for the recorder writing the line. It has no effect
on the rolling comparison. Omit the array when there are no claims.
Reject null or empty arrays, duplicate devices or IDs, invalid IDs,
devices without a usable reading and claims without `loss_max_gap_ns`.

After an append error, the recorder reopens history read-only under
the lock. It returns those alerts only if the last complete line matches
the attempted bytes, the newest sample time is unique and the sample
history passes validation with no unfinished tail. No other record
acknowledges delivery. If readback fails and the line later becomes
visible, the crossing may go unreported.

Pair only complete scopes at the same position with matching kind,
digest and affected device. Scope walks can run concurrently. Results
stay in policy order regardless of when each walk finishes.
The measurements cannot prove atomic snapshots, detect every reuse of an identifier
or establish physical allocation on shared storage. Signed changes
include decreases. Credit at most one increase, capped at net loss.
All host swap and process evidence stays outside that calculation.

## H

- Timeline.bounds allows an 8 MiB SQLite database with 4 KiB pages and
  one temporary journal of up to 8 MiB. The journal contains the previous
  database image. The page count in the SQLite header must match the
  number of 4 KiB pages in the open file. Before returning rows or
  pruning, check every frame's canonical encoding, timestamp, lineage
  and scope references. A host frame holds up to 64 devices with one
  volume and at most one crossing per device. Use G's first readable
  target per device. Reserve a slot for each of the first 64 alerts,
  then fill spare slots in target order. Preserve the order of both
  lists. Report `volumes_capped` for omitted devices and also
  `alerts_capped` for omitted crossings. The first marker requires
  64 volumes. The second requires the first marker and 64 crossings.
  Each crossing needs a matching volume, a loss
  above 2 GiB and an incident ID unique across the store. Check incoming
  IDs against all rows, including those about to expire. Validate stored
  and incoming losses before applying any retention limit. If the start
  frame has the same boot, device and volume ID, its available bytes
  must equal the crossing's available bytes plus the loss. Reject
  overflow even when the start frame is missing.
  Reject a gap that contradicts the evidence. A `sample_gap` frame
  has no file changes. A `changes_capped` frame has 64.
  Each scope ID and physical root ID must refer to one device per frame.
  Start with the slot's `allocated_bytes`. For each distinct changed file,
  reject `after_bytes` above the remaining bytes, then subtract it.
  A disappearance uses zero bytes.
  File-only frames carry neither volumes nor crossings. Keep at most
  24 hours, 4,096 frames and 3 MiB of payload.
  Limit each frame to 32 KiB. Check the 32 MiB SQLite hard heap limit
  before reading the snapshot. The 1.5-second append budget starts
  before state validation, capacity checks and locking. Check for
  cancellation before creating the lock file or changing timeline data.
  Open `lock` relative to the state directory used for the capacity check.
  On Linux, compare the `statx` mount IDs of each open file, its
  directory entry and the parent descriptor. Reject missing IDs and
  crossings for the lock, database and journal. Apply the same check
  to `timeline` unless it sits on another device. Even there, the
  directory descriptor and its name must agree on mount ID.
  Verify that the directory still names the same single-link lock file
  before creating `timeline`. Check again after the journal sync and
  byte comparison, immediately before the overwrite. Repeat before
  truncation, before removing the journal and before reporting success.
  Read back the journal through its descriptor before overwriting the
  database. Its length and bytes must match the old image. After syncing
  the database, compare it with the new image, including on first creation.
  Verify both images before journal removal. Leave the journal in place
  if a check fails.
  Allow 2 seconds per query including state lookup, reads, the final byte
  comparison and output. Require at least 64 MiB available on the state
  and timeline filesystems. Recheck both after serialization, before
  creating either file. Refuse any other file, schema or link.
- Task.identity binds five 128-bit lowercase hex identifiers to a PID
  and microsecond start time. Lineage contains the worker alone unless
  a root is declared. In that case it ends at a distinct live ancestor
  within eight processes, including the worker. PIDs cannot repeat and
  parents cannot start later than their children. Check lineage and read
  the boot ID before and after inspecting descriptors. Both boot readings
  must match the frame. A link requires process start at or
  before `observed_at` and `descriptor_at` at or after that observation.
  Count declarations by PID and start time before descriptor inspection.
  Only a unique declaration can receive a link. Reject a stored link
  if multiple task entries share that process identity. Two verified
  processes with writable handles to the same file leave its writer
  unknown. A writable handle with a link count other than one rules
  out a link for that inode, even if another handle showed one link.
  If any identity check or descriptor scan fails, keep the verified
  tasks and withhold all file links in that frame. Reject new frames
  with links alongside `descriptor_gap` or `identity_unverified`.
  Queries suppress such links in earlier frames.
  Decode Darwin's `vst_dev` as signed 32-bit
  before widening to match the walker's device and the volume reading.
  Check the task file's type, owner, mode and single link on
  the open descriptor and again at the path after decoding. The path
  must still name the same inode with the same size and modification time.
- Observation.scope uses up to eight slots, 2,048 entries, depth 16 and
  250 ms per host pass. Only one walk may run per slot. Count allocated
  bytes once per device and inode. A missed observation resets the file
  baseline. A gap cannot prove disappearance.
  Each slot appears at most once per frame. Each file ID can have one
  nonzero allocation change per frame across all slots. A file seen
  during recovery or an incomplete walk cannot count as missing on
  that pass. For a regular file with a protected name, multiple links
  or an invalid size, retain just the device and inode in memory.
  A timed-out walk also retains only the identities seen before its
  deadline, within the same entry budget. Never reuse a pending
  worker's sightings on a later pass. These sightings supply no bytes
  or task links. Only measured slots supply allocation baselines.
  Compare the latest prior measurement with the latest comparable
  reading. If the latest sizes disagree at the same timestamp, keep
  only evidence of presence for that inode. It supplies no delta or
  baseline. A later measurement resolves the tie. Prefer a slot that
  saw the inode on both passes if its size matches the latest comparable
  reading. A file change requires a measured slot on the same device
  in that frame. Persist changes to each slot's identity, availability
  and gap reason. Track recovery of
  protected subsets separately from recovery of full measurements.
  Check the device and inode of state and each existing recorder
  directory (`timeline` and `samples`) before and after each walk.
  Compare each name separately, including when a directory was absent.
  Exclude them at scope entry and during traversal, even via aliases.
  Discard a walk across a replacement. Include each skipped identity
  once in the root's stamp, in device and inode order. History v1
  uses `directory` for `temp` and `worktree` and includes the kind in
  their stamps. The timeline and current alert details retain the
  configured kind. Earlier gaps use the kind saved in history.
- Incident.window uses G start and crossing frames. Pair readings on the
  same boot and volume. Check for gaps over two minutes between host
  samples throughout the window, even after 64 references. File-only
  observations cannot establish host continuity. Check scope gaps in
  every frame from the baseline through each reading, including file-only
  frames. A gap in any slot makes allocation coverage partial, even if
  the frame lacks `partial`. Compare each frame's full set of slots
  with the baseline before combining aliases. A new slot lacks a
  baseline even when another slot measures the same directory. Report
  missing endpoints explicitly.
  The slot `id` includes mount and state exclusions. The opaque `root_id`
  derives from device and inode alone. Pair by slot, kind, device and
  `id` before choosing the first comparable slot per physical root.
  If both endpoints predate `root_id`, only matching `id` values
  identify aliases.
  Separate the observed peak above baseline, growth still present and
  the remainder.
