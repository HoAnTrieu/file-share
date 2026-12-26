# DEPLOY.md - Docker on Ubuntu Server (rc.5 release candidate)

**Local build:** `hoantrieu/file-transfer-exe:2.0.0-rc.5.3` (Linux/amd64).
This candidate is unpublished. Build it on the target Docker daemon first.
The 10 GiB CasaOS/Tunnel test is still pending for this version.

## 1. Install Docker

```bash
sudo apt update
sudo apt install -y ca-certificates curl
sudo install -m 0755 -d /etc/apt/keyrings
sudo curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
sudo chmod a+r /etc/apt/keyrings/docker.asc
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu $(. /etc/os-release && echo $VERSION_CODENAME) stable" | sudo tee /etc/apt/sources.list.d/docker.list
sudo apt update
sudo apt install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
sudo usermod -aG docker $USER
# log out and back in
```

## 2. CasaOS on Ubuntu

**Upgrading from rc.5.0 or rc.5.1:** wait for active transfers to finish, stop the
container and back up its data directory. Update only the image tag in the
existing CasaOS app. Keep the rc.5 mount, hostname, ports and environment.
Recreate the container, verify `/api/healthz`, then reload the sender and
receiver pages to pick up the new scripts. Skip the first-install steps below.
For optional LAN access, also follow [Direct LAN HTTPS](#direct-lan-https).

This repository's Dockerfile builds a Linux `amd64`/`arm64` image; the container
listens on port 18080 and persists SQLite and encrypted blobs under `/data`. Check
the host architecture with `uname -m` (`x86_64` is `amd64`, `aarch64` is
`arm64`). Run **one** container per data directory.

### HTTPS and zero-knowledge boundary

- `e2ee-v1` is mandatory and **HTTPS is required** for every non-loopback browser
  connection. Only `localhost`/`127.0.0.1` loopback is a trusted secure context
  for local testing. A plain HTTP request on LAN shows HTTPS instructions and does
  not upload or download; there is no downgrade to the rc.4 plaintext API.
- Terminate TLS with your existing reverse proxy or Cloudflare Tunnel and set
  `PUBLIC_URL` to the public HTTPS origin (for example
  `https://files.example.com`). Do not expose port 18080 directly to the
  internet; bind it to `127.0.0.1` when the proxy/tunnel runs on the host.
- The server, TLS proxy and anyone who obtains a stored blob cannot see plaintext,
  file names, MIME, original size or original SHA-256. They can still observe IP
  addresses, times, ciphertext sizes, part counts, expiry, IDs and download
  activity, and may infer compression from size changes.
- **Key loss:** the browser includes the 32-byte secret in the share link fragment
  (`/d/<id>#v1.<secret>`) and QR code. Upload recovery can temporarily store an
  encrypted copy in IndexedDB. The app keeps it out of server requests, logs and SQLite. **If you
  lose the key and have no copy, the file cannot be recovered or read.** Anyone
  with the complete link can read the file while the server still serves it.
  Expiry does not revoke copies already downloaded. Treat links and QR codes as
  secrets; do not put them in logs, tickets or analytics.
- **Browser support:** use a modern browser with Web Crypto, Web Worker and
  same-origin script support. Streaming downloads larger than 64 MiB require File
  System Access (`showSaveFilePicker`/`createWritable`, Chromium-based browsers);
  files up to 64 MiB can use the bounded Blob fallback. `CompressionStream` is
  optional (`auto` falls back to RAW; `force` reports an error if unavailable).
  The page checks the secure context and required APIs before creating an upload
  or reserving a download.

### Direct LAN HTTPS

This optional Docker listener keeps Web Crypto available without routing LAN
traffic through the public tunnel. Leave `LAN_HTTPS_URL` empty to disable it.
No CA is created in disabled mode. Use a stable private IPv4 address on the
Docker host. The port must be 1024–65535 and distinct from the HTTP port.
Do not include credentials, a path, trailing slash, query or fragment.

1. **Compose shortcut (rc.5.3):** add these lines to the project's `.env`,
   using the private IPv4 of the CasaOS host. Keep existing settings. Omit
   `LAN_PORT` for the default. This override generates the URL and matching
   port binding from these two values.

   ```dotenv
   LAN_IP=192.168.1.61
   LAN_PORT=18443
   ```

   ```bash
   docker compose -f docker-compose.casaos.yml -f docker-compose.lan.yml config
   ```

   Check the resolved ports and data path locally (the output can contain
   secrets). For a new installation with the image already loaded, use the
   same command with `up -d` in place of `config`. On an existing installation,
   use the original project and base file to keep mounts, tokens and tunnel
   settings. Check `docker logs transfer-rc5` for the LAN URL. Continue with
   the binding checks below and step 2. To disable, recreate without the
   override and keep the base `LAN_HTTPS_URL` empty.

   **Manual alternative for the CasaOS UI:** keep the current HTTP mapping, environment
   and `/data` mount. Enable the commented port and set the variable. Replace
   the example IP in **both** places. Example for CasaOS:

   ```yaml
   ports:
     - "18080:18080"
     - "192.168.1.61:18443:18443"
   environment:
     LAN_HTTPS_URL: "https://192.168.1.61:18443"
   ```

   With the other Compose files set `LAN_HTTPS_URL` in `.env` and enable the
   matching mapping. Recreate the container. Verify `docker port transfer-rc5
   18443/tcp` reports only `192.168.1.61:18443`. If CasaOS strips the host IP,
   correct the binding before use. Restrict ingress to your trusted subnet in
   the Docker-aware firewall. Never forward this port through the router,
   proxy or tunnel. NAT can make an external client appear private. The app
   checks the direct IPv4 peer, Host and Origin and ignores proxy IP headers
   on this listener. Invalid settings, a port conflict or damaged CA files
   prevent startup; clear the variable and remove the mapping to restore HTTP.

2. Export **only** the public certificate from a trusted host console:

   ```bash
   docker exec transfer-rc5 sha256sum /data/lan-tls/ca.crt
   docker cp transfer-rc5:/data/lan-tls/ca.crt ./transfer-lan-ca.crt
   ```

   Transfer the file over a trusted channel. Compare the exact file's SHA-256
   with the console result over an independent channel before trusting it.
   Use `sha256sum transfer-lan-ca.crt` on Linux or
   `Get-FileHash .\transfer-lan-ca.crt -Algorithm SHA256` in PowerShell.
   This is the PEM file hash, distinct from a certificate viewer's DER fingerprint.
   Never export `/data/lan-tls/ca.key` to clients. Keep the directory mode 0700,
   key mode 0600, owned by UID 65532. Encrypt backups. A stolen CA key can
   impersonate other sites on devices that trust it.

3. Install the verified `.crt` on each sender and receiver. Prefer a dedicated
   browser profile with its own certificate store. In Firefox, open Settings →
   Privacy & Security → Certificates → View Certificates → Authorities → Import
   and enable website trust. On Windows for Chrome/Edge, open the certificate →
   Install Certificate → Current User → Trusted Root Certification Authorities.
   This affects other applications using that user's trust store. Restart the
   browser and open `https://192.168.1.61:18443`. Stop if a warning appears.
   Check with `curl --cacert transfer-lan-ca.crt https://192.168.1.61:18443/api/healthz`.

4. Upload from the LAN URL to generate LAN links and QR codes. The public origin
   still works independently. The same files and queues are reachable via both
   listeners: a LAN URL does not make a transfer private to the LAN if someone
   has the full link and knows the public origin. Browser recovery is per origin.

The 90-day server certificate renews on a new handshake within seven days of
expiry. Restart or IP change issues a new server certificate from the same CA.
The CA lasts ten years. To retire it, remove the verified root from each trust
store and disable the listener. For rotation, stop the container, move the
entire `lan-tls` directory into protected offline storage and restart with LAN
enabled. Verify the new CA before installing it. Remove trust immediately if
the key may have leaked. Disabling the port alone leaves trust in place.

### Windows EXE self-signed LAN HTTPS

In the Windows rc.5.3 EXE, check the LAN address shown in the log and click
**ENABLE HTTPS** on a trusted private network. **COPY** now copies the HTTPS
URL. **EXPORT CA** opens a temporary folder containing only the public `ca.crt`.
Verify and install this certificate on each client as described below.
Edit HTTP and HTTPS (default 18443) together and click **APPLY** once or press
Enter in either field. Choose distinct ports from 1024 to 65535. Finish any
transfers first. A bind failure keeps the old listeners. While HTTPS is off,
APPLY stores its port for the next enable without starting a listener. Share
the new address after a change; links with the old port need updating.
Replace 18443 in the firewall examples below if you change the HTTPS port.
**DISABLE HTTPS**
keeps the CA for next time. The app remembers the selected address in
`lan-https.url` under the data directory. If the PC's IP changes, click
**ENABLE HTTPS** again after the failed start to detect the new IP.

For a custom address or port, set `LAN_HTTPS_URL` in PowerShell before launch.
An explicit environment value overrides saved settings on each launch;
GUI changes then apply only to that session. This method also works in rc.5.2:

```powershell
$env:LAN_HTTPS_URL = "https://192.168.1.43:18443" # replace with this PC's private IPv4
.\transfer.exe
```

The default EXE data directory is `data` relative to its working directory;
if using `--data`, use that exact directory below. HTTPS and HTTP are separate
listeners. HTTP loopback remains available. The dashboard shows the HTTPS URL
only after startup and tells you where to find `ca.crt`. Invalid configuration
or a busy port prevents HTTPS from being advertised.

On the Windows host, allow TCP 18443 only on the Private profile and local
subnet. Run PowerShell as Administrator only for this explicit rule:

```powershell
New-NetFirewallRule -DisplayName "TRANSFER.EXE LAN HTTPS" -Direction Inbound `
  -Protocol TCP -LocalPort 18443 -Action Allow -Profile Private `
  -RemoteAddress LocalSubnet
```

Export only the public CA and compare the exact file hash over a separate,
trusted channel:

```powershell
Get-FileHash .\data\lan-tls\ca.crt -Algorithm SHA256
Copy-Item .\data\lan-tls\ca.crt .\transfer-lan-ca.crt
Get-FileHash .\transfer-lan-ca.crt -Algorithm SHA256
```

Securely transfer the verified `.crt` to every sender and receiver. Never copy
or share `data\lan-tls\ca.key`. On each client PC, open the verified `.crt`,
choose **Install Certificate → Current User → Trusted Root Certification
Authorities**, then restart the browser. This changes trust for applications
using that user's certificate store. Chrome/Edge then use Web Crypto normally.
Do not bypass certificate warnings for real transfers. The CA is created once
and survives restart. For rotation, stop the EXE, move the entire `lan-tls`
directory to protected offline storage, restart, then verify and install the
new `ca.crt`. Remove the old CA from every client. Clearing `LAN_HTTPS_URL`
and restarting disables the listener but does not remove installed trust.
Windows Firewall and certificate trust are never changed automatically.

### Fresh rc.5 storage (do not reuse rc.4)

rc.5 uses a new dedicated data directory and **refuses an existing older/rc.4
database before modifying it**. Links, unfinished uploads and blobs are **not
migrated**; rc.5 does not open rc.4 volumes for writes, create WAL/blobs in them,
or upgrade them. Keep the rc.4 volume untouched.

1. Build this candidate from the rc.5.3 source on the CasaOS host:

   ```bash
   cd /path/to/file-share
   docker build --build-arg VERSION=2.0.0-rc.5.3 -t hoantrieu/file-transfer-exe:2.0.0-rc.5.3 .
   ```

2. In CasaOS choose **App Store → Custom Install → Import Compose** (wording may
   vary by CasaOS version). Paste `docker-compose.casaos.yml`. Use CasaOS's
   configured `/DATA/AppData` location; if your disks use a different path, edit
   the bind mount accordingly. A local build must be performed **on the CasaOS
   host's Docker daemon**; images built in WSL on your PC are not automatically
   available to CasaOS.

3. Before starting the app, create a **fresh, writable** rc.5 data directory on
   the Ubuntu host (not inside the container, and not the rc.4 directory):

   ```bash
   sudo install -d -o 65532 -g 65532 -m 750 /DATA/AppData/transfer-exe-rc5/data
   ```

4. Install/start in CasaOS with container name `transfer-rc5`. Check the container
   is healthy, then open the **HTTPS** address served by your proxy/tunnel. On the
   host:

   ```bash
   docker ps --filter name=transfer-rc5
   docker logs --tail 50 transfer-rc5
   curl -f http://127.0.0.1:18080/api/healthz
   ```

   The health response reports the exact version, for example
   `{"status":"ok","version":"2.0.0-rc.5.3"}`. Verify it matches the image you
   installed. Loopback HTTP is only for local checks; browser transfers on LAN need
   HTTPS.

   For a read-only live CLI dashboard from the Ubuntu host (including over SSH):

   ```bash
   docker exec -it transfer-rc5 /transfer --dashboard
   ```

   Ctrl+C closes the dashboard without stopping the server. For a single plain
   snapshot: `docker exec transfer-rc5 /transfer --dashboard-once`. The dashboard
   shows `e2ee-v1`, the server-observed wire counters and the fixed compression
   policy; compression ratio is shown only on the sender because the server sees
   ciphertext. The dashboard socket stays inside `/data` and is not reachable
   through the HTTP port.

   If port 18080 is occupied, change only the **left** port, e.g.
   `127.0.0.1:18090:18080`, and point the HTTPS proxy/tunnel at that port. Set
   `PUBLIC_URL` to the exact public HTTPS origin (include any non-default port)
   if the proxy changes `Host`. Open the sender via that HTTPS address: share
   links use the browser origin, even when `PUBLIC_URL` is set. Keep the rc.4
   proxy route and storage separate. For a parallel test on port 18090 check
   `curl -f http://127.0.0.1:18090/api/healthz` and confirm the rc.5 version.

   In CasaOS Terminal (`/bin/sh`), run `status` once or `dashboard` for a live
   view. Restrict Terminal to trusted administrators: the shell can read/write
   `/data`. `COMPRESS=auto` (default) lets the browser keep only smaller gzip
   parts inside the encrypted payload; `off` requires raw; `force` requires
   browser gzip and may expand data. The policy is fixed in the database when an
   upload is created. No Cloudflared protocol change is required, but the browser
   must reach the app over HTTPS. For public access, put an HTTPS reverse proxy
   with upload body timeouts and size limits in front. Restrict the host port to
   the proxy (e.g. `127.0.0.1:18080:18080` for a proxy on the Ubuntu host), set
   `PUBLIC_URL=https://files.example.com`, and only then set `TRUST_PROXY=1`. If
   the proxy is itself in a container, use a private Docker network instead of
   the host loopback mapping. A tunnel/provider may have its own limits for very
   large downloads; verify with your provider before exposing it.

### Administrative API and ADMIN_TOKEN

- **When `ADMIN_TOKEN` is empty (the compose default), admin listing and admin
  deletion are disabled and return HTTP 403.** Setting an empty or forged
  `Authorization: Bearer` header does not enable them. Empty `ADMIN_TOKEN` is the
  safe default; there is no longer an "unprotected admin" mode.
- To enable admin operations, set a strong private `ADMIN_TOKEN` in the container
  environment (do not commit it to compose files or `.env` in version control).
  Send `Authorization: Bearer <token>`; missing/wrong credentials on the admin
  list return 401. Cross-origin API requests are rejected with 403.
- `GET /api/admin/uploads` returns metadata only (no file names, keys, manifests
  or token hashes) and is **bounded and paginated**: `limit` defaults to 100 and
  is capped at 200; `offset` is non-negative; invalid values fall back safely.
- The uploader can delete its own transfer with `X-Write-Token` even when admin
  access is disabled. DELETE on an existing transfer returns 403 without either
  a valid write token or a configured, valid admin bearer. SQLite stores only
  the write token hash. Protect the admin secret in the process environment.

### CasaOS data backup and rollback

Stop the app before copying SQLite WAL and encrypted blob files. For the CasaOS
rc.5 bind mount, from the Ubuntu host:

```bash
docker stop transfer-rc5
sudo tar -C /DATA/AppData/transfer-exe-rc5 -czf "$HOME/transfer-rc5-backup-$(date +%Y%m%d).tar.gz" data
docker start transfer-rc5
```

Store backups somewhere other than the same disk, and protect backup access:
backups contain metadata and ciphertext, but download links/keys are still
needed to read old files and future links are only available while data exists.
To restore rc.5, stop the app, move the existing rc.5 `data` directory aside,
extract the archive into `/DATA/AppData/transfer-exe-rc5`, re-apply ownership
`65532:65532`, and restart.

**Rollback to rc.4:** rc.5 storage is separate and rc.5 never modifies the rc.4
volume. To return to rc.4, stop `transfer-rc5`, start the rc.4 image/container
against its **own separate rc.4 volume** (`/DATA/AppData/transfer-exe-rc4/data`
or `transfer_rc4_data`), and leave the rc.5 volume in place if you may want it
later. Do not mount the rc.5 volume in rc.4 and do not expect rc.4 links to
migrate into rc.5; the rc.4 volume remains unchanged/untouched by rc.5. Back up
both volumes before switching image versions.

## 3. Publish to Docker Hub (run on your build computer)

**Use a new tag for each release.** Publishing is a separate,
deliberate release step after review and production evidence. Create a public
Docker Hub repository named `file-transfer-exe` under your Docker Hub account,
then sign in with `docker login` (use a scoped access token when possible; do not
put it in a script or `.env`). From a **reviewed copy of this source tree**, run
on a Linux Docker/buildx host:

```bash
docker login
: "${NEW_VERSION:?set a new unpublished tag}"
docker build --build-arg VERSION="$NEW_VERSION" -t "hoantrieu/file-transfer-exe:$NEW_VERSION" .
# inspect the locally built image and smoke-test result; only push when ready:
docker push "hoantrieu/file-transfer-exe:$NEW_VERSION"
docker buildx imagetools inspect "hoantrieu/file-transfer-exe:$NEW_VERSION"
```

The repository's `release.sh` is a separate generic publisher targeting
`yourname/transfer-exe` and both a version and `latest`; **do not use it for
the pinned `file-transfer-exe` tag above.** The commands above publish
`linux/amd64` only and leave `latest` untouched. On Windows with Docker
Desktop/WSL, run the commands in WSL after enabling a working buildx builder;
multi-architecture builds may need QEMU/binfmt or a compatible builder. Use the
pinned version tag in CasaOS, **not** `latest`, so updates are deliberate. Check
licensing and security review before distribution.

Alternatively, publish to GHCR as `ghcr.io/<owner>/transfer-exe:<version>` using
`docker buildx build --platform linux/amd64,linux/arm64 --tag ... --push .`
after authenticating with a package-scoped GitHub token. Make the package public
(or configure CasaOS pull credentials). Docker Hub is the path supported by the
supplied `release.sh`.

## 4. Deploy without CasaOS

After publication only:

```bash
export DOCKERHUB_USER=yourname
docker compose -f docker-compose.homelab.yml up -d
```

Or build locally:

```bash
git clone <repo> transfer && cd transfer
docker compose up -d --build
```

The homelab/local compose files use container name `transfer-rc5`, a **fresh
`transfer_rc5_data` volume**, non-root UID/GID `65532:65532`, read-only root
filesystem, `no-new-privileges`, dropped capabilities, a 256 MB memory limit,
256 pids, the binary healthcheck, and `restart: unless-stopped`. Pin the
`2.0.0-rc.5.3` tag; a local build defaults to the same version.

For local loopback testing, `http://localhost:8080` is a trusted secure context.
For other devices use direct LAN HTTPS or an HTTPS reverse proxy or tunnel.
Plain HTTP on LAN only shows instructions; it does not transfer.
Set `PUBLIC_URL=https://files.example.com` in the compose environment when
the proxy changes Host. Share links use the browser's origin.

Both queue lanes default to one active transfer. Set `MAX_UPLOADS` and
`MAX_DOWNLOADS` to `1`-`4` in the compose environment if the server has capacity
for more.

The pinned BusyBox image runs as UID `65532` without a package manager. The
container healthcheck executes `/transfer -healthcheck`, not `curl`/`wget`. The
healthcheck verifies `/api/healthz`; the release check additionally asserts that
the reported version is `2.0.0-rc.5.3`.

Cleanup runs at container startup and every 30 minutes: expired transfers,
incomplete uploads idle for 24 hours, orphan files, and old temp files. Uploads
and writes reserve bounded space and keep `FreeSpaceReserve` (200 MB); an upload
is rejected with HTTP 507 if there is insufficient space, and failed writes never
commit partial blobs.

### Bind mounts

A named volume gets the correct ownership automatically. If you bind-mount a host
directory instead, make it writable by UID 65532:

```bash
sudo mkdir -p /srv/transfer-rc5/data
sudo chown -R 65532:65532 /srv/transfer-rc5/data
```

Never point rc.5 at an rc.4/pre-rc.5 data directory: it is not migrated and is
refused before modifications.

## 5. Firewall (Ubuntu)

```bash
sudo ufw allow 443/tcp
sudo ufw reload
sudo ufw status
```

Only expose the port directly on a trusted LAN when testing. For real browser use
put a TLS proxy or tunnel in front and close 18080:

```bash
sudo ufw delete allow 18080/tcp
sudo ufw allow 443/tcp
```

## 6. WSL2 / Windows LAN access

WSL2 is behind NAT. Docker's `-p 18080:18080` publishes the port inside WSL, and
Windows localhost forwarding makes `http://127.0.0.1:18080` work, but LAN devices
still cannot reach the WSL IP. Add a Windows portproxy to the current WSL IP and
a private-network firewall rule, or enable `networkingMode=mirrored` in
`.wslconfig` and restart WSL. For LAN/remote browser access, prefer a TLS proxy or
Cloudflare Tunnel on the host; plain HTTP on LAN is blocked by rc.5's secure
context requirement (loopback `localhost` remains usable for tests).

## 7. Reverse proxy (nginx) and HTTPS

Terminate TLS in nginx (or Caddy/Cloudflare Tunnel). Encrypted parts are up to
`4 MiB + 64 KiB + 29` bytes, so the body limit only needs to be a little larger.
Keep long timeouts for large ciphertext downloads.

```nginx
server {
    listen 443 ssl http2;
    server_name files.example.com;
    ssl_certificate /etc/letsencrypt/live/files.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/files.example.com/privkey.pem;

    client_max_body_size 8m;          # one ~4.26 MB encrypted part + headers
    client_body_timeout 60s;
    proxy_send_timeout 300s;          # slow upstream uploads must not hold a part lock indefinitely
    send_timeout 3600s;               # multi-GB downloads
    proxy_read_timeout 3600s;

    location / {
        proxy_pass http://127.0.0.1:18080;
        proxy_set_header Host $http_host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-Host $host;
        # Real client IP for rate limiting. Enable TRUST_PROXY=1 in compose.
        # Replace caller-provided forwarding headers at the trusted edge.
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_request_buffering off;
        proxy_buffering off;
    }
}
```

Then set `TRUST_PROXY=1` for the container. Leave it `0` when the port is
exposed directly, otherwise clients can spoof `X-Forwarded-For`.

Caddy equivalent: `reverse_proxy 127.0.0.1:18080` already forwards
`X-Forwarded-For`; add `request_body { max_size 8MB }` if you want a hard cap and
configure TLS for your hostname.

Cloudflare Tunnel (keep your existing setup; no protocol change):

```bash
cloudflared tunnel --url http://localhost:18080
```

Keep parts at 4 MiB - well under Cloudflare's free-plan 100 MB request-body
limit. Keep the 3600 s proxy read/send timeouts for multi-GB downloads; the
waiting queue itself uses 2.5 s polling and does not need websockets.

`ADMIN_TOKEN` is recommended whenever admin APIs are needed and is **disabled
when empty (HTTP 403)**. Cross-origin API requests are rejected by the app.
Requests without an `Origin` header (for example curl/API clients) still need the
correct capability header (`X-Write-Token`, `X-Download-Resume` ticket or admin
Bearer); there is no unauthenticated admin path. This is defense in depth, not a
replacement for TLS and network policy.

## 8. Update

```bash
cd transfer
git pull
docker compose build && docker compose up -d --build
# or, for a published image:
docker compose -f docker-compose.homelab.yml pull
docker compose -f docker-compose.homelab.yml up -d
```

Use a fresh rc.5 volume when moving from rc.4; never point rc.5 at the rc.4
volume. Verify `/api/healthz` reports the exact expected version after updating.

## 9. Backup (Docker named volume)

For `docker-compose.homelab.yml` or `docker-compose.yml`, data lives in the
Compose project's `transfer_rc5_data` volume (usually
`<project>_transfer_rc5_data`); find its exact name with `docker volume ls`.
**Stop** the container first so SQLite WAL and blobs are consistent. Use a
helper container, replacing `VOLUME_NAME` with the actual volume name:

