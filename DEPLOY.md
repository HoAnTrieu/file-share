# DEPLOY.md - Docker on Ubuntu Server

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

## 2. CasaOS on Ubuntu (recommended: pinned image)

This repository's Dockerfile already builds a Linux `amd64`/`arm64` image;
the container listens on port 18080 and persists SQLite and uploaded parts
under `/data`. Check the Ubuntu host architecture with `uname -m` (`x86_64`
is `amd64`, `aarch64` is `arm64`). Run **one** container per data directory.

1. Pull `hoantrieu/file-transfer-exe:2.0.0-rc.1` on an **amd64/x86_64** CasaOS
   host after publication, or build from reviewed source on your Ubuntu host.
   Do not pull that tag on arm64 until a multi-architecture image is published.
   The existing v1.0.0 Windows release is
   not this uncommitted build. **The current changes are uncommitted; cloning
   the public repository will not include them.** Transfer the reviewed source
   to the CasaOS host or publish a new image first. For a local build (no
   registry login):

   ```bash
   cd /path/to/file-share
   docker build -t transfer-exe:casaos-local .
   ```
2. In CasaOS choose **App Store → Custom Install → Import Compose** (wording
   may vary by CasaOS version). Paste `docker-compose.casaos.yml`, replace
   `hoantrieu/file-transfer-exe:2.0.0-rc.1` with `transfer-exe:casaos-local`
   if you built locally instead. Use CasaOS's
   configured `/DATA/AppData` location; if
   your disks use a different path, edit the bind mount accordingly.
   A local build must be performed **on the CasaOS host's Docker daemon**;
   images built in WSL on your PC are not automatically available to CasaOS.
3. Before starting the app, create a writable data directory on the Ubuntu
   host (run this on the host, not inside the scratch container):

   ```bash
   sudo mkdir -p /DATA/AppData/transfer-exe/data
   sudo chown -R 65532:65532 /DATA/AppData/transfer-exe/data
   ```

4. Install/start in CasaOS, check the container is healthy, then browse to
   `http://<server-lan-ip>:18080/`. On the host:

   ```bash
   docker ps --filter name=transfer
   docker logs --tail 50 transfer
   curl -f http://127.0.0.1:18080/api/healthz
   ```

   For a read-only live CLI dashboard from the Ubuntu host (including over
   SSH), run `docker exec -it transfer /transfer --dashboard`; Ctrl+C closes
   the dashboard without stopping the server. For a single plain snapshot:
   `docker exec transfer /transfer --dashboard-once`. The dashboard socket
   stays inside `/data` and is not reachable through the published HTTP port.

   If port 18080 is occupied, change only the **left** port, e.g.
   `18090:18080`, and use `http://<server-lan-ip>:18090/`. Set `PUBLIC_URL`
   to that URL when share links must be reachable from other devices.

Keep `COMPRESS=off` for initial deployment. `auto` stores gzip-encoded parts;
the published v1.0.0 binary cannot read those parts after rollback. Never
expose port 18080 to the internet directly: uploads can still be held open by
slow clients. For public access, put an HTTPS reverse proxy with upload body
timeouts and size limits in front. Restrict the host port to the proxy (e.g.
`127.0.0.1:18080:18080` for a proxy running on the Ubuntu host), set
`PUBLIC_URL=https://files.example.com`, and only then set `TRUST_PROXY=1`.
If the proxy is itself in a container, use a private Docker network instead
of the host loopback mapping. For LAN-only use, leave `TRUST_PROXY=0` and
do not port-forward through the router. A tunnel/provider may have its own
limits for very large downloads; verify with your provider before exposing it.

### CasaOS data backup and rollback

Stop the app before copying SQLite WAL and part files. For the CasaOS bind
mount shown above, from the Ubuntu host:

```bash
docker stop transfer
sudo tar -C /DATA/AppData/transfer-exe -czf "$HOME/transfer-backup-$(date +%Y%m%d).tar.gz" data
docker start transfer
```

Store backups somewhere other than the same disk. To restore, stop the app,
move the existing `data` directory aside, extract the archive into
`/DATA/AppData/transfer-exe`, re-apply ownership `65532:65532`, and restart.
Back up **before** switching image versions or enabling compression; rolling
back to v1.0.0 with gzip data is not supported.

## 3. Publish to Docker Hub (run on your build computer)

