# TRANSFER.EXE

<p align="center"><strong>One file. One link. No account. End-to-end encrypted.</strong></p>

A Matrix-pixel file transfer server with mandatory browser end-to-end encryption
(`e2ee-v1`), resumable uploads, a two-lane queue, and a lightweight Docker image.

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-39ff14?style=flat-square" alt="MIT license" /></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.25-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.25" /></a>
  <a href="docker-compose.yml"><img src="https://img.shields.io/badge/docker-compose-2496ED?style=flat-square&amp;logo=docker&amp;logoColor=white" alt="Docker Compose" /></a>
  <a href="RELEASE_NOTES.md"><img src="https://img.shields.io/badge/release-v2.0.0-39ff14?style=flat-square" alt="TRANSFER.EXE 2.0.0" /></a>
</p>

[Get started](#quick-start) · [See the interface](#screenshots) · [Measured results](#measured-results) · [Configure](#configuration) · [Deploy to CasaOS](DEPLOY.md)

<p align="center">
<img src="docs/screenshots/web-home-desktop.webp" width="700" alt="TRANSFER.EXE web upload page in the green Matrix theme" />
</p>

## Measured results

The table below reports the completed **rc.5.3** comparison run from December
26, 2026 UTC. It used the same seven source files and verified downloaded file
size and SHA-256. These are observations from one client and route, not a
speed guarantee or a wire-speed claim.

| Client route to CasaOS | Uploads | Verified downloads | 5 GiB ZIP upload | 5 GiB ZIP download |
|---|---:|---:|---:|---:|
| VNPT · public tunnel | 33/33 | 33/33 | 43.85 Mbps | 143.71 Mbps |
| Viettel · public tunnel | 33/34 | 33/33 | 62.29 Mbps | 86.24 Mbps |
| Viettel · direct LAN HTTPS | 33/33 | 33/33 | 66.29 Mbps | 88.41 Mbps |

Across the three runs, **99/99 downloaded files matched the source size and
SHA-256**. The extra Viettel public upload was interrupted by the runner's
timeout and was rerun successfully; it is not counted as an application
failure. The LAN run required certificate-verification bypass after the local
CA was not trusted, so it is a connectivity result, not proof of trusted LAN
PKI. The AWS/WSL development line is measured separately and is not mixed into
these rc.5.3 figures.

## WSL development

The `short-time` branch is the WSL-oriented development line. It stays separate
from the personal/homelab `main` release while its direct AWS test environment
and short-expiry policy evolve. Its results are not release claims for this
README.

## Features

- **Mandatory `e2ee-v1` encryption** — the browser encrypts file content, name, MIME,
  SHA-256 and compression metadata with Web Crypto (AES-256-GCM, HKDF-SHA-256). The
  server stores and streams immutable ciphertext and never receives the key.
- **One file per link** — 1 byte to 10 GiB, 1–2560 parts of 4 MiB (last part
  shorter), no sign-up, unguessable URL.
- **1 / 3 / 7 day expiry** — chosen per transfer and enforced by the server.
- **Resumable uploads** — up to 3 parts in flight, bounded retries, per-part SHA-256,
  and browser recovery through IndexedDB/Web Locks after a tab closes.
  On connection failures, HTTP 408, 429 or most 5xx responses, part uploads,
  status checks and completion retry after 1, 2, 4, 8, then four 16-second waits.
  HTTP 507 stops retries immediately. If recovery is enabled, select the same
  file in the same browser profile and click Upload to resume before expiry.
  Cancel discards the session.
- **Verified downloads** — encrypted manifest is authenticated before queue or
  allocation; each part is hash-checked, decrypted and decompressed in order; the
  whole-file SHA-256 must match before the output is committed.
- **Two FIFO lanes** — 1 upload + 1 download by default; waiting clients see rank and ETA.
- **Matrix pixel theme** — near-black UI, accent presets, custom color, music.
- **Automatic cleanup** — startup and every 30 minutes; expired, stale and orphan files.
- **Low RAM** — streams to disk; never buffers a whole transfer. Container runtime
  uses a 256 MiB memory limit with no extra swap allowance, non-root UID/GID
  65532, read-only rootfs and no-new-privileges.
- **Docker or Windows** — pinned non-root BusyBox image with a read-only CLI
  dashboard, plus a Windows desktop GUI. The Windows build serves the same rc.5
  web application and requires fresh rc.5 data.

### What the server can see and what happens if you lose the key

The browser generates the secret and shares it in the link fragment
(`/d/<id>#v1.<secret>`) and QR code. During upload, recovery can keep an
encrypted copy in IndexedDB. The app does not send it to the server or put it
in logs or query strings. **If you lose the key and have no copy of it, the file cannot be
recovered or read — not even by the server operator. Lost keys are lost forever.**
Anyone who has the complete link can read the file while the server still serves it;
expiry does not revoke copies that were already downloaded. The server can observe
IP addresses, transfer times, ciphertext sizes, part counts, expiry, IDs and link
access, and may infer something from size changes, but not file contents or names.
For uncompressed records the original length can be inferred from the wire length.
This assumes trusted browser code: a compromised origin could serve modified
JavaScript that reads the secret or file.

### HTTPS, browser support and no downgrade

`e2ee-v1` requires a secure context: **HTTPS is required** for non-loopback access
(only `localhost`/`127.0.0.1` loopback is trusted for local testing). **Plain HTTP on
LAN shows instructions to open the HTTPS address and does not upload or download.**
The server rejects the old rc.4 upload contract and has no downgrade path to it.

Supported browsers need Web Crypto, Web Worker and the standard APIs used by the
page. File System Access (`showSaveFilePicker`/`createWritable`) is required to
stream downloads larger than 64 MiB (Chromium-based browsers); files up to 64 MiB
can use the bounded Blob fallback in browsers without that API. CompressionStream
is optional (`force` reports an error if unavailable; `auto` falls back to RAW).
Very old browsers or browsers without Web Crypto/Worker are refused with a clear
message before any transfer. Expect script loading, Worker code and dependencies to
come from the same origin only (CSP; no analytics).

## Screenshots

A look at the upload, queue, download, and mobile experiences. These are UI previews, not performance benchmarks.

| Uploading | Link ready |
|:--:|:--:|
| <img src="docs/screenshots/web-uploading.webp" alt="Uploading a file" /> | <img src="docs/screenshots/web-done.webp" alt="Share link and QR code" /> |
| Live chunk progress. | Share link, QR and countdown. |

| Queue | Download page |
|:--:|:--:|
| <img src="docs/screenshots/web-queue.webp" alt="Waiting in the queue" /> | <img src="docs/screenshots/web-download.webp" alt="Download page" /> |
| FIFO rank and automatic start. | Streams to disk, with a send-your-own-file action. |

| Mobile, 390 px | Amber accent |
|:--:|:--:|
| <img src="docs/screenshots/web-mobile.webp" alt="Mobile layout" /> | <img src="docs/screenshots/web-home-amber.webp" alt="Amber accent" /> |
| Full-width controls, no overflow. | Accent presets change the whole palette. |

<p align="center">
  <img src="docs/screenshots/exe-dashboard.webp" width="280" alt="Windows dashboard" /><br />
  <sub>Windows dashboard: port, URL, queue counts, cleanup and restart.</sub>
</p>

## Quick start

### Docker (build from source)

```bash
git clone https://github.com/HoAnTrieu/file-share.git
cd file-share
docker compose up -d --build
```

Open **http://localhost:8080** (`localhost`/`127.0.0.1` loopback is a trusted
secure context for local testing; LAN/remote access requires HTTPS). Keep your
existing rc.5 volume for patch updates. A first rc.5 installation uses a **fresh
`transfer_rc5_data` volume and refuses existing older databases**. Do not reuse a
pre-rc.5/rc.4 volume: previous links and unfinished transfers are **not migrated**
or supported, and rc.5 does not modify old volumes. Keep any rc.4 volume untouched;
see the rollback note below.
Copy `.env.example` to `.env` to change `PORT`, `PUBLIC_URL`,
`LAN_HTTPS_URL`, or lane capacity.
For the **Linux/amd64** candidate image and CasaOS instructions,
see [`docker-compose.casaos.yml`](docker-compose.casaos.yml) and [`DEPLOY.md`](DEPLOY.md).
Other architectures can build from source until a multi-arch image is published.