```bash
docker stop transfer-rc5
docker run --rm -v VOLUME_NAME:/data:ro -v "$(pwd)":/backup busybox \
  tar czf /backup/transfer-rc5-backup.tar.gz -C /data .
docker start transfer-rc5
```

Restore by extracting into the volume:

```bash
docker stop transfer-rc5
docker run --rm -v VOLUME_NAME:/data -v "$(pwd)":/backup busybox \
  tar xzf /backup/transfer-rc5-backup.tar.gz -C /data
docker start transfer-rc5
```

Keep rc.5 and rc.4 backups separate. Back up the rc.4 volume before any attempt
to switch; rc.5 never modifies rc.4 storage.

## 10. Notes

- Runs as non-root UID/GID 65532 with pinned BusyBox `/bin/sh` and no package manager.
- Healthcheck: `GET /api/healthz` via `/transfer -healthcheck`; version is
  reported as `2.0.0-rc.5.3` for this candidate.
- `restart: unless-stopped`.
- `ADMIN_TOKEN` empty disables admin APIs with HTTP 403; when set, use
  `Authorization: Bearer <token>`. `GET /api/admin/uploads` is bounded (default
  100, max 200) and metadata-only.
- Exactly one app instance per data volume. SQLite WAL is not multi-writer.
- No migration from rc.4 data, no plaintext fallback, and no production claim
  until large-transfer/security verification is complete.
