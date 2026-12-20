# TRANSFER.EXE 2.0.0-rc.4.0 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Compress any file type losslessly on the sender, preserve existing transfers and ship one non-root CasaOS Terminal image.

**Architecture:** Persist the negotiated policy once on creation; use existing per-part SQLite metadata and the existing decoded download path. Count stored bytes separately from HTTP traffic. Integrate the independent [BusyBox plan](2026-12-20-casaos-terminal.md) after the compression tests.

**Tech Stack:** Go 1.24, modernc SQLite, browser CompressionStream/XHR, Playwright, Docker BuildKit, BusyBox, Linux/amd64.

**Spec:** [Approved compression design](../specs/2026-12-20-rc4-universal-compression-design.md) and [CasaOS design A](../specs/2026-12-20-casaos-terminal-design.md).

## Global Constraints

- Baseline `3c62153` (rc.3.3); local work only. No production changes, Cloudflared changes, automatic restarts, old tag replacement, release push or merge.
- Preserve existing links, expiry, queue tickets, retry limits, Range/If-Range, SHA-256 over original bytes and all existing blobs. No compressed-download redesign.
- Every MIME and extension eligible. Three concurrent 4 MiB parts, independent gzip members, encoded limit chunk + 64 KiB; never buffer the whole file.
- One BusyBox image, UID/GID `65532:65532`, `/data`, `18080`, healthcheck, read-only rootfs, `no-new-privileges`, 256 MiB. No SSH, package manager or additional service.
- Keep Matrix styling. Test only isolated loopback containers and disposable volumes; stage named paths only, not unrelated work or private benchmark data.

## Review Focus

1. A partial rc.3.3 upload resumed after a mode change must keep its original encoding (tasks 1–2).
2. Out-of-order mixed PUTs must not block one another or break a Range across their boundary (task 2).
3. A lost acknowledgement and a duplicate PUT must not inflate storage totals or trigger needless retransmission (tasks 2–3).
4. Missing/broken CompressionStream and expanding gzip must produce distinct AUTO and FORCE behavior (task 3).
5. Terminal exit and container restart must preserve data and the non-root healthcheck (task 4).

---

### Task 1: Persist upload policy without rewriting blobs

