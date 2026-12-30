# Issue 43 verification

Local development evidence, 2026-12-30. Review of commit 4e82cea identified a remount
followed by partial recovery that invalidated the preview's continuity claim.
The simplified preview needs fresh review and exact-head CI. Source version
0.1.0-alpha.2. No release.

## Readiness

The installed 1.4.5 Bash scripts resolved specs/005-disk-requests in this checkout.
The native Claude Markdown instructions were followed directly. No engine run,
integration repair or extension hooks were required. Clarification found no unresolved
scope decision. The response deadline and closed-record retention are planning defaults.
Requirements 16/16 and safety 8/8 assess the requirements only. The native plan and
task setup and prerequisite checks succeeded. Analysis mapped all ten requirements
to tasks. Constrained field references are in T006–009. No authority to enable a
provider follows from a checklist pass.

## Coverage and limits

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

## Worker sandbox checks

- Focused race tests passed for internal/hygiene, internal/alert, test/lint and
  internal/cli TestDiskPreview.
- go vet ./..., Staticcheck v0.7.0 and CGO-disabled command builds passed for
  darwin/arm64, darwin/amd64 and linux/amd64.
- The initial sandbox run of go test -race -count=1 ./... failed in nine packages. Failures include denied
  loopback binds, process identity and watcher failures, fixture timeouts and a
  directory mode mismatch. See the subsequent native result below.
- Native convergence found two missing and two partial areas. See T012–015.
  These refine the existing integration and verification tasks, without adding scope.

## Controller evidence

The controller reported a full native pass of `go test -race -count=1 ./...`
including the corrected state fixture (DR-025) and the 386-second end-to-end
package. This pass preceded the third review changes. Native rerun of the
affected race tests for hygiene, CLI, monitor and state passed on the revised tree.
Formatting, native vet, Staticcheck and all three cross builds and cross-vet passed.
Exact-head CI remains pending. The worker did not repeat
the full suite.

The controller applied the canonical helper changes and verified doctor, text and
JSON preview, unchanged state and rejection of missing state-directory arguments.
Evidence survived helper cleanup. This run preceded the second review fixes.

## Delivery correction and regression evidence

Critical-to-warning recovery resets the F03 tier start time. Following that
timestamp can miss the original volume even if every available reading since
the downgrade agrees. DR-026 moves persistence and device lineage verification
to C. Earlier window, boundary and device inference tests concerned a retired
evaluator. The native and helper results above predate this change.

TestPreviewNeverVerifiesPressure failed against the earlier preview. It now
checks both output formats on missing history, uninterrupted pressure, a healthy
remount and a replacement at 16% free. The last trace preserves the downgrade
and subsequent warning while reporting current available bytes. No trace
emits a sustained flag or per-volume history verdict. All explicitly mark tiers
provisional and persistence and lineage checks unavailable.

TestPreviewTrace and TestPreviewRestartAndRecovery retain threshold, cooldown,
hysteresis, time-to-full and recovery coverage. TestPreviewSimultaneousTransitions
and TestPreviewSuppressedTierAcrossAvailability check event order and independent
suppression. TestDiskPreview checks both CLI formats and unchanged fixture home.

Focused race tests passed for internal/hygiene, internal/alert, test/lint, CLI
TestDiskPreview and monitor tests matching Test(Observe|Recorder|FillRate|NotFilling|FSTargets|FutureDated).
Formatting, go vet ./..., git diff --check and CGO-disabled builds for darwin/arm64,
darwin/amd64 and linux/amd64 passed. No new full sandbox suite was run.

## Increment gate

The revised verification recipe needs application and live verification against
the provisional schema. No provider, transport, incident store or cleanup is
enabled. T008–T015 retain integration and aggregate acceptance. Keep issue 43 open.

## Combined history degradation

TestPreviewCombinedHistoryDegradation covers stale history together with skipped,
damaged and in-progress records. Text and JSON retain both degradation flags;
the summary prioritizes staleness. These flags describe sample quality only,
not device lineage or incident continuity. Full native race verification passed
before this small display change; affected race tests must pass on the final head,
and the PR must supply the independent full review and exact-head CI receipts.

## E — Local extension evidence, 2026-12-30

Source version 0.1.0-alpha.3 on feat/43-system-sweep, unstaged.
Used the installed Claude 1.4.5 phase instructions in direct mode without
runs or hooks. Used paths-only resolution and manual prerequisite checks
to avoid writing feature.json or replacing existing artifacts. The two
checklists still pass 16/16 and 8/8. Analysis covered FR-001–014, with
Sweep.bounds, Attribution.sources and Review.id mapped to T016–018.
T012–015 track existing gaps in T008–011. Local acknowledgement is separate
from authenticated recipient evidence. No new authority or dependency.

- TestSweepCoverage, TestSweepProtectedAndBounded and TestSweepTriggers
  cover mixed usage, privacy, hard links, ancestor links, protected trees,
  shared budgets, cancellation, timeout and F03 warning and critical tiers.
- TestSweepEvidence and TestSweepAttributionJoin exercise corroboration and
  ambiguity. TestSweepReviewDecisions links fixture observations to the existing
  authorization, ordered acknowledgement, claim and independent assessment
  decisions. Only synthetic evidence exercises the positive owner path.
- TestDiskSweep, TestDiskPeriodic and TestDiskReview cover CLI validation,
  skipped traversal, repeats, refusal, claims and rescan. TestSweepComparison
  and TestSweepPressureRecheck cover changed identities, gaps, signed deltas,
  partial recovery and unconfirmed gains.
- Built the CLI with make build and VERSION from this tree. Used only a fresh
  disposable directory with two regular files. Text and JSON hid names and
  paths. JSON showed two groups and 12 logical bytes. One entry forced partial
  coverage. A wrong approval ID exited 5. Exact approval, acknowledgement and
  claim produced a second observation with zero allocation change and an
  unresolved result. File listing, inode, size and modification times matched.

Formatting, git diff --check, go vet ./..., staticcheck v0.7.0 ./... built
from the cached module, and CGO-disabled builds for darwin/arm64, darwin/amd64
and linux/amd64 passed. Used disposable build and analysis caches offline.
Race tests passed for internal alert, audit, classify, history, hygiene, paths,
plan, policy, redact, report, state and test/lint. CLI and monitor race tests
passed with the following filter.

```sh
go test -race -count=1 ./internal/cli ./internal/monitor -run '^Test(Disk|Observe|Recorder|FillRate|NotFilling|FSTargets|FutureDated)'
```

Full go test -race ./... was excluded because the collector integration tests,
testfixture and e2e paths enumerate real processes and TestCollectRealHostSmoke
samples the host. No live system sweep, provider integration, durable workflow,
incident closure, independent review or CI evidence. SC-004 has local fixture
evidence only. Keep T019, C and D open.
