# Issue 43 verification

Local development evidence, 2026-12-30. The current sweep source is
0.1.0-alpha.5. These source versions are unreleased.

## Historical preview verification (0.1.0-alpha.2)

Review of commit 4e82cea identified a remount followed by partial recovery
that invalidated the preview's continuity claim. At that point the simplified
preview still needed fresh review and exact-head CI.

### Readiness

The installed 1.4.5 Bash scripts resolved specs/005-disk-requests in this checkout.
The native Claude Markdown instructions were followed directly. No engine run,
integration repair or extension hooks were required. Clarification found no unresolved
scope decision. The response deadline and closed-record retention are planning defaults.
Requirements 16/16 and safety 8/8 assess the requirements only. The native plan and
task setup and prerequisite checks succeeded. Analysis mapped all ten requirements
to tasks. Constrained field references are in T006–009. No authority to enable a
provider follows from a checklist pass.

### Coverage and limits

| Issue bullet | Local evidence | Outstanding |
|---|---|---|
| 1 | TestPreviewTrace and TestPreviewRestartAndRecovery display F03 alerts | C must verify FR-001 persistence and device continuity before contact |
| 2 | Preview uses existing sample and history bounds | T008 storage, retention and full-disk handling |
| 3–4 | TestReviewEvidence rejects incomplete, conflicting, busy and changed evidence | T009 validated inventory, attribution and race tests |
| 5 | TestDiskPreview exercises text and JSON on injected sources with an empty fixture home | T009 positive authorization and delivery |
| 6 | TestReply checks ordering and replay rejection | T008 durable correlation, concurrency and restart |
| 7 | TestReply checks recipient mismatch, deferral, refusal, deadline and claim | Transport authentication, durable transitions and reasons |
| 8 | TestReply checks signed deltas, volume and candidate mismatch, unknown evidence and quarantine | Independent collection and integrated accounting |
| 9 | Recovery transition and false claims tested separately | C/T010 and T014 must prove FR-009 recovery and escalation before enabling contact |
| 10 | Focused fixtures pass | Full adverse matrix and aggregate gates |

The decision functions in internal/hygiene/request.go have no live caller. Test inputs
represent results a trusted provider would have to establish. No receiver accepts those
fields from a peer. No production send, pending incident store or deletion path was added.

### Worker sandbox checks

- Focused race tests passed for internal/hygiene, internal/alert, test/lint and
  internal/cli TestDiskPreview.
- go vet ./..., Staticcheck v0.7.0 and CGO-disabled command builds passed for
  darwin/arm64, darwin/amd64 and linux/amd64.
- The initial sandbox run of go test -race -count=1 ./... failed in nine packages. Failures include denied
  loopback binds, process identity and watcher failures, fixture timeouts and a
  directory mode mismatch. See the subsequent native result below.
- Native convergence found two missing and two partial areas. See T012–015.
  These refine the existing integration and verification tasks, without adding scope.

## Increment E verification (0.1.0-alpha.3)

### Controller evidence

Vet, staticcheck and all three cross-builds passed. The full race suite failed
in TestSweepCoverage. The fixture fix is described below.

### Independent review fixes

Focused race tests passed on darwin/arm64 with disposable fixtures.

```sh
go test -mod=readonly -race -count=1 ./internal/hygiene ./internal/cli -run '^Test(Sweep|Disk(Sweep|Periodic|Review)|Reply)'
```

- TestSweepMountBoundary simulates EXDEV for a same-device directory and file.
  Neither contributes file data. No live mounts were created or scanned.
- TestSweepEntryLimitOnReturn checks that the next sibling remains unread.
  TestSweepEntryLimitAcrossRoots covers an exact fit followed by empty
  and populated roots. TestSweepVolumes models a walk from `/` and checks
  that nested directories named `Volumes` contribute to file totals.
- TestDiskSweepBlockedHelpAndUsage uses a virtual clock to check write
  deadlines without cancellation, including an out-of-range budget.
- TestSweepReviewPin, TestSweepClosedReview and TestSweepReviewMountReplacement
  cover descriptor lifetime and a simulated mount change with matching device
  and inode. TestDiskReview replaces the directory after preview and checks
  that the claim exposes no replacement capacity, identity or entries.
- TestDiskSweep rejects explicit zero with and without a pressure trigger.
  TestDiskSweepDecimalThreshold covers leading zeros, the signed 64-bit
  limit, overflow, base prefixes and digit separators.
- TestSweepCancelDuringCapacity models a capacity read returning after
  cancellation. It checks that no mount probe runs, the entry budget stays
  intact and review receives no descriptor. TestSweepCancelDuringRootLookup
  and TestSweepCancelDuringChildLookup cover path and traversal lookups.
- TestDiskPeriodicCancelAtWakeup checks that cancellation wins when the
  interval timer fires at the same time. TestDiskReviewCancelDuringPartialReply
  checks that a partial reply triggers no further input reads after cancellation.