**Files:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/storage/storage.go`, `internal/storage/parts_test.go`, `main.go`, `main_windows.go`.

**Interfaces:** Consume `COMPRESS`; produce `config.CompressionMode(value string, set bool) string`, `storage.Upload.CompressionMode string` and `(*Store).CreateUploadWithMode(id, name string, size int64, mime string, expiryDays int, mode string) (*Upload, error)`.

- [ ] `TestCompressionMode`: `CompressionMode("",false)=="auto"`; explicit `off`, `auto`, `force` round-trip; empty or invalid explicit value falls back to `off`. `TestUploadPolicyReopen`: migrate a pre-rc.4 DB; assert legacy mode `""`, new mode `"force"` via GetUpload and ListUploads after reopen, unchanged part metadata and bytes.
- [ ] Run `go test ./internal/config ./internal/storage` → missing policy API.
- [ ] In both entrypoints use `config.CompressionMode(os.LookupEnv("COMPRESS"))`. Add `uploads.compression_mode TEXT NOT NULL DEFAULT ''` via ensureColumn. Insert mode atomically; update both scanners. Existing CreateUploadWithID delegates with empty mode for legacy fixtures. Do not infer upload generation from part count.
- [ ] Repeat tests → PASS; `git diff --check` → clean.
- [ ] Commit task paths: `Persist compression policy while preserving legacy uploads`.

### Task 2: HTTP contract, mixed-part integrity and committed metrics

**Files:** `internal/httpx/server.go`, new `internal/httpx/compression.go`, new `internal/httpx/compression_test.go`, `internal/httpx/server_test.go`, `internal/status/status.go`, `internal/status/status_test.go`, `internal/dashboard/dashboard.go`, `internal/dashboard/dashboard_test.go`.

**Interfaces:** Consume task 1 and `ListParts`. Produce `compressionMode` (`off|auto|force|legacy`), `compression` (`none|gzip`) on create/status. Status retains `receivedParts`, `partEncoding` (omit if empty; `raw|gzip|mixed`), adds `partEncodings` keyed by decimal part number. Status and Complete return `compressionStats:{rawParts,gzipParts,originalBytes,storedBytes}` (integers). Never expose paths.

- [ ] `TestPolicyAdmission`: AUTO advertises gzip even for `image/jpeg`, `audio/mpeg`, `video/mp4`, unknown and empty MIME; OFF rejects gzip, FORCE rejects raw before reading a body (400). `TestLegacyResume`: resume raw under force and gzip under off; reject a different encoding. Preserve `TestConcurrentPartPublication` for legacy records.
- [ ] `TestMixedRoundTrip`: 1024-byte test chunks, commit gzip #2 before raw #1, both 204. Expect `partEncoding=="mixed"`, originalBytes 2048; SHA matches decoded concatenation. GET with opt-in gzip returns identity; `bytes=1000-1049` with matching If-Range returns 206 and `data[1000:1050]`. Different content at same index → 409, changed encoding at same index → 400. Retain malformed/trailing gzip checks; add wrong decoded size and extra gzip member → 400.
- [ ] `TestCommittedCompressionMetrics` and `TestRenderCompression`: same PUT twice returns 204 twice but counts one stored part; rejected PUT counts zero. For original 10, stored 30 expect `saved=-20`, never unsigned wrap. Empty totals must not divide by zero.
- [ ] Run `go test ./internal/httpx ./internal/status` and Linux `go test ./internal/dashboard` → missing contract/metrics, mixed rejection.
- [ ] Create uploads with task 1 policy. Implement `(*Server).validPartEncoding(w http.ResponseWriter,u *storage.Upload,partNo int,encoding string) bool` at admission and locked publication. AUTO permits either on new indices, OFF raw only, FORCE gzip only. Legacy uses first published encoding or old offer until first publication. Keep immutable parts, checksum conflicts and existing limits. Unknown persisted policies fail closed.
- [ ] Derive status fields from one ordered ListParts result and Complete stats from the already verified list. Keep current all-gzip opt-in and per-part decoding. Add `status.CompressionStats` with the four int64 JSON fields above, `(*Tracker).RecordStored(stats CompressionStats)` after successful AddEncodedPart only and `(*Tracker).SetCompressionMode(mode string)` at server initialization. Support nil tracker. Render configured mode and committed totals **since process start** separately from existing original/wire attempt counters. Signed savings = original minus stored.
- [ ] Repeat Go tests → PASS, including legacy, retries, same-index races and ranges. Run Linux tests via `wsl -d Ubuntu-22.04 docker run --rm --mount 'type=bind,source=.,target=/src,readonly' -w /src golang:1.24-alpine go test -count=1 ./...`.
- [ ] Commit task paths: `Validate per-part gzip policies and report committed savings`.

### Task 3: Sender selection, resume and Matrix statistics

**Files:** `web/app.js`, `web/index.html`, `tests/compression_browser_e2e.py`, `tests/recovery_browser_e2e.js`, `tests/queue_reload_e2e.js`, `tests/filename_browser_e2e.js`.

**Interfaces:** Consume task 2; `encodePart(raw: ArrayBuffer, mode: string): Promise<{body:ArrayBuffer|Uint8Array,encoding:string}>` in `web/app.js`. Render `#compressionLine` using textContent, existing muted styling and signed savings.