Create a public Docker Hub repository named `file-transfer-exe` under your Docker
Hub account, then sign in with `docker login` (use a scoped access token when
possible; do not put it in a script or `.env`). From a **reviewed copy of this
source tree**, run on a Linux Docker/buildx host:

```bash
docker login
docker build --build-arg VERSION=2.0.0-rc.1 -t hoantrieu/file-transfer-exe:2.0.0-rc.1 .
# inspect the locally built image and smoke-test result; only push when ready:
docker push hoantrieu/file-transfer-exe:2.0.0-rc.1
docker buildx imagetools inspect hoantrieu/file-transfer-exe:2.0.0-rc.1
```

The repository's `release.sh` is a separate generic publisher targeting
`yourname/transfer-exe` and both a version and `latest`; **do not use it for
the pinned `file-transfer-exe:2.0.0-rc.1` tag above.** The commands above
publish `linux/amd64` only and leave `latest` untouched. On Windows with
Docker Desktop/WSL, run the commands in WSL after enabling a working buildx
builder; multi-architecture builds may need QEMU/binfmt or a compatible
builder. For one architecture, set `PLATFORMS=linux/amd64` (or
`linux/arm64`). Use the pinned version tag in CasaOS, **not** `latest`, so
updates are deliberate; change the tag and recreate the container after a
backup. Publishing also makes the bundled web assets available in the public
image; inspect licensing before distribution.

Alternatively, publish to GHCR as `ghcr.io/<owner>/transfer-exe:<version>`
using `docker buildx build --platform linux/amd64,linux/arm64 --tag ... --push .`
after authenticating with a package-scoped GitHub token. Make the package
public (or configure CasaOS pull credentials). Docker Hub is the path
supported by the supplied `release.sh`.

## 4. Deploy without CasaOS

Preferred: the published image.

```bash
export DOCKERHUB_USER=yourname
docker compose -f docker-compose.homelab.yml up -d
```

Or build locally:

```bash
git clone <repo> transfer && cd transfer
docker compose up -d
```

The homelab compose file runs non-root UID 65532, read-only root filesystem,
`no-new-privileges`, a 256 MB memory limit, the binary healthcheck, and
`restart: unless-stopped`. Set `PUBLIC_URL` so share links use the address
clients actually use.

Open `http://<server-ip>:18080`. Uploaders choose a 1, 3 or 7 day expiry.
Set `PUBLIC_URL=https://files.example.com` in the compose environment when
running behind a proxy so share links are right.

Both queue lanes default to one active transfer. Set `MAX_UPLOADS` and
`MAX_DOWNLOADS` to `1`-`4` in the compose environment if the server has
capacity for more.

The image is `FROM scratch` and runs as UID `65532` (no shell, no package
manager). The container healthcheck executes `/transfer -healthcheck`, not
`curl`/`wget`.

Cleanup runs at container startup and every 30 minutes: expired transfers,
incomplete uploads idle for 24 hours, orphan files, and old temp files. An
upload is rejected with HTTP 507 if free space is below file size + 200 MB.

### Bind mounts

A named volume gets the correct ownership automatically. If you bind-mount a
host directory instead, make it writable by UID 65532:

```bash
sudo mkdir -p /srv/transfer/data
sudo chown -R 65532:65532 /srv/transfer/data
```

## 5. Firewall (Ubuntu)

```bash
sudo ufw allow 18080/tcp
sudo ufw reload
sudo ufw status
```

Only expose the port directly on a trusted LAN. For the public internet put a
TLS proxy in front and close 18080:

```bash
sudo ufw delete allow 18080/tcp
sudo ufw allow 443/tcp
```

## 6. WSL2 / Windows LAN access

WSL2 is behind NAT. Docker's `-p 18080:18080` publishes the port inside WSL,
and Windows localhost forwarding makes `http://127.0.0.1:18080` work, but LAN
devices still cannot reach the WSL IP. Add a Windows portproxy to the current
WSL IP and a private-network firewall rule, or enable
`networkingMode=mirrored` in `.wslconfig` and restart WSL.

Tested portproxy steps (elevated PowerShell). Example uses Windows LAN IP
`<windows-lan-ip>` and host port `18090`:

```powershell
# remove old/stale rules, especially old 8080 targets
netsh interface portproxy show all
netsh interface portproxy delete v4tov4 listenaddress=0.0.0.0 listenport=8080

# current WSL IP (run: wsl hostname -I) - changes after a WSL restart
netsh interface portproxy add v4tov4 listenaddress=0.0.0.0 listenport=18090 connectaddress=<WSL_IP> connectport=18090

# private network only
netsh advfirewall firewall add rule name="TRANSFER.EXE 18090" dir=in action=allow protocol=TCP localport=18090 profile=private
```