- TestDiskSweepInvalidPressure checks that empty or unknown levels cause a
  usage error without inventory output, even when followed by a valid level.
- TestDiskSweepUsage checks both help screens for the trigger choices and
  the requirement to review one explicit root.
- On Linux, TestSweepFragmentSize uses different fragment and I/O sizes to
  check capacity, the byte trigger, missing units and overflow.
- TestDiskReviewWrongID checks approval, acknowledgment and claim separately.
  A mismatched ID stops review at that step with exit 5 and no remeasurement.
- TestDiskReviewDeadline uses a virtual clock to expire each prompt exactly
  one hour after preview. The command emits unresolved and exits 1 without
  remeasurement. TestDiskReview checks that a timely refusal exits 5.
- TestDiskSweepOutputCancellation and TestDiskSweepBlockedInventory cover
  blocked text and JSON writers. TestDiskReviewBlockedOutput and
  TestDiskReviewBlockedExpiryNotice cover the first prompt, later stages
  and expiry with a stalled writer.
- TestSweepCapacityObservation and TestDiskSweepCapacityTimes check capacity
  timing for walked and skipped roots. TestSweepComparison rejects overlapping
  scans. TestReply rejects a capacity reading taken before or at the claim.
- The sweep CLI tests compare the entire disposable tree, including the
  isolated home and state directory. They check paths, file identities,
  modes, modification times, contents and link targets. The replacement
  case checks both directories after the test swaps the root.
- Quickstart checks in sh and zsh stopped before mkdir on failed or empty
  mktemp and pwd results, failed cd and mismatched paths. A stub command
  checked the fixture contents and command order on success.
- The coverage fixture supplies its own category hints so a temporary
  directory under an agent directory cannot merge both groups.

Full gates for these changes remain with the controller. The focused run
did not exercise Linux kernel mount enforcement.

## Increment F verification (0.1.0-alpha.4)

Local work on 7cd8f1d, 2026-12-30. The full feature selector and
`SPECIFY_FEATURE_NO_PERSIST=1` resolved this directory for analysis and
implementation. Both prerequisite checks passed. Requirements had 16
checked items and safety had eight, with none open. FR-015–017 map to
T020–022 and SC-005. T020 and T021 reference Checkpoint.cursor. The
constitution check found no new exception or missing F dependency.

Focused race tests passed on darwin/arm64 with a temporary Go build
cache and module downloads disabled. Formatting, go vet ./..., Staticcheck
v0.7.0 and CGO-disabled CLI builds for darwin/arm64, darwin/amd64 and
linux/amd64 passed.

```sh
go test -race -mod=readonly -count=1 ./internal/hygiene ./internal/cli -run '^Test(Incremental|Sweep|Disk(Sweep|Periodic|Review)|Reply)'
```

- TestIncrementalFlat reached 100,003 files and 100,003 logical bytes in
  11 calls. It counted at most 10,000 file metadata lookups per call.
  DirectoryPages crossed several pages of nested directories and checked
  metadata counts with five-entry turns after the initial page.
- TestDiskSweepIncrementalProcess passed a token between CLI processes
  and checked the disposable tree for changes. CLI fixtures also covered
  blocked input, usage errors, oversized tokens and home and state isolation.
- HistoricalEdit kept earlier bytes out of the current slice. The next
  pass detected the nested edit and measured the new size. Move counted
  a renamed inode once. Restart checked hard links and symlinks.
- QueuedProtection checked decoded tokens for names and substituted a
  symlink, a different directory and a simulated mount. Replace covered
  a swapped root. HostileRecords rejected malformed checksummed records.
- Churn changed a disposable parent during a system-mode turn. The next
  call reached the stable child and the second root. TinySharesFinish
  reached EOF across three roots with one entry per call.
- Gaps injected permission failures, I/O errors and a blocked directory.
  StallChargesEntry checked sibling progress. WorkerLimit checked
  saturation and release. FinalTimeout checked retry after a stalled
  root check. Pacing checked read delays.

No live system scan or Linux kernel mount test ran. The full race suite
includes live collectors outside this fixture scope. T022 remains open
for the full gate. Independent review, CI and aggregate acceptance remain
pending. F does not clear earlier tasks.

## Increment F corrections (0.1.0-alpha.5)

The four regression cases failed on 7c0e284 before the fixes. The focused
race command above passed locally on darwin/arm64 after the fixes, including
the 100,003-file walk and CLI restart. All filesystem fixtures were disposable.

- TestIncrementalAncestorChange adds a sibling during a descendant lookup
  at two depths. Both reports flag the change. The next pass finds the file.
  AncestorRestart checks the parent stamp across calls.
- SaturatedResume blocks eight opens and checks that the next call reaches
  just the remaining sibling. FinalTimeoutIsolation keeps a second root
  usable while the first root's final check stalls. AncestorTimeout checks
  that a slow parent leaves time for root validation.