- [ ] Extend `tests/compression_browser_e2e.py` using `BASE` and `MODE`. With random 4 MiB + repeated 4 MiB + short random tail expect AUTO `[raw,gzip,raw]`, FORCE all gzip and OFF all raw. Also submit compressible text, image, audio, video and extensionless binary fixtures. Assert original SHA-256 for GET and native download and exact committed counters on screen. Disable or throw from CompressionStream: AUTO raw, FORCE visible gzip-specific error, no raw PUT and released ticket.
- [ ] Extend lost ACK test to drop committed gzip #2 in mixed AUTO after raw #1. Assert one PUT for #2, no doubled totals, 99% before Complete, 100% after. Resume partial mixed upload after reload, verify only missing parts are sent; check 320px layout.
- [ ] Run against isolated task 2 server with `COMPRESS=auto`: `python tests/compression_browser_e2e.py` and `bun tests/recovery_browser_e2e.js ack` → old whole-file selection or missing stats fails.
- [ ] Select once inside worker before retry loop. AUTO keeps gzip only if strictly smaller; failed compression falls back for that part only. FORCE requires gzip even if larger, surfaces errors without generic toast overwrite. OFF never probes. Legacy or absent mode preserves old selection/locked resume. For lost ACK check the requested index's encoding and `receivedParts`; fall back to uniform status for old servers. Seed totals from peek, add each confirmed index once, replace with authoritative Complete stats; clear on new selection. Preserve logical progress and Cancel.
- [ ] Rebuild and rerun browser matrix with matching isolated servers for all modes. Run `bun tests/recovery_browser_e2e.js`, `bun tests/queue_reload_e2e.js`, `bun tests/filename_browser_e2e.js` against loopback AUTO with queue capacity one and Playwright on NODE_PATH → all PASS.
- [ ] Commit task paths: `Compress independently in browser workers and show confirmed savings`.

### Task 4: BusyBox, upgrade rehearsal and release gates

**Files:** `Dockerfile`, `tests/casaos_terminal.sh`, new `tests/rc4_upgrade.py`, `docker-compose.casaos.yml`, `docker-compose.yml`, `docker-compose.homelab.yml`, `README.md`, `DEPLOY.md`, `RELEASE_NOTES.md`, `progress.md` (new section only).

**Interfaces:** `status` → `/transfer --dashboard-once`, `dashboard` → `/transfer --dashboard` via PATH scripts; `tests/rc4_upgrade.py OLD_IMAGE NEW_IMAGE` owns only its uniquely named test volume and loopback containers.

- [ ] Follow the linked BusyBox plan with rc.3.3 as negative control. `tests/rc4_upgrade.py` creates ready and partial raw/gzip fixtures on rc.3.3, reopens volume on candidate, checks old links, remaining PUTs, completion, hashes and Range, then mixed AUTO after restart. Assert health, 256 MiB limit, no OOM and volume marker survives. Clean only test resources in finally.
- [ ] Run `sh tests/casaos_terminal.sh hoantrieu/file-transfer-exe:2.0.0-rc.3.3` → missing `/bin/sh`. Upgrade control with old image as candidate → mixed upload fails.
- [ ] Use digest-pinned official BusyBox stable runtime with executable LF scripts and existing entrypoint. Set example defaults to `auto`, retain explicit `off`, document backup of DB and blobs, legacy resume, FORCE expansion, rollback limits, admin-only shell and unchanged Tunnel. Validate candidate tag locally before updating CasaOS template; clearly mark unpublished images.
- [ ] In WSL run `docker build --build-arg VERSION=2.0.0-rc.4.0 -t transfer:rc4-test .`, `sh tests/casaos_terminal.sh transfer:rc4-test`, `python3 tests/rc4_upgrade.py hoantrieu/file-transfer-exe:2.0.0-rc.3.3 transfer:rc4-test` and `docker compose -f docker-compose.casaos.yml config -q` → PASS. Confirm interactive dashboard exits without stopping PID 1.
- [ ] Run `go test -count=1 ./...`, `go test -race -count=1 ./...`, `go vet ./...`, Linux suite from task 2 and final image browser checks from task 3. Record measured results and any untested GUI steps, not production claims. `git diff --check` → clean.
- [ ] Commit scoped task changes: `Provide non-root CasaOS Terminal and validate rc.4.0 upgrades`. Leave publication and deployment separate.
