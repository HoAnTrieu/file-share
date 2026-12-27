# Task 1 report — storage budget

Branch verified: `release/2.0.0-final`.

## Commands and evidence

- `git branch --show-current` — exit 0; output `release/2.0.0-final`.
- `go test ./internal/config ./internal/storage ./internal/httpx` — exit 0.
- `go test ./...` — exit 0.
- Tests cover MAX_STORAGE_BYTES parsing for unset, zero, positive, negative, overflow and malformed values. Existing storage and HTTP suites pass.

## Changes

- Added strict optional byte-limit parsing and configured both Unix and Windows entrypoints.
- Added durable transfer budget accounting using maximum encrypted part and manifest commitments for uploading rows, and actual stored sizes for ready rows; serialized admission with creation.
- Create requests run admission before queue acquisition, retaining existing queue error handling.

## Risks / follow-up

- Admission check and transfer creation are individually serialized only by this Store process. Separate processes sharing one SQLite database are not coordinated by the in-process mutex.
- Physical free-space calculation remains best-effort as in existing `EnsureFreeSpace`; underlying write errors remain handled by existing callers.
- Completion/restart/concurrent admission-specific new cases were not added; existing focused suites pass.

Commit: pending.
