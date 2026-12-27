# TRANSFER.EXE 2.0.0

This release is for personal Windows and Docker/CasaOS deployments. It keeps
the one-file, one-link, no-account E2EE workflow and focuses on safe storage
admission, clear service policy and reproducible deployment. The WSL-oriented
development line remains separate on `short-time`.

## 2.0.0 Final

- Adds an optional server-wide storage budget with durable admission accounting.
- Refuses new uploads with HTTP 507 when the configured budget or disk reserve
  cannot accommodate the transfer; valid unexpired links are not evicted.
- Keeps rc.5.3 E2EE, queue, resume, expiry and browser behavior compatible.
- Documents measured rc.5.3 results and their limitations in `README.md`.

## Historical rc.5.3 notes

- The sender and receiver show a bilingual first-visit disclaimer. Acceptance
  is remembered in browser storage for that origin. About and Disclaimer
  remain available in the footer.
- Docker: add `docker-compose.lan.yml` to a base Compose file and set `LAN_IP`
  once. `LAN_PORT` defaults to 18443. Startup logs show the address, mapping
  and public certificate location. Existing proxy and storage settings remain.
- Windows: one APPLY for both ports, HTTPS toggle, public CA export and
  asynchronous clipboard writes.

Docker builds support direct HTTPS over a private IPv4 address. `LAN_HTTPS_URL`
is empty by default. Enable the matching private port binding and verify the
public CA on each device as described in [DEPLOY.md](DEPLOY.md#direct-lan-https).
The HTTPS port shares storage and queues with the tunnel. Links and QR codes
use the browser origin. Keep the rc.5 volume, including the private CA key,
protected. This candidate has not been published.

The Windows EXE supports the same opt-in `LAN_HTTPS_URL` listener and private
CA under its data directory. CA installation and Windows Firewall changes
remain explicit user steps. See `DEPLOY.md`.

## Changes in rc.5.1

For testing on Linux/amd64. From rc.5.0, keep the existing rc.5 data mount.
The previous CasaOS 10 GiB runs stopped during upload. Repeat that test on a
stable connection before relying on large transfers.

- The sender labels hashing and uploading separately. Both pages let you copy
  the original SHA-256. The receiver reports a match after verification.
- Part PUT, status GET and Complete recover from longer interruptions with up to
  eight delayed retries per operation. HTTP 507 preserves recovery state when
  enabled. Cancel still discards the upload.
- HTTP errors and cleanup logs omit internal SQL and filesystem details.
  Storage listings use bounded pages. The wire format and database schema are unchanged.

## rc.5 requirements

- **Mandatory browser E2EE (`e2ee-v1`)**: AES-256-GCM + HKDF-SHA-256 per upload,
  authenticated encrypted manifest, immutable ciphertext blobs, strong ciphertext
  ETag, and no downgrade path to the rc.4 plaintext contract. The server never
  receives the key, original filename/MIME/size/hash or plaintext content.
- **HTTPS or loopback secure context required**: HTTPS is required for non-loopback
  access; only localhost/127.0.0.1 loopback is trusted for local tests. Plain HTTP on
  LAN shows HTTPS instructions and does not upload or download. There is no
  automatic fallback to rc.4.
- **Key loss is permanent**: the browser shares the key in the link fragment
  (`/d/<id>#v1.<secret>`) and QR code. Recovery can keep an encrypted copy in
  IndexedDB during upload. The app never sends it to the server. If you lose the key and
  have no copy, the file cannot be recovered or read. Anyone with the complete link
  can read it while the server still serves it; expiry does not revoke already
  downloaded copies.
- **Browser support**: requires a secure context, Web Crypto and Web Worker.
  Downloads up to 10 GiB stream through File System Access
  (`showSaveFilePicker`/`createWritable`, Chromium-based browsers); files up to
  64 MiB can use the bounded Blob fallback. `CompressionStream` is optional (`auto`
  falls back to RAW; `force` reports an error when unavailable). Old browsers or
  plain HTTP LAN are refused with a clear message before transfer.
- **Fresh rc.5 storage only**: use the new volume `transfer_rc5_data` or CasaOS
  directory `/DATA/AppData/transfer-exe-rc5/data`. Older/pre-rc.5 and rc.4
  databases are **not migrated**: rc.5 refuses an existing non-rc.5 database before
  modifying it and does not touch old volumes. Old links and unfinished uploads are
  not transferred.
- **Rollback to rc.4 on a separate volume**: rc.5 uses its own storage and never
  modifies the rc.4 volume. To roll back, stop rc.5 and start the rc.4 image with
  its own separate rc.4 volume; leave the rc.4 volume untouched/unchanged and do
  not mount the rc.5 volume in rc.4. Back up each volume separately.
- **Admin policy**: with `ADMIN_TOKEN` empty (the compose default), admin listing
  and deletion are **disabled and return HTTP 403** (no unprotected mode). When
  configured, a Bearer token is required; `GET /api/admin/uploads` is bounded and
  paginated (`limit` default 100, cap 200; non-negative `offset`) and returns only
  server-observable metadata. The uploader can still delete its own transfer
  with `X-Write-Token` regardless of the admin setting.
- **Packaging/runtime**: local image `hoantrieu/file-transfer-exe:2.0.0-rc.5.3`,
  pinned single BusyBox runtime, UID/GID
  `65532:65532`, `/data`, port 18080, read-only rootfs, `no-new-privileges`, all
  capabilities dropped, 256 MiB memory limit and 256 pids. Linux dashboard shows
  `e2ee-v1`, wire counters and fixed policy; compression ratio is shown on the
  sender only because the server stores ciphertext. Health reports version
  `2.0.0-rc.5.3`.
- **Checks**: release checks cover old-config detection, health/version, bounded
  runtime, old-volume refusal, encrypted traffic/storage/logs, restart persistence,
  disabled/bounded admin, Compose config and disposable local Docker. Large 10 GiB
  measurements, soak/RAM results and full-branch verification are tracked
  separately; they are not claimed by this note as production readiness.

# TRANSFER.EXE 2.0.0-rc.4.0 (historical local candidate, unpublished)

- Use fresh development storage. No pre-rc.4 migration. Old volumes and release tags are separate.
- Per-part client gzip on every file type: `auto` (default), `off`, `force`. FORCE can expand data and requires browser compression support.
- Mixed RAW/GZIP resume, original-byte SHA-256 and Range, committed savings in the browser and Linux dashboard.
- Non-root BusyBox shell with `status` and `dashboard`. No Cloudflared changes or claims of improved Tunnel throughput.

# TRANSFER.EXE v2.0.0-rc.1 (historical prerelease)

This prerelease is built from the reviewed working tree after the v1.0.0 release. It includes a Windows x64 GUI archive and a separately published Linux/amd64 Docker image:

`docker.io/hoantrieu/file-transfer-exe:2.0.0-rc.1`

The Docker image does **not** include arm64 support yet. The older v1.0.0 release, tag, and assets are unchanged.

Highlights:
- Optional `COMPRESS=auto` for compressible uploads (default `off`); existing raw uploads remain readable. Ordinary downloads and ranges return original bytes.
- Upload integrity, queue, range, rate-limit, and download error-handling fixes; absolute five-minute part-upload read deadline.
- Read-only Linux CLI status dashboard: `docker exec -it transfer /transfer --dashboard`.
- CasaOS Compose example and deployment/backup instructions in `DEPLOY.md`.
- Keyboard, reduced-motion, mobile and progress-feedback improvements to the web interface.

Before enabling compression or upgrading persistent data, stop the app and back up its entire `/data` volume (database **and** blobs). The v1.0.0 binary cannot correctly serve gzip uploads created by this release. A rollback must use a pre-compression backup or wait until compressed uploads have expired. Keep `TRUST_PROXY=0` unless the origin is accessible only through your trusted proxy; set `PUBLIC_URL` to the real external HTTPS hostname, not localhost.

Windows: unzip the `TRANSFER-EXE-2.0.0-rc.1-win64.zip` archive and read `README.txt`; install scripts may require elevation. The archive includes its executable SHA-256 in `SHA256SUMS.txt`. This is an unsigned prerelease; verify the archive checksum shown on the GitHub release page before installing.

Known limits: Linux image is amd64 only; no real CasaOS-host load benchmark is included. Test large transfers through your proxy/tunnel before relying on this prerelease for important data.
