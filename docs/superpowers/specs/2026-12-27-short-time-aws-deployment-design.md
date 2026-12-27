# AWS short-time deployment design

## Intent

Bring the isolated Singapore AWS benchmark online at `transfer-aws.mrhattheit.org` for a comparable and safe TRANSFER.EXE short-time release. CasaOS running rc.5.3 remains the untouched control.

## Goals

- The AWS server is authoritative for a maximum logical file size of **6 GiB** and expiry options of **1, 3, 5, 6, 9, 12, 24, and 48 hours**, defaulting to **5 hours**.
- A published link's expiry starts when upload finalization succeeds. Persisted `expires_at` is authoritative, so deployments or later default changes do not extend old links.
- The browser discovers the server's upload and expiry policy rather than making an incompatible request based on baked-in assumptions.
- Serve the short-time app on the direct DNS-only hostname over trusted HTTPS. Only Caddy is internet-facing; the application stays bound to loopback and management stays on Systems Manager.
- Deploy a pinned image digest, verify HTTPS/E2EE before opening public web ingress, and retain CasaOS and the separately attached data volume.
- Keep build context limited to release source; do not package reports or multi-gigabyte historical benchmark data.

## Non-goals

- Modifying or upgrading the CasaOS rc.5.3 deployment or importing its production data into AWS.
- Migrating existing production links or changing E2EE format.
- Creating a Cloudflare proxy/tunnel, introducing additional AWS network services, or starting benchmarks before policy and public HTTPS checks pass.
- Promising automatic certificate renewal while DNS validation still requires manual Cloudflare TXT edits.

## Constraints

- Branch: `short-time`; preserve and push release commits there, without merging `main`.
- Hostname: `transfer-aws.mrhattheit.org`; A record is DNS-only and must point to stack Elastic IP `13.251.245.50`.
- Infrastructure is CloudFormation stack `transfer-short-time-bench` in `ap-southeast-1`, instance `i-00b99e2e7d5f9b1c7`; app data lives on retained encrypted EBS mounted at `/srv/transfer-data`.
- Preserve E2EE, queue behavior, data and previous release images. Pin the actual deployed image by digest.
- Do not publicly expose SSH, port 18080, or management endpoints. Only enable ports 80/443 when ready to serve.
- The currently issued Let's Encrypt certificate is for the AWS hostname and expires 2027-03-27. Private key must remain private and survive container replacement.
- Benchmark against rc.5.3 using the existing fixtures and SHA-256 evidence; report the direct AWS route separately from CasaOS via Tunnel.

## Approaches

1. **Server-authoritative discovery (chosen):** expose a small same-origin policy endpoint, enforce upload size and expiry options in Go, and have the browser read this policy. Finalization sets expiry in storage. This keeps user-visible limits aligned with server enforcement and allows future policy edits without trusting browser controls.
2. **AWS-only browser constants:** bake the limits into an AWS-specific frontend build while validating only at server boundaries. This risks frontend/server drift and requires a rebuild for every policy change; rejected.
3. **Manually deploy the current image then patch the server later:** exposes the old 10 GiB and multi-day UI and could produce misleading requests; rejected.

## Design

