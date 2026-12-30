# Issue 43 verification

Local development evidence, 2026-12-30. Three independent reviews raised four P2 findings and two P3 findings.
All six findings were corrected with regressions. A fourth full independent review
found no actionable regression. Exact-head CI and aggregate acceptance remain pending. Source version 0.1.0-alpha.2. No release.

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
| 1 | TestPreviewTrace, TestSustainedPressure and TestPreviewRestartAndRecovery use F03 | Recorded incident lifecycle |
| 2 | Preview uses existing sample and history bounds | T008 storage, retention and full-disk handling |
| 3–4 | TestReviewEvidence rejects incomplete, conflicting, busy and changed evidence | T009 validated inventory, attribution and race tests |
| 5 | TestDiskPreview exercises text and JSON on injected sources with an empty fixture home | T009 positive authorization and delivery |
| 6 | TestReply checks ordering and replay rejection | T008 durable correlation, concurrency and restart |
| 7 | TestReply checks recipient mismatch, deferral, refusal, deadline and claim | Transport authentication, durable transitions and reasons |
| 8 | TestReply checks signed deltas, volume and candidate mismatch, unknown evidence and quarantine | Independent collection and integrated accounting |
| 9 | Recovery transition and false claims tested separately | T010 closure and escalation |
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

## Review regressions

The first two cases failed before the fixes and passed under the race detector afterward.

- TestDiskPreviewPersistenceBoundary records samples aged 70, 55, 40, 25 and 10
  minutes on a disposable volume fixture. A 60-minute persistence setting and
  20-minute maximum gap need 80 minutes of preview history. Status keeps its
  previous 65-minute window in this example.
- TestPreviewSimultaneousTransitions checks text and JSON for a suppressed
  availability restoration followed by an unsuppressed critical transition.

## Second review regressions

Both tests reproduced the findings before the fixes.

- TestPreviewDeviceEvidence covers a healthy replacement inheriting a critical tier,
  a critical replacement, missing or ambiguous device evidence and unavailable
  readings. It checks text and JSON uncertainty, preserves provisional evidence
  and keeps the unaffected filesystem eligible for a sustained indication.
- TestPreviewRestorationBoundary uses F03 availability events. Restoration at
  the exact boundary qualifies. Becoming unreadable then or restoring later
  blocks sustained pressure.

After the fixes the race tests passed for internal/hygiene and internal/alert,
the CLI disk preview tests and the monitor observation, recorder, fill rate,
filesystem target and future-sample tests. Formatting, go vet ./... and
git diff --check passed. These are focused results only.

## Third review regressions

Both traces failed before the correction.

- TestPreviewCarriedTierIdentity records a critical sample followed by a healthy
  replacement device. The second healthy observation still carries the critical
  tier under a three-sample recovery rule. The preview reports the current bytes
  and uncertain history until the third healthy observation clears the tier.
  Controls cover unchanged pressure, unchanged recovery, a missing entry sample,
  an unknown entry device and discarded history for an OK tier.
- TestPreviewSuppressedTierAcrossAvailability re-enters warning during cooldown.
  Text shows one suppression marker on tier entry and retains it during the
  unsuppressed availability loss and restoration events.

Increment C remains blocked on accepted safety, ownership and delivery providers.
These preview corrections enable no incident writes, requests or cleanup.

The worker's focused race rerun passed for internal/hygiene, internal/alert,
CLI TestDiskPreview and TestDiskPreviewPersistenceBoundary, and monitor tests
matching Test(Observe|Recorder|FillRate|NotFilling|FSTargets|FutureDated).
All four earlier review regressions passed. go vet ./..., gofmt -l . and
git diff --check passed.

## Increment gate

A and B are ready for PR review, not aggregate feature acceptance. The canonical
verification update is a targeted preview addition, not a completed whole-map audit.
The new recipe passed live with run-owned state; omission of state was refused.
No provider, transport, incident store or cleanup was enabled. T008–T015 retain the
integration and aggregate gates. Keep issue 43 open.
