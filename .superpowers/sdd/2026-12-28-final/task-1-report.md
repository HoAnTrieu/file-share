# Task 1 report — storage budget

Branch verified: `release/2.0.0-final`.

## Commands and evidence

- `git branch --show-current` — exit 0; output `release/2.0.0-final`.
- `go test ./internal/config ./internal/storage ./internal/httpx` — exit 0.
- `go test ./...` — exit 0.
- `go vet ./...` — exit 0 after admission fixes.
- Final `go test ./...` — exit 0.
- Final `go vet ./...` — exit 0.
- `go build ./...` — exit 0 (Docker build declaration verified).
- Tests cover MAX_STORAGE_BYTES parsing for unset, zero, positive, negative, overflow and malformed values. Existing storage and HTTP suites pass.

## Changes

- Added strict optional byte-limit parsing and configured both Unix and Windows entrypoints.
- Added durable transfer budget accounting using maximum encrypted part and manifest commitments for uploading rows, and actual stored sizes for ready rows; serialized admission with creation.
- Create requests perform physical free-space admission and durable-cap admission under a single Store mutex through transfer creation; queue acquisition still follows checks and retains failure cancellation.
- Added focused concurrent admission, disabled cap, and persisted-budget-after-reopen tests.
- Admission failures return `storage.ErrStorageBudget`; HTTP creation maps them to 507 and cancels its acquired queue ticket.
- Physical free-space admission includes existing uploading commitments, the requested commitment, reserve, and active write reservations with checked int64 arithmetic.
- Added coverage for HTTP 507/queue release, ready accounting, deletion, stale cleanup, and physical-space commitments.

## Risks / follow-up

- Multiple server processes sharing one SQLite database do not share the in-process admission mutex.
- Physical free-space calculation retains existing best-effort behavior when OS free-space query fails; actual write errors continue through existing handlers.
- Ready transfer accounting uses stored manifest and total ciphertext size; uploading commitment uses configured chunk size and maximum per-part overhead.

Commit: `3a1f0ff` (`Account commitments in storage admission errors`), following `0c5ccee` for serialized admission.
