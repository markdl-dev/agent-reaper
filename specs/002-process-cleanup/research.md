# Research: Process Cleanup Plans with Revalidated Execution and Audit (F02)

Inputs: `spec.md`, the merged F01 code, the product plan (PP), and the operator's research digest
of the parallel reaper-research dossier. The digest is secondary material; every fact used here
was either spot-checked against a cited primary source or the installed man pages, or is
labelled as a design decision. No item in Technical Context remains `NEEDS CLARIFICATION`.

## R1 — Stability window: repeated full collections

- **Decision**: A stability window of `W` with `n` samples runs `n` complete collections
  (`proc.Collector.Collect` with sampling window `W/n`) and classifies each one. A tree is
  eligible only if, in **every** sample, the root is an `orphan-candidate` root with the same
  identity (`Identity.SameProcess` plus `SameImage` on comm/exe) and the same member set (pid
  and identity), and every member is an `orphan-candidate` member.
- **Rationale**: This reuses F01's bracketed collection and classification unchanged, so every
  F01 fail-closed rule (identity changes, late children, unreadable details, service map
  failure) applies in each sample. It also catches tree changes across the window, not just
  activity flips. A live scan on 2026-11-28 flipped an 81-process orphaned automation-browser
  tree between `in-use` and `orphan-candidate` across consecutive 1 s samples, so a single
  sample is not enough.
- **Alternatives**:
  - Extra `ps` CPU samples per pid only: cheaper, but blind to identity and tree changes
    between samples.
  - One long sample: averages away bursts.
- **Cost**: default 30 s / 3 samples is about 3 × (10 s + about 0.5 s collection). This fits
  SC-010 (window + 5 s). Per-sample windows must satisfy F01 `policy.CheckWindow`.

## R2 — Runaway eligibility

- **Decision**: Add a classification option that ignores activity (`IgnoreActivity`), used
  only to find runaway pre-candidates: roots that are `orphan-candidate` when activity is
  ignored, together with descendants that pass `memberBlock` except for activity. A
  pre-candidate becomes a runaway candidate when at least one threshold (RSS, CPU %, open
  files) is exceeded in every stability sample. Runaway targets need explicit `--runaway <pid>`.
- **Rationale**: This is exactly FR-013 ("every orphan-candidate condition except idleness").
  It reuses one decision procedure instead of a second hand-written rule set that could drift.
- **Open files**:
  - Linux: count entries in `/proc/<pid>/fd`.
  - darwin: no pure-Go public API exists. Raw `SYS_PROC_INFO` is not a supported ABI, and
    libproc needs cgo, which D-1 rejects. Use the trusted helper `/usr/sbin/lsof -n -P -w -F f
    -p <pids>` with a fixed argv and a 5 s timeout, only for pre-candidates and only in `plan`.
    A failure or timeout makes the criterion "unobservable" (missing evidence; FR-013).
  - The helper is read-only. It is added to F01's trusted-helper list (absolute path,
    root-owned, not group- or world-writable).

## R3 — Plan files and digest

- **Decision**:
  - The plan file content is the canonical JSON encoding of the plan body. A Go struct with a
    fixed field order is marshalled once; a strict decode with `DisallowUnknownFields` must
    re-marshal to identical bytes.
  - The digest is the lowercase hex SHA-256 of the file bytes (64 characters).
  - The digest is stored in the ledger's `plan-created` record and shown in the preview.
  - The file is written to `plans/<id>.json.tmp` with `O_CREAT|O_EXCL|O_NOFOLLOW`, mode 0600,
    then flushed durably (R5), renamed, and the directory flushed.
  - Plan IDs are `YYYYMMDDTHHMMSSZ-<16 hex>` from `crypto/rand` and are regex-validated before
    any path is built, so a path can never be injected.
- **Rationale**:
  - Hashing the exact bytes means any edit, reorder or duplicated key changes the digest.
  - Canonical re-marshal equality rejects ambiguous encodings.
  - Recording the digest in the ledger defeats replacing the plan file together with a
    recomputed digest.
- **Alternatives**:
  - An HMAC with a local key: it adds key management, and the local user is the trust
    boundary anyway.
  - A short confirmation code: rejected by FR-003/FR-020 (no prefix matching).

## R4 — Policy fingerprint

- **Decision**: SHA-256 over a canonical JSON encoding of the effective policy (every field
  except `Source`, with protect rules and overrides in file order). It is recorded in each plan
  and compared at apply.