- FailedStart denies two attempts before a nested edit. The next pass
  compares against the last completed pass.
- UnstableErrors checks both permission and I/O errors on a changed page.

TestIncrementalExhaustedRollback reproduced a skip added to a completed
pass on 688b571, both after a final root timeout and on cancellation
before the turn. After the fix, both cases report one skip and one
timeout for the call. The completed pass and single-root checkpoint
stay unchanged. FinalTimeout also checks that rollback preserves a
partial checkpoint. The focused race command above passed on darwin/arm64.

TestIncrementalInvalidFileMetadata reproduced a rejected checkpoint on
b3a876b with either a negative file size or a negative block count.
After the fix, both one-entry slices resume and finish the pass with
one skip, zero files and zero bytes. The focused race command above passed.

On 9e7b473, TestDiskSweepIncrementalThrottledTurns timed out on the first
of six disposable roots with `--entries 1 --throttle 1s`. After the fix,
six calls measured one file each. The seventh confirmed EOF on all six
roots. TestIncrementalThrottleBudget checked rotation with 1.5s and 3s
budgets. TestIncrementalThrottlePageDeadline checked a slow lookup and
a 500ms directory timeout. These tests use Go's test clock. The focused
race command above passed on darwin/arm64.

The full race suite, CI and independent review remain open.

## G on 4a705ed, 2026-12-31

SC-006 passed locally on darwin/arm64 with Go 1.25.7. The race tests
in internal/monitor cover the strict 2 GiB threshold, the inclusive
15-minute window, missing and stale history, volume changes, overlaps,
partial walks and re-arming. The CLI and report race tests passed too.

TestLossAmbiguousHistory and TestLossFilesystemDeviceField check that
conflicting fields cannot supply evidence for an alert.

Local formatting, vet, staticcheck v0.7.0 and builds for darwin/arm64,
darwin/amd64 and linux/amd64 passed. Check the PR for full end-to-end
results, independent review and exact-head CI. D/T011 still requires
aggregate acceptance.

TestLossDuplicateFilesystemKeys checks conflicting readings in both orders.
The collector tests cover duplicate targets and invalid byte counts that
round to the same floating-point value.

### G recorder follow-up, 2027-01-01

The staged implementation failed both synthetic cases in
`TestLossDeliveryAcrossWatchers` under the race detector. Both watchers
used a 30-minute history window and a shared disposable state directory.

- A wrote a complete crossing at minute 1 but received an error. B recorded
  a continuous 3 GiB drop each minute through minute 30. By minute 31,
  A had lost the original baseline. The two watchers returned zero alerts.
- A's failed append left no line. B recorded a 4 GiB drop at the same
  time as A's attempted 3 GiB drop. A recorded another sample at minute 2.
  The two watchers returned two alerts.

After the change, each case returned one alert across both watchers.
The first reported 3 GiB and the second reported 4 GiB. The failed
append still returned an error and no recorded view.

`TestLossFailureSequences` checks all 16 combinations of four failed
writes with three devices. The fixture closes the write handle before
returning the error. `TestLossClaimReadback` rejects a different ID,
changed bytes, a tied timestamp and damaged history. `TestLossClaimIdentity`
checks distinct IDs across devices and rearming. The interleaving tests
cover recovery, gaps and policy changes. `TestLossRetryNeedsCurrentCrossing`
checks the next reading after an absent write. `TestLossWatchVisibleWriteError`
checks text and JSON with the write error still present.

The focused local race run passed with the following command.

```sh
GOPROXY=off GOTOOLCHAIN=local GOCACHE=$PWD/.verify/cache GOTMPDIR=$PWD/.verify/tmp go test -race -count=1 ./internal/{alert,cli,doctor,monitor,policy,report} -run 'Loss|^TestRecorder|^TestConcurrentRecorders|StaleState|EmptyBootIsStale'
```

The recorder interleavings, failure matrix, readback and identity tests
also passed three consecutive runs under `-race`. `gofmt -l` listed no
changed Go files.

These fixtures count alerts returned by the recorder. A failed readback
can hide an alert if the sample later becomes visible. The tests do not
prove durability after a failed flush or receipt by an output consumer.
Earlier project gates above apply to the earlier candidate. Full gates,
independent review and exact-head CI remain open for this revision.

## H initial fixtures, 2027-01-02