Start the container with `PORT=18090` and set the share-link base URL
to the Windows LAN address, not localhost:

```bash
export DOCKERHUB_USER=yourname PORT=18090 PUBLIC_URL=http://<windows-lan-ip>:18090
docker compose -f docker-compose.homelab.yml up -d
```

If Windows classifies the Ethernet adapter as Public, either set it to Private
(`Set-NetConnectionProfile -InterfaceAlias Ethernet -NetworkCategory Private`)
or use a LAN-scoped rule. Re-run the portproxy after WSL restarts because the
WSL IP changes.

Verify through the Windows LAN IP, not localhost:

```powershell
curl http://<windows-lan-ip>:18090/api/healthz
# {"status":"ok","version":"..."}
```

The download page returned in a share URL must use the same address, which is
why `PUBLIC_URL` is set to the LAN address above.

## 7. Reverse proxy (nginx)

Chunk uploads are 4 MB, so the body limit only needs to be a little larger.
The important parts are `client_max_body_size` and long read timeouts for
large downloads.

```nginx
server {
    listen 443 ssl http2;
    server_name files.example.com;

    client_max_body_size 8m;          # one 4 MB chunk + headers
    client_body_timeout 60s;
    proxy_send_timeout 300s;          # slow upstream uploads must not hold a part lock indefinitely
    send_timeout 3600s;               # multi-GB downloads
    proxy_read_timeout 3600s;

    location / {
        proxy_pass http://127.0.0.1:18080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-Host $host;
        # Real client IP for rate limiting. Enable TRUST_PROXY=1 in compose.
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_request_buffering off;
        proxy_buffering off;
    }
}
```

The app itself now sets a 5-minute absolute deadline on each part-upload
request body. Upload clients on extremely slow connections may need to retry;
keep a reverse proxy for additional protection. `ADMIN_TOKEN` is recommended
for admin operations; cross-origin DELETE is disallowed by the app. This is
defense in depth, not authentication: clients without an `Origin` header that
know an upload ID can still issue DELETE while `ADMIN_TOKEN` is empty.

Then set `TRUST_PROXY=1` for the container. Leave it `0` when the port is
exposed directly, otherwise clients can spoof `X-Forwarded-For`.

Caddy equivalent: `reverse_proxy 127.0.0.1:18080` already forwards
`X-Forwarded-For`; add `request_body { max_size 8MB }` if you want a hard cap.

Cloudflare Tunnel:

```bash
cloudflared tunnel --url http://localhost:18080
```

Keep chunks at 4 MB - well under Cloudflare's free-plan 100 MB request-body
limit. Keep the 3600 s proxy read/send timeouts for multi-GB downloads; the
waiting queue itself uses 2.5 s polling and does not need websockets.

## 8. Update

```bash
cd transfer
git pull
docker compose build && docker compose up -d
# or, for the published image:
docker compose -f docker-compose.homelab.yml pull
docker compose -f docker-compose.homelab.yml up -d
```

## 9. Backup (Docker named volume)

For `docker-compose.homelab.yml` or `docker-compose.yml`, data lives in the
Compose project's `transfer_data` volume (usually `<project>_transfer_data`);
find its exact name with `docker volume ls`. **Stop** the container first so
SQLite WAL and blobs are consistent. The app image has no shell, so use a
helper container, replacing `VOLUME_NAME` with the actual volume name:

```bash
docker stop transfer
docker run --rm -v VOLUME_NAME:/data:ro -v "$(pwd)":/backup busybox \
  tar czf /backup/transfer-backup.tar.gz -C /data .
docker start transfer
```

Restore by extracting into the volume:

```bash
docker stop transfer
docker run --rm -v VOLUME_NAME:/data -v "$(pwd)":/backup busybox \
  tar xzf /backup/transfer-backup.tar.gz -C /data
docker start transfer
```

## 10. Notes

- Runs as non-root UID 65532; no shell or package manager in the image.
- Healthcheck: `GET /api/healthz` via `/transfer -healthcheck`.
- `restart: unless-stopped`.
- `ADMIN_TOKEN` enables `DELETE /api/uploads/{id}` and
  `GET /api/admin/uploads`.
- Exactly one app instance per data volume. SQLite WAL is not multi-writer.
