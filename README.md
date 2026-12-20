# TRANSFER.EXE

<p align="center"><strong>One file. One link. No account.</strong></p>

A Matrix-pixel file transfer server with resumable uploads, a two-lane queue, and a lightweight Docker image.

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-39ff14?style=flat-square" alt="MIT license" /></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.24-00ADD8?style=flat-square&amp;logo=go&amp;logoColor=white" alt="Go 1.24" /></a>
  <a href="docker-compose.yml"><img src="https://img.shields.io/badge/docker-compose-2496ED?style=flat-square&amp;logo=docker&amp;logoColor=white" alt="Docker Compose" /></a>
  <a href="https://github.com/HoAnTrieu/file-share/releases/tag/v2.0.0-rc.1"><img src="https://img.shields.io/badge/release-v2.0.0--rc.1-39ff14?style=flat-square" alt="v2.0.0-rc.1 prerelease" /></a>
</p>

[Get started](#quick-start) · [See the interface](#screenshots) · [Configure](#configuration) · [Deploy to CasaOS](DEPLOY.md)

<p align="center">
<img src="docs/screenshots/web-home-desktop.webp" width="700" alt="TRANSFER.EXE web upload page in the green Matrix theme" />
</p>

## Features

- **One file per link** — up to 10 GB, no sign-up, unguessable URL.
- **1 / 3 / 7 day expiry** — chosen per transfer and enforced by the server.
- **Resumable uploads** — 4 MB chunks, 3 in flight, retry and resume by part.
- **Two FIFO lanes** — 1 upload + 1 download by default; waiting clients see rank and ETA.
- **Matrix pixel theme** — near-black UI, accent presets, custom color, music.
- **Automatic cleanup** — startup and every 30 minutes; expired, stale and orphan files.
- **Low RAM** — streams to disk; never buffers a whole transfer.
- **Docker or Windows** — non-root BusyBox image with a read-only CLI dashboard, plus a 360×400 Windows dashboard with install scripts.

### A real transfer, not a speed promise

In a screenshot of an in-progress 6.9 GB transfer, the interface showed **35.8 MB/s** at **2.3 GB transferred**. That's one momentary reading, not a completed or independently verified benchmark: throughput depends on the network path, storage, client, server, and tunnel. See [How it works](#how-it-works) for the streaming and resume behavior.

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

Open **http://localhost:8080**. The rc.4.0 development build uses a fresh `transfer_rc4_data` volume. Do not reuse pre-rc.4 data directories; previous links and unfinished transfers are not migrated.
Copy `.env.example` to `.env` to change `PORT`, `PUBLIC_URL`, or lane capacity.
For the published **Linux/amd64** prerelease image and CasaOS instructions, see [`docker-compose.casaos.yml`](docker-compose.casaos.yml) and [`DEPLOY.md`](DEPLOY.md). Other architectures can build from source until a multi-arch image is published.

### Windows

Download `TRANSFER-EXE-<version>-win64.zip` from [Releases](https://github.com/HoAnTrieu/file-share/releases). The v2.0.0-rc.1 archive is a prerelease; back up your data before upgrading, especially if you have tested `COMPRESS=auto`.

- `install.bat` — administrator install to `%ProgramFiles%\TransferExe`, data in `%ProgramData%\TransferExe\data`, firewall rule, shortcuts.
- `start.bat` — portable mode; data stays in `.\data` next to the exe.

The exe is a GUI app (no console). Default port: **8080**.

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
docker exec -it transfer /bin/sh                     # CasaOS Terminal; trusted admins only
docker exec transfer status                          # shortcut for --dashboard-once
docker exec -it transfer dashboard                   # shortcut for --dashboard
docker exec -it transfer /transfer --dashboard       # live; Ctrl+C closes the view only
docker exec transfer /transfer --dashboard-once       # one plain snapshot for scripts
```

Use the same `--data` directory as the running container if you changed the
default. `docker logs transfer` remains the place for full server logs.

`COMPRESS` shows the current mode and cumulative parts committed since startup, not current disk usage. Saved bytes may be negative. `BYTES` counters include
retries and count HTTP bodies before any proxy processing. Queue time sums
the waits of promoted tickets. Write time covers upload file writes, and
verification time includes reading and hashing completed parts. Heap is Go
heap allocation; container usage also includes other memory and file cache.
An interruption after the server finishes writing may only appear as a retry.

### Download recovery (rc.3)

On HTTPS or localhost, browsers with a save picker can retry up to five times
while the tab stays open. Select the destination before entering the queue.
The page resumes from the last successful write, validates the file ETag
and byte range, and checks available part hashes before committing the file.
Browsers without the picker or Web Crypto (including plain HTTP on LAN)
use their native downloader. Reloading closes the page session.
Progressing browser retries use single-use continuation tokens, so they
share the original download count. Tokens expire after 15 minutes, server
restart, or eviction from the 1,024-entry cache. A fresh full GET counts again.

Direct GETs remain supported. API clients that reserve a slot with
`POST /api/downloads/{id}/queue` or receive `202` should poll
`GET /api/queue/{ticketId}` until active and use
`GET /api/downloads/{id}?ticket={ticketId}`. Each response releases its slot.
Resume requests may need to queue again. Treat ticket URLs as private.

| Variable | Default | Meaning |
|---|---|---|
| `PORT` | `8080` | Docker Compose host port; maps to container port `18080`. |
| `PUBLIC_URL` | empty | Base URL used in share links. Empty uses the browser's address. |
| `MAX_UPLOADS` | `1` | Upload lane capacity, 1–4. |
| `MAX_DOWNLOADS` | `1` | Download lane capacity, 1–4. |
| `COMPRESS` | `auto` | Browser gzip for any MIME type. `auto` retains only smaller parts, `off` requires raw, `force` requires gzip even when larger. |
| `ADMIN_TOKEN` | empty | Bearer token for admin listing and upload deletion. Set a strong secret before public exposure; an empty value leaves these operations unprotected. |
| `TRUST_PROXY` | `0` | Set `1` behind a reverse proxy to trust `X-Forwarded-For` / `X-Real-IP`. |
| `DATA_DIR` | `/data` | Container data directory. |
| `LISTEN` / `--listen` | `0.0.0.0:18080` | Source server listen address. |
| `--port` | `18080` source / `8080` exe | Listen port shortcut. |

> [!IMPORTANT]
> Each upload keeps the compression policy chosen at creation, even after a restart. An unavailable or failing browser compressor falls back to raw in `auto` and stops the upload in `force`. See [DEPLOY.md](DEPLOY.md) for fresh storage, backups and public access.

## LAN, firewall and proxies

- Windows: allow the chosen TCP port on the **Private** profile. If Windows marks the network **Public**, switch it to Private or add a deliberate Public rule.
- Linux: `sudo ufw allow 8080/tcp`; expose it only on a trusted LAN.
- WSL2: use a Windows portproxy plus a Private firewall rule, or `networkingMode=mirrored`. See [DEPLOY.md](DEPLOY.md).

Behind nginx, keep the body limit just above one chunk and long download timeouts:

```nginx
client_max_body_size 8m;
proxy_read_timeout 3600s;
proxy_send_timeout 3600s;
proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
proxy_set_header X-Real-IP $remote_addr;
```

Only set `TRUST_PROXY=1` when direct access to the origin is blocked and the trusted proxy supplies forwarding headers; otherwise clients can spoof their IP. Set `PUBLIC_URL` to your public HTTPS hostname, not `127.0.0.1`. Check your proxy or tunnel provider's current body-size and transfer policies before relying on multi-GB transfers. See [DEPLOY.md](DEPLOY.md) for a reverse-proxy example.

## How it works

1. The browser independently tries gzip on each 4 MiB part in `auto`, including media. The server verifies the original bytes and stores each part in the submitted encoding. Standard downloads and ranges return original bytes. Only an all-gzip full GET with both `Accept-Encoding: gzip` and `X-Transfer-Accept-Compressed: gzip` can return stored gzip members.
2. Upload status returns received parts, so a retry or refresh resumes where it stopped.
3. Completed transfers stream out with `Range` support; a full body frees the download slot immediately, an interrupted one keeps a 30 s resume grace.
4. Each lane is FIFO with rank/ETA; waiting clients poll, auto-start, or cancel their ticket.
5. Expiry is 1/3/7 days; cleanup runs at startup and every 30 minutes.

## Development

```bash
go test ./...
go test -race ./...
go vet ./...
```

Build the Windows GUI with `build.bat`; create the installer zip with `package.bat`. Browser checks: `python tests/expiry_matrix.py`, `python tests/send_file_e2e.py`, and the queue scripts in `tests/` with `BASE=...`.

```text
internal/        config control gui httpx portcfg queue status storage
web/             UI, fonts, bg.mp3, QR library
packaging/       Windows install.bat, uninstall.bat, start.bat
tests/           Go + Playwright tests
docs/            README screenshots
main.go          server entry point
main_windows.go  Windows dashboard
Dockerfile       multi-stage BusyBox image
docker-compose.yml
```

## Credits and licenses

- Application: **MIT** — see [LICENSE](LICENSE).
- Fonts: Press Start 2P and VT323, SIL Open Font License — see [web/fonts/LICENSE.txt](web/fonts/LICENSE.txt).
- QR code: Kazuhiko Arase, MIT — see the header of `web/qrcode.min.js`.
- Music: `web/bg.mp3` (4.2 MB) is the author's own music. It is included for use with TRANSFER.EXE only; redistribution or reuse outside this project requires permission.
