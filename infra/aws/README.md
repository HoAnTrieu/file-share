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