- **Rationale**: FR-018 requires that any setting affecting eligibility or action invalidates
  outstanding plans. Hashing everything is simpler and stricter than choosing a subset.

## R5 — Durable storage

- **Decision**:
  - On darwin, flush with `fcntl(fd, F_FULLFSYNC)` (via `unix.FcntlInt`).
  - On Linux, use `fsync`.
  - After a rename or create, also flush the containing directory.
  - Failure to flush counts as failure to store (FR-038).
- **Evidence**: the installed `fsync(2)` man page states that macOS `fsync` does not guarantee
  data reaches permanent storage, and documents `F_FULLFSYNC` as the way to force it.
- **Cost**: a few milliseconds per record on Apple SSDs. Records per apply ≤ 2 + 2 × members.
  Fifty members is about 100 flushes, well inside SC-010's 10 s slack.

## R6 — Audit ledger

- **Decision**:
  - `audit.jsonl` in the state directory, mode 0600, opened with
    `O_WRONLY|O_APPEND|O_CREAT|O_NOFOLLOW`.
  - One JSON object per line, with `v`, `seq` (contiguous from 1), `time`, `user`, `prev`
    (SHA-256 hex of the previous line's bytes; empty for seq 1), `type`, `plan`, and
    type-specific fields.
  - A writer appends only while holding the state lock (R7), so sequence numbers cannot race.
  - The integrity check verifies:
    - every line parses strictly;
    - types are known;
    - `seq` is contiguous;
    - `prev` matches the previous line's hash;
    - there is no trailing partial line.
  - A trailing partial line is reported as "in progress" when another process holds the state
    lock; otherwise it is damage.
  - Plan status is derived only from the ledger: `plan-created`, `apply-started`, `apply-ended`
    and `interrupted` records, plus time for `expired`.
- **Rationale**:
  - The hash chain detects edits, deletions and reordering inside the file.
  - It is not a defence against a same-user attacker rewriting the whole file; that is
    documented as out of scope, because the local user is the trust boundary.
  - Deriving status from the ledger and refusing on integrity failure (FR-039) means a damaged
    ledger can only make plans unusable, never re-usable.
- **Alternatives**: SQLite (PP D-16 rejects a database); a status field inside plan files
  (would need rewriting a digest-covered file).

## R7 — State lock

- **Decision**:
  - The lock is `flock(LOCK_EX|LOCK_NB)` on `<state>/lock`, opened with
    `O_RDWR|O_CREAT|O_NOFOLLOW` at mode 0600.
  - It is held for the whole of `plan`, `apply` and `plan --escalate`.
  - If the lock is busy, the command refuses with exit code 6.
  - `audit` only probes the lock, with `LOCK_SH|LOCK_NB` on an existing lock file, to tell an
    in-progress partial record from damage. It never creates the lock file.
  - The tool never touches any other program's lock (FR-023).
- **Rationale**:
  - The kernel releases flock locks when the last descriptor closes, including on crash. This
    meets FR-022's automatic release with no PID or age heuristics. The installed `flock(2)`
    man page confirms the lock is attached to the open file.
  - flock on network volumes is unverified, so `doctor` reports the state directory's file
    system type.

## R8 — Exit and program-replacement watching (darwin)

- **Decision**:
  - Use kqueue `EVFILT_PROC` with `NOTE_EXIT|NOTE_EXEC|NOTE_FORK` (`x/sys/unix`
    `Kqueue`/`Kevent`), registered for every member of a tree before the tree's final table
    re-check. Each member's final identity check happens after its intent record and
    immediately before its signal.
  - A pending event is consumed before signalling:
    - exit means `gone`;
    - exec means `identity_mismatch`;
    - fork on an unsignalled tree means `raced`.
  - `ESRCH` at registration means `gone`.
- **Evidence**:
  - The installed `kqueue(2)` man page says `EVFILT_PROC` attaches by pid when the caller can
    see the process. It also lists `NOTE_EXIT`, `NOTE_EXEC` and `NOTE_FORK`.
  - XNU `filt_procattach` binds the knote to the proc object. This is dossier-cited and not
    re-checked locally, so register-then-revalidate is the safe order.
  - The process start time survives exec (`kern_fork.c` "Keep the original start time for
    exec'ed proc", spot-checked). So the identity tuple alone cannot see an exec, and
    `NOTE_EXEC` closes that gap from registration onward.
- **Residual race (documented, FR-047)**:
  - Between the final check and `kill(2)` there is no exact-process handle in pure Go.
    `proc_signal_with_audittoken` is private SPI and needs cgo.
  - A pid can only be reused after its process exits and is reaped. The watch reports that
    exit (NOTE_EXIT), and the tool checks for pending events last, just before `kill`.
  - The remaining window is the gap between that final event check and the `kill` system
    call. In that gap the target would have to exit, be reaped by its parent, and have its pid
    reused. macOS allocates pids sequentially and skips live pids, which makes this extremely
    unlikely. It is documented rather than claimed impossible.

## R9 — Linux apply

- **Decision**: On Linux, `apply` and `plan --escalate` are refused with the capability
  reason "program-replacement watching unavailable". `doctor` reports the same reason.
  `plan`, `plan list`, `plan show` and `audit` work.
- **Rationale**:
  - `pidfd_send_signal` gives an exact handle, but it still targets the process after an
    `exec`.
  - Exec notification needs the netlink process connector, which requires `CAP_NET_ADMIN`.
  - Without it, Linux cannot offer the same guarantees (FR-045). Refusing is honest and keeps
    CI meaningful: Linux runs the refusal tests, macOS runs the apply end-to-end tests.

## R10 — Signalling

- **Decision**:
  - Normal plans send `kill(pid, SIGTERM)` and nothing else; escalation plans send
    `kill(pid, SIGKILL)`. Every signal goes to a positive pid and is never sent to a group.
  - `EPERM` is recorded as `denied`; `ESRCH` as `gone`; any other error as `error`.
  - Within a tree, the root is signalled first, then descendants in breadth-first order.
    Reparenting of a descendant to pid 1 after a planned ancestor exits is the only permitted
    ancestry change.
- **Rationale**:
  - Root-first lets browsers and dev servers shut down their own children. Children that exit
    as a result are recorded `gone` without being signalled.
  - Leaves-first can make a live parent respawn children, which would abandon the tree as
    `raced`.
- **Shared wait**: after all trees are signalled, one wait loop runs, bounded by the policy
  wait, and processes kqueue events. At the bound each remaining member is probed once:
  same identity is `survived`, missing is `done`, changed is `raced`.

## R11 — Identity probe for a single pid

- **Decision**: Add `proc.ReadIdentity(pid)`:
  - On darwin it reads `kern.proc.pid.<pid>` for start time, uid, ppid, pgid, comm and state,
    and `kern.procargs2` for the executable. An executable that cannot be read counts as a
    mismatch.
  - On Linux the same fields come from `/proc`.
  - It is an interface (`execute.Prober`), so unit tests can inject an identity reader. This
    simulates PID reuse (AP-3) without forcing a real collision, as the research suggests.

## R12 — Test strategy and fixture safety

- **Decision**:
  - New fixture modes:
    - `ignore-term`: ignores SIGTERM and logs it;
    - `log-signals`: logs every received signal to `--siglog`, then exits on TERM;
    - `exec-on`: execs a differently named copy of itself when a trigger file appears;
    - `fork-on`: spawns a child when a trigger file appears;
    - `hog`: holds RSS above a given size;
    - `flip`: alternates busy and idle.
  - End-to-end apply tests run only on darwin. They always use an isolated `--state-dir`, an
    explicit test policy, and `--only`/`--runaway` restricted to fixture pids.
  - Before any `apply`, the test parses the plan and aborts unless every member pid belongs
    to a fixture the test started.
  - Decoy fixtures log signals, so the tests assert that no decoy received any signal (SC-003).
- **PID-reuse simulation (AP-3)**:
  - At unit level, an injected prober returns a different identity.
  - At end-to-end level, an exec-in-place fixture replaces its program after planning, giving
    the same pid and start time with a different image. Apply must record `identity_mismatch`,
    and the new image must log no signal.
  - A real PID collision cannot be forced safely and is not attempted.
- **Rationale**: Constitution IX requires tests that never act on real workloads; the plan
  content check is a second guard on top of `--only`.

## R13 — Exit codes

- **Decision**: These are added to F01's codes (0 OK, 1 runtime, 2 usage, 3 not found,
  4 policy):
  - **5 refused**: plan or authorization refused (unknown, expired, consumed, altered, wrong
    digest, changed policy, mode, capability).
  - **6 busy**: the state lock is held.
  - **7 ledger**: the ledger is damaged or cannot be stored durably.
- **Rationale**: Distinct codes let scripts and later features (F07/F08) react without
  parsing text.
