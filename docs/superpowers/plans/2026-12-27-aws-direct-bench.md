# AWS direct HTTPS benchmark implementation plan

> Execute in order. Keep setup, application changes and public verification independently reviewable.

**Goal:** Set up a reproducible isolated AWS benchmark; compare direct HTTPS in Singapore with the existing CasaOS benchmark.

**Architecture:** EC2 `t3.small` with Standard CPU credits, encrypted 12 GiB root and 38 GiB data gp3 volumes, Elastic IP, Systems Manager administration, and Caddy for direct HTTPS. `transfer-aws.mrhattheit.org` uses a separate DNS-only record. CloudFormation source: `infra/aws/bench.yaml`.

- [x] Confirm the eligible x86_64 AMI `ami-05266976ec8b353b8`, absence of a same-named stack, and no published A record for the benchmark hostname. Confirm baseline costs from the approved research.
- [x] Validate `infra/aws/bench.yaml` using CloudFormation `ValidateTemplate` and review the CREATE change set for `transfer-short-time-bench` in `ap-southeast-1`. It added only the 15 expected resources. Local cfn-lint and cfn-guard were unavailable; those checks were not run.
- [x] Verify stack `CREATE_COMPLETE`, associated Elastic IP, both EBS volumes encrypted, no inbound rules and Systems Manager online.
- [x] Verified Docker 25.0.18 active. Format only the new data EBS identified by serial, mount persistently by UUID with `infra/aws/mount-data.sh`, and confirm a second run succeeds without initializing again.
- [ ] Configure DNS-only record and certificate. Decide certificate challenge and HTTPS ingress based on the allowed benchmark clients; keep SSH and app port 18080 private.
- [ ] Implement and separately verify the short-time policy on `short-time`: 6 GiB; 1/3/5/6/9/12/24/48 hours, default 5 hours from finalization; retain expiry of existing links. Keep rc.5.3 on CasaOS.
- [ ] Build from a clean tracked checkout or exclude local reports and benchmark fixtures from the build context. Require the data mount before starting the container. Pin the approved image digest, verify public HTTPS health and a small E2EE round trip, then run the comparable dataset and separate limit checks. Record actual queue settings, route, and UTC system metrics. Do not expose a legacy image publicly as the new policy.
- [ ] Document redeploy/rollback and cleanup; retain data disk unless deletion is explicitly approved. Verify remaining Elastic IPs, volumes and snapshots before closing.
