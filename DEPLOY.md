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

## 2. Deploy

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

## 3. Firewall (Ubuntu)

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

## 4. WSL2 / Windows LAN access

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

## 5. Reverse proxy (nginx)

Chunk uploads are 4 MB, so the body limit only needs to be a little larger.
The important parts are `client_max_body_size` and long read timeouts for
large downloads.

```nginx
server {
    listen 443 ssl http2;
    server_name files.example.com;

    client_max_body_size 8m;          # one 4 MB chunk + headers
    client_body_timeout 60s;
    send_timeout 3600s;               # multi-GB downloads
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;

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

## 6. Update

```bash
cd transfer
git pull
docker compose build && docker compose up -d
# or, for the published image:
docker compose -f docker-compose.homelab.yml pull
docker compose -f docker-compose.homelab.yml up -d
```

## 7. Backup

Data lives in the `transfer_data` Docker volume. The app image has no shell, so
use a small helper container:

```bash
docker run --rm -v transfer_data:/data -v "$(pwd)":/backup busybox \
  tar czf /backup/transfer-backup.tar.gz -C /data .
```

Restore by extracting into the volume:

```bash
docker run --rm -v transfer_data:/data -v "$(pwd)":/backup busybox \
  tar xzf /backup/transfer-backup.tar.gz -C /data
```

## 8. Notes

- Runs as non-root UID 65532; no shell or package manager in the image.
- Healthcheck: `GET /api/healthz` via `/transfer -healthcheck`.
- `restart: unless-stopped`.
- `ADMIN_TOKEN` enables `DELETE /api/uploads/{id}` and
  `GET /api/admin/uploads`.
- Exactly one app instance per data volume. SQLite WAL is not multi-writer.