- Add `GET /api/policy` returning `{"maxFileBytes":6442450944,"expiryHours":[1,3,5,6,9,12,24,48],"defaultExpiryHours":5}` for the AWS-configured release. Requests send `expiryHours` instead of the older `expiryDays`. AWS explicitly sets policy; deployments without it retain the existing 10 GiB, 1/3/7-day behavior and UI.
- Constrain upload part count server-side to the configured byte limit using the existing 4 MiB part size (1536 parts at 6 GiB). The browser enforces the exact selected file byte count. Existing E2EE framing and ciphertext part validation are unchanged.
- Keep E2EE v1 transfer records. Add a nullable `expiry_hours` column; leave it NULL for legacy day-policy records and never overload `expiry_days`. Bump the database schema marker and migrate transactionally without changing rows, blob references, or existing expiry timestamps. Only the isolated AWS volume receives this migration; older binaries may reject the new schema, so rollback must use the previous known-good short-time image unless compatibility is proven.
- On AWS creation, store selected `expiry_hours` and set the initial incomplete-upload deadline to `created_at + 24 hours`. Refresh it on upload activity to avoid removing an active transfer. On successful finalization, atomically mark ready and set `expires_at = finalized_at + expiryHours`. Legacy unconfigured day mode keeps current upload-creation expiry behavior. Never recalculate a completed transfer's expiry on restart or policy change.
- Policy specifies `maxFileBytes`; max parts derives from fixed 4 MiB chunks. AWS accepts `expiryHours`; legacy deployments accept `expiryDays`. Download parsing keeps its existing 10 GiB defensive ceiling so historical links remain readable; stored part metadata, status and expiry remain server-authoritative.
- Browser recovery state advances to `v: 2` with `expiryHours`. Existing v1 states must not silently convert a day-based resume into a shorter AWS hour-based transfer. Resume only if the recovered request remains permitted; otherwise present a clear unsupported/expired recovery message and preserve saved recovery data.
- Put `Caddyfile`, runtime compose and bootstrap/renewal notes under `infra/aws`. Caddy reads a persistent cert/key, proxies HTTPS to `127.0.0.1:18080`, and redirects port 80 to HTTPS. Bind the application only to loopback. Keep TLS files outside the application's writable directory and restrict host permissions.
- Verify runtime volume mount, local health, Caddy configuration, certificate hostname/validity, and local HTTPS before creating ingress rules. Then open only 80/443, verify the public certificate and small browser E2EE upload/download, and only after that start benchmark runs.
- For Cloudflare DNS-01, use a narrowly scoped DNS API token only if the operator supplies it via a supported secret channel. Otherwise document a manual renewal runbook and avoid storing credentials in Git, command logs or plain environment files.
- The issued cert and key live root-owned, mode 0600, at `/srv/transfer-data/tls/caddy/fullchain.pem` and `privkey.pem`. Mount only these files read-only into Caddy. A renewal hook atomically replaces them and reloads Caddy. Manual DNS mode requires a new dashboard TXT challenge for each renewal; do not remove an active challenge before issuance is verified.

## Safety and compatibility

- No changes to CasaOS compose, CasaOS database or the old Docker tag. No merge to `main`.
- App storage requires the expected mounted EBS volume before container startup; fail closed if absent.
- Gate container startup with systemd `RequiresMountsFor=/srv/transfer-data` and `ExecStartPre=mountpoint -q /srv/transfer-data`. Compose uses explicit persistent app-data bind mount; only Caddy sees the read-only certificate mount, never the app container.
- Preserve existing link expiry timestamps. Policy/default changes apply only to newly finalized AWS transfers.
- Do not make expiry claim E2EE-protected: it is server metadata and existing server enforcement remains authoritative.
- Keep the data volume when rolling back the container. Check database compatibility before running an older image against newer metadata.

## Validation

- Go tests for policy discovery, rejected oversized requests, each allowed expiry, invalid expiry, 5-hour default, expiry starting at finalization, and expiry preservation for old completed links.
- Browser tests for dynamic policy discovery, exact 6 GiB edge checks, all expiry selections, default 5 hours, and completed-link metadata; existing recovery and E2EE tests continue to pass.
- Run targeted Go tests, `go vet`, JS syntax/browser tests, image build from a clean tracked context, and release smoke checks.
- Stage the runtime with ingress closed; inspect Docker health, volume mount, loopback binding and Caddy config. After ingress is opened, check public TLS, HTTPS redirect, E2EE download round-trip and hash equality.
- Keep AWS-route measurements separate from CasaOS measurements; capture UTC system metrics and actual queue capacities.

## Deferred decision

Automatic Let's Encrypt renewal is not part of the initial public endpoint activation unless a safe, narrowly scoped Cloudflare API token can be provided. Otherwise the operator must use the documented manual DNS-01 renewal before expiry.
