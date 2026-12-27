# TRANSFER.EXE rc.4.0 — Universal Compression & CasaOS Terminal

## Intent

Rc.4.0 targets a fresh development volume without changing Cloudflared.
Every file type is eligible for lossless compression,
while the default `auto` mode keeps raw data when compression is not useful.
The image also gains a minimal BusyBox shell so CasaOS Terminal can inspect and
operate the container safely.

## Goals

- Make `COMPRESS=auto` assess every MIME type, including image, audio and video.
- Add `COMPRESS=force` for explicit lossless gzip compression.
- Decide raw versus gzip independently for each part in new uploads.
- Support download, resume, checksum and expiry for rc.4.0 transfers, including
  after a restart with the same volume.
- Show accurate compression totals in diagnostics where the data is available.
- Replace the scratch runtime with one BusyBox-based image supporting `/bin/sh`,
  `status` and `dashboard` while retaining non-root operation and the 256 MiB
  target.

## Non-goals

- No Cloudflared protocol or tunnel configuration changes.
- No compressed-wire download redesign in rc.4.0; that is a later release.
- No adaptive chunk-size or upload-routing changes.
- No requirement to migrate or support pre-rc.4 databases, links or partial
  uploads. Do not delete or rewrite old data; use a separate volume for tests.
- No SSH server, root shell, package manager or extra exposed port.

## Constraints and persistence

- Mixed-encoding uploads require completion, resume and download code to use
  each part's stored encoding rather than a single upload-wide encoding.
- The logical SHA-256 remains the hash of the original, decoded file bytes.
- Stored-size accounting remains distinct from original-size accounting.
- A failed compression attempt must fall back safely to raw for that part in
  `auto`; `force` must report a clear error if gzip cannot be produced.
- The server must validate decoded size and reject malformed or trailing gzip
  data as it does today.
- BusyBox keeps UID/GID `65532:65532`, `/data`, port `18080`, healthcheck,
  read-only rootfs and `no-new-privileges` deployment assumptions.

## Approaches considered

1. **Keep one encoding per upload and only remove MIME exclusions.** Lowest
   risk, but a heterogeneous file is still decided by its first 64 KiB and does
   not meet the approved per-part design.
2. **Compress every part unconditionally.** Simple, but can enlarge already
   compressed files and makes the default behavior waste CPU and storage.
3. **Per-part `auto`/`force` with raw fallback (selected).** Each part is
   evaluated independently; `auto` keeps gzip only when it saves bytes, while
   `force` preserves gzip even when it is larger. This meets the universal
   requirement while preserving sensible defaults.

## Design

### Compression negotiation

The create/status response advertises the configured mode and capability rather
than a single upload-wide encoding. The browser chooses an encoding for each
part after reading that part. Headers identify the selected encoding. The
server validates each new part against the mode saved when the upload was
created: raw only for `off`, raw or gzip for `auto`, gzip only for `force`.
Already committed parts remain immutable on retry or resume.

For `auto`, the browser compresses the current part and uses gzip only when the
compressed body is smaller than the raw body. For `force`, it always sends the
gzip result. A small bounded probe may remain an optimization, but it must not
exclude MIME types or decide the encoding of later parts.

### Storage and verification

Part metadata continues to record logical size, stored size, encoding, checksum
and blob path. Completion verifies every part's logical size and ordered part
metadata. The final checksum is over the logical file. All-raw and all-gzip
transfers use the same per-part metadata as mixed transfers.

### Client progress and metrics

Progress counts logical original bytes, while compression statistics count both
logical and wire/stored bytes. Retry bytes are not double-counted. UI and
dashboard changes are limited to displaying mode, raw/gzip part counts and
original/stored/saved totals where the values are known.

### CasaOS runtime

Use one BusyBox runtime image, not slim/full variants. Copy `/transfer` and the
BusyBox binary, retain the non-root user and existing entrypoint/healthcheck.
Provide `status` and `dashboard` command shortcuts through the application CLI
without adding a daemon or shell privilege escalation. Compose remains the
source of the rc.4 tag and keeps the existing security options.

## Acceptance criteria

- On a fresh rc.4.0 volume, raw, gzip and mixed files download intact and
  interrupted uploads resume after a restart without resending committed parts.
- New text, binary, image, audio and video fixtures all work in `auto`.
- `force` sends gzip for every eligible non-empty part and preserves SHA-256.
- `auto` may mix raw and gzip parts and completion accepts the mixture.
- Malformed gzip, wrong decoded size and trailing bytes are rejected.
- UI reports logical progress and compression totals without counting retries.
- `go test ./...`, race tests, vet, browser recovery/queue tests and Docker
  health pass under the 256 MiB limit.
- CasaOS-like `docker exec -it transfer /bin/sh` works as UID 65532, and
  `status`/`dashboard` produce useful output without changing production data.

## Open implementation details

The implementation plan will settle the exact API shape for compression mode,
the per-part resume invariant, dashboard aggregation queries, BusyBox copy
strategy and focused test fixtures before code changes begin.
