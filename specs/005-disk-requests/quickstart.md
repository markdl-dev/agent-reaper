# Disposable verification

Run go test ./internal/hygiene ./internal/cli with task-owned fixtures.
Check warning, critical, cooldown, recovery and missing history. Verify zero writes
and no network in preview. Exercise refusal, replay and misleading claims separately.
Before enabling contact, inject a fake route, replace candidate identity between checks,
simulate storage loss and a crash after reservation. Require no duplicate delivery.
See tasks.md for the outstanding integration gates.

## Resolve this checkout

Use the full selector in this worktree before any native phase.

```sh
SPECIFY_FEATURE_DIRECTORY=specs/005-disk-requests .specify/scripts/bash/check-prerequisites.sh --paths-only --json
```

Check that FEATURE_DIR ends in /specs/005-disk-requests. Stop on a mismatch.
The numeric prefix 005 also belongs to F05 on another branch. Never select by
prefix, change the other checkout's feature pointer or run setup there.

## Exercise E

Use a disposable fixture and the locally built binary.

```sh
(
  tmp=$(mktemp -d /tmp/agent-reaper.XXXXXXXX) || exit 1
  case "$tmp" in /tmp/agent-reaper.????????) ;; *) exit 1 ;; esac
  dir=$(cd "$tmp" && pwd -P) || exit 1
  [ -n "$dir" ] || exit 1
  [ "$dir" -ef "$tmp" ] || exit 1
  mkdir "$dir/.codex" || exit 1
  printf ordinary > "$dir/example" || exit 1
  printf tool > "$dir/.codex/example" || exit 1
  agent-reaper disk-sweep --root "$dir" --json || exit 1
  agent-reaper disk-sweep --root "$dir" --entries 1 || exit 1
  agent-reaper disk-sweep --root "$dir" --review
)
```

Expect 12 logical bytes across two groups, then incomplete coverage.
Follow the prompts using the full ID. Leave files untouched. Check zero
allocation change and an unresolved claim. Try a different ID on a new
review and expect refusal. Do not run system scope during fixture checks.

## Exercise F

Run the following inside the disposable example above after creating both
files. Use a shell with tracing off and an existing copy of `jq`.

```sh
first=$(agent-reaper disk-sweep --root "$dir" --incremental --entries 2 --json) || exit 1
printf '%s\n' "$first" | jq -er '.checkpoint' |
  agent-reaper disk-sweep --root "$dir" --incremental --entries 2 --json --resume |
  jq '.roots'
```

Expect two entries and pending work first. The second report should show
one new entry, three historical entries and 12 historical logical bytes.
Check `historical_pass.exhausted`. The resumed walk leaves `complete` false.
Discard the private token.

## Exercise G

Run the synthetic watch, recorder, diagnostic, policy and renderer tests.

```sh
go test -race ./internal/{cli,doctor,monitor,policy,report} -run '^Test(RapidLoss|Loss)'
```

The fixture drops available space by 3 GiB twice on a healthy volume.
Expect one alert, zero change in the project tree and all 3 GiB
unattributed. No large file or live workload is needed.

`TestLossDeliveryAcrossWatchers` counts alerts from two recorders sharing
one fixture. Expect one alert when the first write reports an error but
lands, and one in a separate run where the other recorder writes a
different sample at the same time after the first write leaves no line.

## Exercise H

On macOS with the pinned modules cached, run
`GOPROXY=off go test -race ./internal/{timeline,cli,hygiene,state} -run '^Test(Timeline|Loss)'`.
Expect one controlled writable descriptor link and an unrelated file
without that link. The volume drop and recovery clock are synthetic.
`TestTimelineWatchQuery` checks the ID on the text alert and looks it
up in both query formats. `TestTimelineQueryDeadline` stalls a reader
and each output format under a virtual clock. Expect exit 1 at two
seconds in each case.

`TestTimelineBrokenPipe` runs a query with the read end of stdout
closed. Expect exit 1. `TestTimelineMissedObservation` moves a file
out of the tree during a gap. Expect no disappearance on resumption
and one change when the file returns. `TestTimelineStateSwap` checks
that replacing the state directory never adds recorder bytes to the
measured root.

`TestTimelineMovedWriter` moves an open file into a sibling directory
and grows it through the original descriptor. Expect one change in
the parent scope with one writable access link. `TestTimelineLockIsolation`
swaps the state directory during the capacity check. Expect both
directories to stay empty.

`TestTimelineCommitLock` replaces the held lock during sync. After
journal sync, expect the original database bytes. After database sync,
expect the previous image in the journal. Neither append can report
success. `TestTimelineOverlapBaseline` reverses the order of two walks.
Expect one 4 KiB increase across both passes. `TestTimelineBindRoots`
and `TestTimelineBindAliases` simulate distinct mount IDs without
mounting anything. Expect one allocation reading for the two aliases.

`TestTimelineSyncedImages` changes the length or contents of each file
during sync. Expect the append to fail. On updates, the undamaged file
must still contain the previous database. `TestTimelineCommitSpace`
simulates low space after the new image is ready. Expect the old row
to survive on either failure.

`TestTimelinePresenceOnly` moves a file back and forth while one walk
can only confirm that the inode exists. Expect no change until the
file shrinks. `TestTimelineWrite` also checks competing declarations
when the writer exits between checks. Expect an unlinked change.
`TestTimelineLossEndpoints` claims a 3 GiB loss with identical readings.
Expect queries with and without an incident ID to fail. Pruning must
leave the database unchanged.

`TestTimelineTimeoutPresence` stalls the destination walk after it sees
a moved file. Expect no disappearance or creation when the file returns.
`TestTimelineRecorderAliases` simulates direct access to `timeline` and
`samples` through bind mounts. Neither directory should yield a reading.
`TestTimelineScopeGaps` omits the frame's summary marker. Expect partial
coverage starting with the first reading that includes the gap.

`TestTimelineMountIsolation` simulates a bind mount with the same
device and inode. Expect the state checks to refuse the lock, database,
journal and timeline directory. `TestTimelineCompetingWriters` simulates
a missing vnode and a full descriptor buffer. Expect both verified
tasks and no file links. A changed boot ID excludes the affected task.
A change in link count rules out only the shared file. `TestTimelineVolumeCoverage`
looks up an alert on device 65. Expect `volumes_capped` and a partial
reading because the baseline omitted that device.

`TestLossHistoryRollbackToG` relabels a measured `directory` as `temp`
or `worktree`. Check that the alert names both labels and leaves the
loss unattributed. `TestTimelineParserPrivacy` passes a single-dash
task file flag as a verdict. Expect exit 2 and no path in the diagnostic.