The first SC-007 run used darwin/arm64, Go 1.25.7 and the system SQLite
3.51.0 shell. The checkout started at 66f1ed1 (#55). Native 1.4.5 plan,
tasks and prerequisite helpers used the full feature directory with
persistence disabled. Both checklists passed (16 and 8 items). H maps
FR-021–024 to T027–031. The proposed amendment covers the two conflicts
with 1.5.0, watch writes and the database restriction.

`TestTimelineWrite` ran two disposable writer processes with separate
parents. The declared worker also held the other file open read-only.
Both allocated 12,288 bytes. Only the declared worker's writable file
matched. Repeating the scope produced two changes in total. The fixture
then truncated its own file. The recorded incident
`f16d05ec6b29248d2c61adb1e9263f78` showed these values in bytes.

| Reading | Observed peak | Temporary | Retained | Available change |
|---|---:|---:|---:|---:|
| Crossing | 24576 | 0 | 24576 | 0 |
| +5 min | 24576 | 12288 | 12288 | +5120 |
| +15 min | 24576 | 12288 | 12288 | +15360 |

The allocation and descriptor evidence came from the filesystem and
kernel. The incident, volume readings, boot token and timing were fixture
inputs. No large allocation was needed. The fixture rejected changed
worker and parent starts, a dead worker and conflicting declarations.
A companion test read the launcher's parent identity and five IDs.

`TestTimelineWatchQuery` used the real recorder and generated G ID,
two aliases, fake host sources, restart and both query formats. The state
subdirectory contributed no file changes. `TestTimelineOptIn` exercised
CLI dispatch with and without recording. `TestTimelineShortWrite`
observed a rise and fall between host samples in a worktree with Git
metadata excluded. `TestLossIndependentRetries` held one worker across
four attempts while the other returned results, then verified recovery.

Storage tests covered the state lock, private modes, missing state,
links, unexpected schema and sidecars, disabled initialization files,
read-only queries, expiry, a reduced row limit, clock rollback and
simulated low disk. They did not fill a disk or induce a kernel hang.
On macOS the descriptor reader uses a direct proc_info call. The pinned
x/sys has no libproc wrapper. The local SA1019 exception covers that
call only. An unexpected ABI length makes evidence unavailable.

Local gates passed with task-local temporary and build directories,
four-way Go parallelism, `GOTOOLCHAIN=local` and `GOPROXY=off`.
The versioned go run command requested a module lookup, so the check
used a binary built offline from the cached v0.7.0 module with a private
cache directory.

```sh
gofmt -l .
git diff --check
go vet ./...
staticcheck ./...
make cross
go test -race -count=1 ./internal/{timeline,cli,hygiene,monitor,policy,report,doctor} -run '^Test(Timeline|Loss|RapidLoss|AmbiguousLoss|ActivityOutput|AwakeWatch|HeavyBeyondTop|UnknownEvidence|SweepCoverage|SweepProtectedAndBounded|SweepMountBoundary|SweepEntryLimit|PerCommandFlags|UsageErrorsRedacted)'
go test -race -count=1 ./test/lint
```

The full race suite includes live collectors outside this fixture scope.
T031 remains open for full gates. Amendment review, independent review,
exact-head CI and aggregate D acceptance remain pending. No release or
deployment.

## H review fixes, 2027-01-02

The revised store uses the Go SQLite driver in ADR 0003. The earlier
shell results describe the first candidate only. The table below records
the additional regression checks on the working tree based on 66f1ed1.

| Finding | Fixture and result |
|---|---|
| H1 | `TestTimelineRefusesDamagedRows` refused malformed and invalid frames in the expected schema, including expired rows. The database stayed byte-for-byte identical. |
| H2 | `TestTimelineReplacement` swapped the directory or database after validation, or supplied a hard link at the database or journal name. Watch refused each append and preserved the neighboring database. |
| H3 | `TestLossHistoryRollbackToG` decoded recorded samples against the six kinds accepted at 66f1ed1, including a failed slot. `TestTimelineWatchQuery` retained the worktree label. |
| H4 | `TestTimelineLateOpener` started a disposable macOS process after the walk. It held the changed file open for writing. Watch verified the task but left the change unlinked. |
| M1 | `TestTimelineModeChange` switched both ways with private state under the root. Neither crossing credited a change in coverage. |
| M2 | `TestTimelineSubsampleRecovery` retried a timed-out slot between host samples. The next JSON sample reported the recovery once. |
| M3 | `TestTimelineCoverageChange` kept a second slot's timeout and changed gap while the first slot stayed incomplete. |
| M4 | `TestTimelineSeparateMount` simulated low space on the timeline directory alone. The Linux fragment-size test cross-compiled. It still needs a Linux run. |
| M5 | `TestTimelineHeapLimit` received SQLITE_NOMEM for an allocation above 32 MiB. The store refused a 4 MiB payload and 4,097 individually valid rows without modifying either database. |
| M6 | `TestTimelineDeclarationAliases` refused literal and escaped Unicode aliases in task and root fields. |
| M7 | `TestTimelineIncidentCaps` reported a single capped frame and discarded links across a later volume change after reaching 64 references. |

The local checks used Go 1.25.7 on darwin/arm64, task-local temporary
and cache directories, `GOTOOLCHAIN=local`, `GOPROXY=off`, `GOMAXPROCS=3`
and `GOFLAGS=-p=2`. The pinned modules and staticcheck v0.7.0 were
available locally. The focused commands above passed. The Linux
test build used `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/timeline`.

The mount test injected capacity readings. No mount, live host collector
suite, migration or power-loss test ran. Readback rejects development
frames with missing file or descriptor timestamps. T031 still needs
full gates, fresh independent review and CI on the proposed head.
Amendment review and aggregate D acceptance remain open.

## H independent review follow-up, 2027-01-02

The working tree still uses 66f1ed1 as its base. The following fixtures
passed locally on darwin/arm64.

- `TestTimelineRefusesInconsistentEvidence` injected canonical rows
  with invalid lineage, missing or duplicate slots, unmeasured scopes
  and mismatched devices. Reads and expiry failed. The database bytes
  stayed unchanged. `TestTimelineWrite` also rejected a live fixture
  worker declared as its own root.
- `TestTimelineQueryDeadline` held a reader past cancellation and
  released it after exit 1. No late result reached stdout. With 1.5
  seconds spent reading, a stalled text, JSON or diagnostic write had
  half a second left. The fixture used a virtual clock. A blocked
  system call can outlive the command's wait.
- `TestTimelineHostGapBeforeCrossing` kept file samples in a three-minute
  host gap. All three allocation readings were partial and the incident
  had no links. A host reading at two minutes restored coverage.
- `TestTimelineSubsampleRecovery` checked the stored retry and the next
  two JSON outputs. The protected worktree reported one timeline
  recovery while ordinary rapid loss stayed incomplete.
  `TestTimelineMissingBoot` found `sample_gap` on the next stored frame
  only.
- `TestTimelineWatchQuery` checked the text alert ID against both lookup
  formats. `TestTimelineIncidentLimit` and `TestTimelineFrameLimit` checked
  the exact limits and one more result in each case.

The focused H gates above passed again with the same offline settings,
including the Linux timeline test build. The query and sweep commands
share a deadline helper, so these additional race tests ran too.

```sh
go test -race -count=1 ./internal/cli -run '^TestDisk(Sweep(Blocked|OutputCancellation)|Review(Blocked|Deadline))'
```

No live collector suite or Linux runtime tests ran. T031, fresh
independent review, exact-head CI, amendment review and aggregate D
acceptance remain open.

## H review of 1bbe077, 2027-01-02

The fixes are local changes on top of 1bbe077. Before the fixes, an
append pruned invalid incident rows, a late capacity check left a lock
and directory, and a query died on SIGPIPE. The watch fixtures counted
replacement state, reported a disappearance after a missed pass and
accepted a writable descriptor without reading the boot ID. The query
fixture lost both usable aliases after the first timed out.

The following regression checks passed after the fixes.

- `TestTimelineRefusesInconsistentEvidence` rejected duplicate devices,
  repeated crossings and IDs, missing volumes and host data in file-only
  frames. Reads and expiry left the database byte-for-byte unchanged.
- `TestTimelineAppendDeadline` cancelled a capacity check or let it run
  for 1.6 seconds on a virtual clock. Neither case created a lock or
  directory. `TestTimelineCancelBeforeCommit` stopped before the last
  capacity check and preserved an expired row without creating a journal.
- `TestTimelineMissedObservation` covered a missing boot ID, a stale
  file-only boot ID and a blocked recorder. The next frame had a fresh
  baseline and no disappearance. Moving the file back gave one change.
- `TestTimelineStateSwap` replaced private state between walks and during
  a walk. The replacement stayed out of the totals. Watch discarded the
  interrupted walk and skipped the comparison across the change.
- `TestTimelineWrite` supplied a missing or different boot ID before
  or after inspecting a disposable writer. Both file changes remained
  visible without a link. Matching boot IDs restored one link.
- `TestTimelineAliasEndpoint` kept the second of three aliases after a
  timeout in the first slot. `TestTimelineBrokenPipe` closed the read
  end of a child query's stdout and observed exit 1.

The focused H race commands above, including lint and the additional
sweep tests, passed on darwin/arm64 with Go 1.25.7. Formatting,
`git diff --check`, vet, Staticcheck v0.7.0, `make cross` and the
Linux timeline test build passed. The runs used the existing task
directory and cache, local toolchain, disabled module downloads,
`GOMAXPROCS=3` and `GOFLAGS=-p=2`.

An in-flight filesystem call can outlast cancellation. The tests did
not run live collectors or execute the Linux binaries. T031 still needs
full gates. Fresh independent review, exact-head CI, amendment approval
and aggregate D acceptance remain open.

## H review of 0da5fac, 2027-01-02

The new fixtures reproduced all six findings before the fixes. The
following checks passed on the revised working tree.

- `TestTimelineLockIsolation` replaced state with a symlink or a new
  directory during the capacity check. Both directories stayed empty.
  `TestLockAtUsesOpenDirectory` verified which directory held the lock.
  The ordinary lock and read-only probe refused a replacement symlink.
  A hard-linked lock stopped recording. Detaching the lock during the
  final capacity check left the expired row in place.
- `TestTimelineMovedWriter` moved an open file from a nested root into
  a sibling, then grew it. The parent recorded one increase with the
  fixture's writable descriptor link. `TestTimelineMovedFile` checked
  both policy orders, moves into the nested root and moves between
  separate roots. A move without an allocation change gave no delta.
- `TestTimelineRefusesInconsistentEvidence` covered repeated file IDs,
  conflicting task links in different slots and a zero delta.
  `TestTimelineRefusesExtraPage` appended 4 KiB beyond the declared
  database size. Reads and expiry refused the damaged databases.
  Their bytes stayed unchanged and no journal appeared.
- `TestLossLiveKinds` checked both `temp` and `worktree` on the crossing
  sample, including a timeout and a new slot. The stable slot still
  contributed 8,192 bytes. The G history compatibility test passed.
- `TestDiskSweepParserPrivacy` checked mixed timeline and sweep
  arguments. All four forms returned exit 2 with only fixed sweep help.

The focused H race tests, lint, G recorder checks and the commands below
passed on darwin/arm64 with Go 1.25.7. The runs reused the task's
temporary directory and build cache with `GOTOOLCHAIN=local`,
`GOPROXY=off`, `GOMAXPROCS=2` and `GOFLAGS=-p=2`. Staticcheck v0.7.0
used the cached modules and a task-local home directory.

```sh
go test -race -count=1 ./internal/cli -run '^TestDisk(Sweep(Blocked|OutputCancellation|ParserPrivacy|UsagePrivacy|Globals|GlobalBlockedOutput)|Review(Blocked|Deadline))'
go test -race -count=1 ./internal/state -run '^TestLock(At|Refuses|Exclusive|Held)'
```

Formatting, `git diff --check`, vet, Staticcheck, `make cross` and the
Linux timeline test build passed. Linux runtime tests and the live
collector suite did not run. Full gates under T031, fresh independent
review, exact-head CI, amendment approval and aggregate D acceptance
remain open.

## H review of 3b429ef, 2027-01-02

Local fixtures reproduced all five findings before the fixes. The
following tests passed on the revised working tree.

- `TestTimelineCommitLock` acquired a replacement lock during the first
  database sync, journal sync and database sync after an overwrite.
  Each append failed. Losing the lock during journal sync left the
  database untouched. Losing it after the overwrite left the old image
  in the journal. Readers refused both interrupted updates.
- `TestTimelineMoveAcrossGap` moved a file into a recovering slot and
  out of a slot that became unavailable. An incomplete walk could rule
  out a disappearance or a new file without supplying a baseline.
  `TestTimelineOverlapBaseline` reversed observation order and then
  dropped the slot with the latest reading in a separate run. Both
  orders counted the 4 KiB increase once. `TestTimelineNewOverlap`
  checked which slot supplied the change when readings differed.
- `TestTimelineRefusesInconsistentEvidence` rejected losses at or below
  2 GiB, contradictory gaps, conflicting physical root IDs and both
  linked growth and disappearance on a fresh baseline after a gap.
  `TestTimelineRepeatedIncident` rejected one incident ID in two frames.
  Reads and expiry left the damaged fixtures unchanged.
- `TestTimelineBindRoots` simulated distinct mount IDs on one directory.
  `TestTimelineBindAliases` checked the stored frames and incident.
  The first comparable alias counted once. After a remount the second
  slot supplied the reading. The result held with an older baseline
  missing `root_id`. Two older endpoints cannot identify distinct bind
  mounts of the same directory.

The focused H and G race commands above passed on darwin/arm64 with
Go 1.25.7, including lint, recorder, sweep, review and state lock tests.
Formatting, `git diff --check`, vet, Staticcheck v0.7.0 and `make cross`
passed. Both test packages compiled for linux/amd64. The runs reused
the task directory and build cache with `GOTOOLCHAIN=local`,
`GOPROXY=off`, `GOMAXPROCS=2` and `GOFLAGS=-p=2`.

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/timeline
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/hygiene
```

No Linux runtime, real mount or live collector tests ran. The lock
checks and filesystem calls are separate operations. They cannot
cancel an in-flight write. T031 still needs the full race suite.
Fresh independent review, exact-head CI, amendment approval and
aggregate D acceptance remain open.

## H review of e379aa2, 2027-01-02

Disposable fixtures reproduced all five findings on the original
code. The following checks passed on the revised working tree.

- `TestTimelineSyncedImages` truncated, extended or overwrote bytes in
  the new database, the journal and the updated database during sync.
  Every append failed. A damaged journal stopped the overwrite. A
  damaged update left the original bytes in the journal.
  `TestTimelineJournalDuringDatabaseSync` also caught a journal
  truncated while the database synced.
- `TestTimelineCommitSpace` simulated low space on each mount after
  serialization. Both attempts returned `low_disk` and kept the old row.
- `TestTimelinePresenceOnly` moved an inode into a second root and back.
  A hard link and a protected filename each ruled out disappearance
  and creation. The next measured decrease appeared once.
- `TestTimelineWrite` let a disposable writer exit between two claims
  on its PID and start time. The change stayed unlinked.
  `TestTimelineRefusesInconsistentEvidence` rejected a stored link
  to a process with two declarations and a loss that would overflow
  the baseline byte count.
- `TestTimelineLossEndpoints` rejected a claimed 3 GiB drop when
  available space rose, stayed flat or fell by one byte more. The
  check ran before a one-row limit could discard the baseline.
  Reads and expiry refused the inconsistent stored pair.
  `TestTimelineLossUnavailableBaseline` kept the incident partial and
  unlinked when the baseline was missing or incomparable.

The focused H and G race commands above passed on darwin/arm64 with
Go 1.25.7, including lint, recorder, sweep, review and state lock tests.
Formatting, `git diff --check`, vet, Staticcheck v0.7.0 and `make cross`
passed. The timeline and hygiene tests compiled for linux/amd64.
The runs reused the task directory and build cache with
`GOTOOLCHAIN=local`, `GOPROXY=off`, `GOMAXPROCS=2` and `GOFLAGS=-p=2`.

The fixtures injected sync faults and capacity readings. They did
not test power loss, real mounts or Linux runtime behavior. A change
can still occur between a check and the next filesystem call.
The live collector suite did not run. T031 still needs full race
coverage. Fresh independent review, exact-head CI, amendment approval
and aggregate D acceptance remain open.

## H review of 1617ff5, 2027-01-02

Disposable fixtures reproduced all four findings before the fixes.
The following checks passed on the revised working tree.

- `TestTimelineTimeoutPresence` moved an 8 KiB file into a second
  directory, stalled that worker after the sighting and moved the file
  back. The original code reported an 8 KiB loss and gain. The revised
  sampler reported only the later truncation. `TestTimelineSightingsDeadline`
  excluded a sighting at the deadline.
- `TestTimelineRecorderAliases` simulated a scope rooted at each recorder
  directory without its state ancestor. Neither returned bytes or files.
  `TestTimelineRecorderSwap` replaced each directory and also renamed
  the only child from `timeline` to `samples`. All three walks failed.
  `TestTimelineMultipleExclusions` checked the stamp for each combination
  of skipped directories.
- `TestTimelineRefusesInconsistentEvidence` rejected single and combined
  allocations above the slot total, an overflowing sum and two devices
  sharing one scope or physical root ID. Reads and expiry left the
  database unchanged. `TestTimelineAllocationBySlot` accepted an exact
  fit in separate slots and a disappearance.
- `TestTimelineScopeGaps` checked protected exclusions at the baseline,
  crossing and between host readings. A second slot timed out in another
  case. Without a frame summary, only readings whose windows included
  the gap were partial. Available space remained measurable.

The focused H and G race commands above passed on darwin/arm64 with
Go 1.25.7, including lint, recorder, sweep, review and state lock tests.
The new timeout, exclusion, allocation-by-slot and coverage tests passed
three consecutive race runs. Formatting, `git diff --check`, vet,
Staticcheck v0.7.0 and `make cross` passed. The timeline, hygiene and
CLI test packages compiled for linux/amd64. The checks reused the task
directory and build cache with `GOTOOLCHAIN=local`, `GOPROXY=off`,
`GOMAXPROCS=2` and `GOFLAGS=-p=2`.

The fixtures simulated a stall and bind mounts. No Linux runtime,
real mount or live host collector tests ran. A filesystem call can
still outlast the deadline. T031 needs the full race suite. Fresh
independent review, exact-head CI, amendment approval and aggregate
D acceptance remain open.

## H review of 9c2a23a, 2027-01-02

Before the fixes, a new slot at the crossing left coverage complete.
Reversing two tied observations changed the reported growth by 4 KiB.
Watch also accepted a task file that gained a second link or changed
to mode 0644 during the read. The following fixtures passed on the
revised working tree.

- `TestTimelineScopePairing` checked both endpoints and a file-only
  frame between them. Adding, removing or remounting a slot made the
  reading partial. The first comparable slot and available space
  stayed visible. Stable aliases counted once.
- `TestTimelineConflictingTies` checked both orders, a disappearance
  and the next clear baseline. `TestTimelineTieResolution` gave one
  of two files a later reading. Only that file showed growth.
- `TestTimelineDeclarationPrivacy` rejected a changed mode, a new
  hard link, a replacement file and a simulated owner change on the
  final lookup.
- `TestTimelineCompetingWriters` used two declared macOS child
  processes with writable handles to one inode. One child wrote.
  The frame retained both identities and reported `ambiguous`.
  After SQLite readback the change and the incident reference still
  had no task link and reported unknown writer evidence.
- `TestTimelineDatabasePrivacy` first read a valid one-row database.
  Changing its mode to 0644 or adding a hard link stopped reads and
  appends. The bytes stayed unchanged and no journal appeared.

All six tests passed three consecutive race runs. The focused H and G
race commands above also passed, including lint, recorder, sweep,
review and state lock checks. Formatting, `git diff --check`, vet,
Staticcheck v0.7.0 and `make cross` passed. The timeline, hygiene
and CLI tests compiled for linux/amd64. The runs used Go 1.25.7 on
darwin/arm64, the existing task directory and build cache,
`GOTOOLCHAIN=local`, `GOPROXY=off`, `GOMAXPROCS=2` and `GOFLAGS=-p=2`.

The task file can still change after the final lookup. No Linux
runtime, real mount or live host collector tests ran. T031 still
needs the full race suite. Fresh independent review, exact-head CI,
amendment approval and aggregate D acceptance remain open.

## H review of 7e07d06, 2027-01-02

Before the fixes, a failed vnode lookup after a shared writable
handle gave the other writer a link. A change in link count between
the two scans had the same effect. Both failures reproduced in
either scan order. Device IDs with bit 31 set differed between
the descriptor and the walker. With 65 readable devices, even a
quiet sample produced an invalid host frame.

The following cases passed three consecutive race runs on the
working tree.

```sh
go test -race -count=3 ./internal/{state,timeline,cli} -run '^TestTimeline(MountIsolation|CompetingWriters|DarwinDevice|VolumeCoverage|VolumeLimit)$'
```

- `TestTimelineMountIsolation` used private files and directories.
  It varied only the mount ID on the open descriptor, the name or
  both. The checks refused each crossing and missing mount evidence.
  The lock attempt failed too.
- `TestTimelineCompetingWriters` checked two macOS fixture processes.
  A missing descriptor left the frame unlinked. A changed link count
  blocked the shared inode and kept the other file's link. Queries
  hid older links across descriptor and identity gaps and left the
  input unchanged. New appends refused those links.
- `TestTimelineDarwinDevice` matched the walker's device conversion
  for 0x7fffffff, 0x80000000 and 0xffffffff.
- `TestTimelineVolumeCoverage` recorded two watch samples with 65
  synthetic devices. The text query found the alert on device 65
  and reported `volumes_capped`. `TestTimelineVolumeLimit` checked
  an exact fit, no alerts, one late alert and 65 simultaneous alerts.
  In the last case the first 64 IDs survived with `alerts_capped`.
  The missing baseline left allocation coverage partial.

The focused H and G race commands above passed, including lint,
recorder, sweep, review and state lock checks. Formatting,
`git diff --check`, vet, Staticcheck v0.7.0 and `make cross` passed.
The state, timeline, hygiene and CLI tests compiled for linux/amd64.
The runs used Go 1.25.7 on darwin/arm64, the task directory and its
build cache, `GOTOOLCHAIN=local`, `GOPROXY=off`, `GOMAXPROCS=2` and
`GOFLAGS="-p=2 -mod=readonly"`.

Mount IDs were simulated. No Linux runtime, real mount or live host
collector tests ran. A separate filesystem for `timeline` still needs
to be dedicated to one state directory. T031 needs the full race suite.
Fresh independent review, exact-head CI, amendment approval and
aggregate D acceptance remain open.

## H review of 26dfb7c, 2027-01-02

All three findings reproduced before the fixes. These tests passed
three consecutive runs on the working tree.

```sh
go test -race -count=3 ./internal/{timeline,monitor,cli} -run '^Test(TimelineCompetingWriters|LossHistoryRollbackToG|TimelineParserPrivacy)$'
```

- `TestTimelineCompetingWriters` simulated a failed vnode lookup and
  a full descriptor buffer for each macOS fixture process in turn.
  Both lineages survived and the file stayed unlinked. When the boot
  ID changed after the failed lookup, only the second task survived.
- `TestLossHistoryRollbackToG` changed a measured `directory` to
  `temp` or `worktree`. Each alert showed the stored and current
  labels. The 4 KiB increase earned no credit against the 3 GiB loss.
- `TestTimelineParserPrivacy` passed single-dash flags to a malformed
  watch command. Each case returned exit 2 with empty stdout and the
  fixed timeline diagnostic on stderr.

The focused H and G race checks above passed, including recorder,
sweep, review, state lock and lint tests. Formatting, `git diff --check`,
vet and Staticcheck v0.7.0 passed. The runs used Go 1.25.7 on darwin/arm64
with the existing task directory and caches, `GOTOOLCHAIN=local`,
`GOPROXY=off`, `GOMAXPROCS=2` and `GOFLAGS="-p=2 -mod=readonly"`.

No live host collector suite, Linux runtime tests or cross-builds ran
for this revision. T031 still needs full race coverage. Fresh independent
review, exact-head CI, amendment approval and aggregate D acceptance
remain open.