**Direct LAN transfers (Docker, local rc.5.3 build):** use the
`docker-compose.lan.yml` override with `LAN_IP` and optional `LAN_PORT`
to generate the mapping and URL together. For manual setup, set
`LAN_HTTPS_URL=https://192.168.1.61:18443` using your private IPv4 address,
enable the matching host port mapping and trust the verified public CA on
each device. [Setup and CA verification](DEPLOY.md#direct-lan-https).
The default is off. LAN links and QR codes use the LAN origin. Port 18080
continues to serve the existing proxy. Plain HTTP on a LAN IP stays blocked.

The Windows rc.5.3 EXE has one APPLY button for HTTP and HTTPS, supports `LAN_HTTPS_URL` and creates a private CA
under its configured data directory. It never changes Windows certificate trust
or Firewall settings automatically. See
[`DEPLOY.md`](DEPLOY.md#windows-exe-self-signed-lan-https) for setup.

### Rollback to rc.4 (separate volume)

rc.5 uses separate storage from rc.4. **Rollback to rc.4** means starting the
rc.4 binary/image with its own rc.4 volume (for example `transfer_rc4_data` or
`/DATA/AppData/transfer-exe-rc4/data`); the rc.4 volume stays untouched by rc.5.
Do not mount the rc.5 volume in rc.4: rc.4 cannot read `e2ee-v1` transfers, and
rc.5 will refuse an rc.4 database rather than upgrade or migrate it. Back up each
volume separately before switching versions.

### Windows

Download `TRANSFER-EXE-<version>-win64.zip` from [Releases](https://github.com/HoAnTrieu/file-share/releases) when published.
The Docker release does not include a Windows archive. rc.4.0 and older releases are
separate and are not upgraded in place. Use a fresh rc.5 data directory.

- `install.bat` — administrator install to `%ProgramFiles%\TransferExe`, data in `%ProgramData%\TransferExe\data`, firewall rule, shortcuts.
- `start.bat` — portable mode; data stays in `.\data` next to the exe.

The exe is a GUI app (no console). Default port: **8080**. Use HTTPS (for example
a local reverse proxy/tunnel) or loopback access for the browser E2EE features.

### From source

```bash
go run . --port 8080
```

## Configuration

### Linux / CasaOS CLI dashboard

The Linux image includes an optional, read-only Matrix-style terminal status
view. It connects over a private socket under `/data` to the running server;
it does not open a new network port or require an admin token:

```bash
docker exec -it transfer-rc5 /bin/sh                     # CasaOS Terminal; trusted admins only
docker exec transfer-rc5 status                          # shortcut for --dashboard-once
docker exec -it transfer-rc5 dashboard                   # shortcut for --dashboard
docker exec -it transfer-rc5 /transfer --dashboard       # live; Ctrl+C closes the view only
docker exec transfer-rc5 /transfer --dashboard-once      # one plain snapshot for scripts
```

Use the same `--data` directory as the running container if you changed the
default. `docker logs transfer-rc5` remains the place for full server logs.

The dashboard identifies `e2ee-v1` and displays only what the server can observe.
Because the server stores ciphertext, **compression ratio is shown on the sender
only**; the dashboard shows the fixed policy and wire byte counters, not
raw/gzip counts or server-side saved bytes. `BYTES wire` counts upload/download
HTTP body bytes including retries. Queue time sums waits of promoted tickets.
Write time covers upload file writes, and verification time includes reading and
hashing completed parts. Heap is Go heap allocation; container usage also includes
other memory and file cache. An interruption after the server finishes writing may
only appear as a retry.

### Encrypted download recovery

On HTTPS or localhost (secure context), the browser authenticates the encrypted
manifest first and then streams decrypted, verified parts. With a save picker
(File System Access API), downloads up to 10 GiB retry while the tab stays open;
select the destination before entering the queue. The page validates the ciphertext
ETag, byte range and per-part hashes before committing. Browsers without the picker
can use a bounded Blob (≤64 MiB); larger files are refused before taking a queue
slot. Plain HTTP on LAN is not a secure context: it shows HTTPS instructions and
does not transfer. Reloading closes the page session; reopening the full link
starts the download again from the beginning.

Direct encrypted GETs remain supported. API clients that reserve a slot with
`POST /api/downloads/{id}/queue` or receive `202` should poll
`GET /api/queue/{ticketId}` until active and use
`GET /api/downloads/{id}?ticket={ticketId}`. Each response releases its slot.
Resume requests may need to queue again. Treat ticket URLs and full links as
private. The download endpoint serves ciphertext only; a native browser download
of that response is not a decrypted result.

| Variable | Default | Meaning |
|---|---|---|
| `PORT` | `8080` (local), `18080` (homelab) | Host port mapped to container port `18080`. CasaOS sets `18080` directly. |
| `PUBLIC_URL` | empty | Exact public HTTPS origin, including non-default port, accepted when a proxy rewrites Host. Links use the browser's current origin. |
| `LAN_HTTPS_URL` | empty | Optional direct Docker listener, e.g. `https://192.168.1.61:18443`. Bind its port on the private host IP and [verify the CA](DEPLOY.md#direct-lan-https). |
| `MAX_UPLOADS` | `1` | Upload lane capacity, 1–4. |
| `MAX_DOWNLOADS` | `1` | Download lane capacity, 1–4. |
| `MAX_STORAGE_BYTES` | unset | Optional server-wide byte budget. `0`/unset disables the budget; a positive integer reserves uploading commitments and counts completed encrypted data. Rejected admissions return HTTP `507`; valid links are not evicted. |
| `COMPRESS` | `auto` | Browser-side compression policy sent to the client: `off` (RAW), `auto` (keep GZIP only when smaller), `force` (always GZIP). Stored with each upload at creation and fixed for its lifetime. |
| `ADMIN_TOKEN` | empty | Admin bearer token. **When empty, admin listing and deletion are disabled and return HTTP 403.** Set a strong private token to enable them; send `Authorization: Bearer <token>`. `GET /api/admin/uploads` is bounded and paginated (`limit` default 100, capped at 200; `offset` non-negative) and returns metadata only (no names, manifests, tokens or keys). |
| `TRUST_PROXY` | `0` | Set `1` behind a reverse proxy to trust `X-Forwarded-For` / `X-Real-IP`. |
| `DATA_DIR` | `/data` | Container data directory. |
| `LISTEN` / `--listen` | `0.0.0.0:18080` | Source server listen address. |
| `--port` | `18080` source / `8080` exe | Listen port shortcut. |

> [!IMPORTANT]
> `e2ee-v1` is mandatory and there is no downgrade path to the rc.4 plaintext
> protocol. Each upload keeps its compression policy chosen at creation, even
> after a restart. An unavailable or failing browser compressor falls back to raw
> in `auto` and stops the upload in `force`. See [DEPLOY.md](DEPLOY.md) for fresh
> storage, HTTPS, backups and the separate rc.4 rollback volume.

## LAN, firewall and proxies

- Windows: allow the chosen TCP port on the **Private** profile only when needed,
  and put an HTTPS reverse proxy/tunnel in front for LAN/remote browser use. If
  Windows marks the network **Public**, switch it to Private or add a deliberate
  Public rule.
- Linux: `sudo ufw allow 443/tcp`; expose only the HTTPS proxy/tunnel, not the
  plain HTTP app port, to the network.
- WSL2: use a Windows portproxy plus a Private firewall rule, or
  `networkingMode=mirrored`. See [DEPLOY.md](DEPLOY.md).

Behind nginx, terminate TLS and keep the body limit just above one encrypted part
and long download timeouts:

```nginx
server {
    listen 443 ssl http2;
    server_name files.example.com;
    # ssl_certificate ...; ssl_certificate_key ...;

    client_max_body_size 8m;
    location / {
        proxy_pass http://127.0.0.1:18080;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_request_buffering off;
        proxy_buffering off;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }
}
```

Only set `TRUST_PROXY=1` when direct access to the origin is blocked and the trusted
proxy supplies forwarding headers; otherwise clients can spoof their IP. Set
`PUBLIC_URL` to your public HTTPS hostname, not `127.0.0.1`. Check your proxy or
tunnel provider's current body-size and transfer policies before relying on
multi-GB transfers. See [DEPLOY.md](DEPLOY.md) for a reverse-proxy example.

## How it works

1. The browser derives per-purpose AES-256-GCM keys from a random 32-byte secret
   using HKDF-SHA-256 (salt = upload ID) and authenticates each part and manifest
   with AAD binding version, ID, kind, index and count. A per-upload compression
   policy (`auto`, `off`, `force`) is applied inside the encrypted part; content,
   name, MIME, source size and SHA-256 stay encrypted in the manifest.
2. The browser hashes the source file with a pinned SHA-256 implementation before
   reserving queue space, sends up to three 4 MiB parts in flight, checks each
   returned ciphertext status, and handles lost PUT/Complete acknowledgements
   idempotently. `.part` records are 30 bytes to `4 MiB + 64 KiB + 29` bytes.
3. The server stores immutable ciphertext blobs and hashes them. Complete verifies
   all part sizes/hashes and creates a strong ETag from the concatenated ciphertext.
   The server never sees plaintext, the key or the original filename/hash.
4. Downloads authenticate the manifest, reserve a queue slot, stream ciphertext in
   order over one GET (with Range/If-Range and single-use resume tokens), verify
   each part and the whole-file SHA-256, and only then commit the local file.
5. Each lane is FIFO with rank/ETA; waiting clients poll, auto-start, or cancel.
   Expiry is 1/3/7 days; cleanup runs at startup and every 30 minutes.

## Development

Build from source with Go 1.25 or newer (`go.mod` selects the Go 1.25 toolchain).
The Docker build stage uses `golang:1.25-alpine`.

```bash
go test ./...
go test -race ./...
go vet ./...
python -B tests/rc5_release.py
python -B tests/rc5_crypto.py
python -B tests/rc5_upload.py
python -B tests/rc5_download.py
docker build -t transfer:lan-test .
python -B tests/rc5_lan_https.py transfer:lan-test
```

`tests/rc5_release.py` checks static packaging/documentation, local binary health
and version, runtime configuration, old-volume refusal, encrypted traffic,
restart persistence, disabled admin with `ADMIN_TOKEN=""`, and bounded admin
listing; with Docker available it also validates Compose config, Linux image build,
container limits and persistence using disposable loopback resources. No release
is published or deployed by these checks.

Build the Windows GUI with `build.bat`; create the installer zip with `package.bat`.
Older rc.4 browser tests remain in `tests/` as historical checks.

```text
internal/        config control gui httpx portcfg queue status storage dashboard
web/             UI, fonts, bg.mp3, QR library, rc5 Worker/resume/download code
packaging/       Windows install.bat, uninstall.bat, start.bat
tests/           Go + Python rc.5/Playwright and release checks
docs/            README screenshots, specs, benchmark notes
main.go          server entry point
main_windows.go  Windows dashboard
version.go        build version (default 2.0.0)
Dockerfile       multi-stage pinned BusyBox image
docker-compose.yml
```

## Credits and licenses

- Application: **MIT** — see [LICENSE](LICENSE).
- Fonts: Press Start 2P and VT323, SIL Open Font License — see [web/fonts/LICENSE.txt](web/fonts/LICENSE.txt).
- QR code: Kazuhiko Arase, MIT — see the header of `web/qrcode.min.js`.
- SHA-256: js-sha256 0.11.1, MIT — see `web/vendor/LICENSE.sha256`; pinned digest checked by tests.
- Music: `web/bg.mp3` (4.2 MB) is the author's own music. It is included for use with TRANSFER.EXE only; redistribution or reuse outside this project requires permission.
