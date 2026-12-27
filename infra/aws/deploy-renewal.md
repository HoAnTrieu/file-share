# Runtime setup and certificate renewal

Run commands through the approved SSM session as root. Do not enable inbound
security-group rules until the closed-ingress checks below pass. Keep the
retained data volume mounted at `/srv/transfer-data`.

## Install and start

1. Install the Docker Compose plugin (tested v5.8.1) and systemd; create `/opt/transfer/infra/aws` and
   place the reviewed release files there. Create `/etc/transfer-aws.env`
   owned by root mode `0600`, containing exactly an operator-supplied immutable
   release reference, for example `APP_IMAGE=registry/repository@sha256:<64 hex>`.
   Do not deploy with a tag or commit a deployment env file.
2. Install `transfer-aws.service` under `/etc/systemd/system/`. Provision the
   issued hostname certificate and key at `/srv/transfer-data/tls/caddy/` as
   root-owned mode `0600`; the app has no certificate mount. Its data directory
   must be owned by `65532:65532` and mode `0700`.
3. Verify the exact data mount (`mountpoint -q /srv/transfer-data`), file
   ownership/modes, image digest, and rendered Compose configuration. Then run
   `systemctl daemon-reload`, `systemctl enable --now transfer-aws.service`.
   Check `docker compose -f /opt/transfer/infra/aws/docker-compose.aws.yml ps`,
   local app health on loopback, and `caddy validate --config
   /opt/transfer/infra/aws/Caddyfile --adapter caddyfile` inside the Caddy
   image. Verify local HTTPS hostname/certificate and redirect before ingress.
   Caddy intentionally returns 404 for `/api/admin/*`; no compression middleware
   is enabled, preserving ciphertext and byte-range response behavior.
4. Only after these checks, allow inbound TCP 80/443; never open 18080 or SSH.
   Verify public redirect, TLS and a small E2EE round trip. Keep SSM as the
   management path.

The unit runs Compose in the foreground and restarts the whole project after
10 seconds if its process exits. The mount UUID and data/key ownership checks
run before every systemd start; do not add a Docker restart policy.

## Manual DNS-01 renewal

Renew manually before certificate expiry (currently documented as
2027-03-27). Do not store a DNS API token. Request a new DNS-01 challenge using
an approved ACME client in a controlled environment; publish the exact TXT
record in Cloudflare, wait for propagation, and complete issuance. Do not
remove a challenge before issuance succeeds. Validate hostname and validity,
then atomically install the full chain and private key as root:root mode 0600
at the paths above (write temporary sibling files, fsync, rename). Keep the
previous valid pair until replacement is verified. The file bind mounts
keep old inodes after rename, so schedule a quiet window, check the queues
and run `systemctl restart transfer-aws` to recreate the containers. Verify
local HTTPS and certificate dates. Never copy private key material into the app,
repository, logs, or command output.
