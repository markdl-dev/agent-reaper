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
