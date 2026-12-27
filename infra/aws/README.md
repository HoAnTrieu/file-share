# TRANSFER.EXE AWS benchmark

The benchmark uses an isolated `transfer-short-time-bench` CloudFormation stack
in `ap-southeast-1`. It is separate from the CasaOS deployment and uses a pinned
Amazon Linux 2023 x86_64 AMI, `ami-05266976ec8b353b8`, for the initial host.
Check availability, eligibility and operating system support before reusing that
AMI later.

## Infrastructure

- Use `bench.yaml` to preview changes in CloudFormation. The initial change set
  is `initial-bench-host` with `CAPABILITY_IAM`. Check its resource changes
  before execution; do not replace an existing stack from another project.
- The bootstrap security group has no inbound rules. Administer the instance
  through Systems Manager. Retrieve the instance, Elastic IP and data volume
  from stack outputs instead of hardcoding them.
- The 12 GiB root disk and 38 GiB data disk are encrypted. Before mounting or
  installing the app, identify the data disk by the stack volume ID and verify
  its filesystem signature. Never format a device already carrying data.
  Run `sh mount-data.sh <DataVolumeId>` via Systems Manager; add `--initialize`
  only for a newly provisioned blank disk. It mounts by UUID at
  `/srv/transfer-data` and prepares `/srv/transfer-data/data` for the container.
  Require that mount before starting the container. The volume is retained on
  normal stack deletion or replacement.
- Standard CPU credits avoid surplus-credit charges on this test instance.
  Record CPU credit availability so throttling isn't mistaken for a network
  bottleneck.

## Application and DNS handoff

1. Verify Systems Manager and Docker on the host. Install Docker from the
   Amazon Linux repositories if absent; enable the Docker service. Do not add
   unrelated users to the Docker group.
2. Pin the selected `short-time` image by digest. Run the container non-root
   with the attached `/data` mount, and bind its HTTP port 18080 to loopback
   for the local reverse proxy. Keep the benchmark release separate from
   CasaOS. Record the image digest and runtime settings when deployment occurs.
3. Add `transfer-aws.mrhattheit.org` as a DNS-only A record pointing to
   the stack's `PublicIPv4`. Never change the existing CasaOS record.
   Set up Caddy and a trusted certificate before the first external test.
   For tester-only ingress use their source CIDRs and DNS-based validation.
   Do not publish SSH, the application port, or management endpoints.
4. Verify HTTPS health, a small browser upload/download and matching digest.
   Record the direct HTTPS route and do not mix it with CasaOS via Tunnel.
5. To roll back, restore the previous verified image and configuration; if a
   release changed the database schema, verify compatibility before reusing the
   disk and use a consistent backup if rollback requires one.
6. At the end, record the approved decision on the data volume and snapshots.
   Removing a stack does not remove a retained data volume. An idle Elastic IP
  or retained disk can still create charges.

## First hourly release: operational boundaries

Verified 2026-12-27 17:19 UTC (2026-12-28 00:19 UTC+7):

- URL `https://transfer-aws.mrhattheit.org/`, direct IPv4 `13.251.245.50`.
  Source `f01acf2` on `short-time`, tag `hoantrieu/file-transfer-exe:2.0.0-short-time.1`.
  The deployed `/etc/transfer-aws.env` image reference is:

  ```text
  APP_IMAGE=hoantrieu/file-transfer-exe@sha256:c1084508b87d09a4d1b3f20c744f33296df29eb85b30a4f7fb921b91bb861164
  ```

- `linux/amd64`, Compose v5.8.1, app UID/GID 65532, only `/data`
  mounted from the data disk. `transfer-aws` active and enabled, app healthy.
  One active upload and one active download slot. Fixed 4 MiB chunks;
  the client checks the exact 6 GiB file limit, the server caps creation at
  1536 parts and validates encrypted records, not the unseen plaintext size.
  Select 1/3/5/6/9/12/24/48 hours, default 5, starting at completion.
- `python3 stage-smoke.py` on EC2 passed with ingress closed. Change set
  `public-web-f01acf2` added only TCP 80/443; `UPDATE_COMPLETE` with
  unchanged host, IP and disk. External HTTP 301, HTTPS certificate verified,
  health, policy and queue HTTP 200, admin path 404. From a client,
  `python -B tests/aws_browser_smoke.py --aws` verified fragment removal,
  5-hour expiry and E2EE SHA-256 match on a 128 KiB random file:
  `bd638fac8e14e4e6cb2cb1dce6241ea3e6ab14432ff495f4f6bb50631e604a06`.
  This opt-in check creates a temporary link; it is not a benchmark.
- Manual DNS-01 renewal is required before **2027-03-27 15:14:30 UTC**.
  Plan renewal in February. The running host, public IPv4, EBS and outbound
  traffic can consume credits even without further deployment changes.

- The preflight found an empty application directory on the retained disk.
  There was no previous AWS application image or database. The first startup
  creates `rc5-e2ee-v2`. **Do not roll back to rc.5.3 or mount the CasaOS
  directory here.** The migration preserves v1 timestamps but the old binary
  cannot read v2. On failure close web ingress (`PublicWeb=false`), stop
  `transfer-aws`, retain EBS and repair forward. Future rollbacks require a
  verified v2-compatible image and a consistent backup before schema changes.
- The entire dedicated EC2 host is trusted, including local processes:
  only the operator via Systems Manager and the two reviewed services may
  run here. Caddy replaces incoming forwarded addresses and is the only
  public listener. Loopback is not authentication: a local process could
  forge forwarding headers. Do not add untrusted users or workloads; change
  the proxy trust boundary first if this host becomes multi-tenant.
- `PublicWeb` defaults to `false`; setting it to `true` adds only the
  two public TCP rules on the dedicated instance. See [deployment and
  renewal](deploy-renewal.md) and [benchmark handoff](../../docs/benchmarks/aws-short-time-agent.md).
