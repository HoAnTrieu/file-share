# AWS short-time deployment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Safely deploy a direct-HTTPS AWS short-time release, with server-authoritative 6 GiB and hour-based expiry policy, while leaving CasaOS rc.5.3 untouched.

**Architecture:** A configurable Go server publishes `/api/policy`, enforces request and per-transfer limits, and starts completed-link expiry at finalization. Existing unconfigured deployments keep their current day-based policy. The browser consumes runtime policy and Caddy fronts an isolated pinned image using the existing EC2, retained EBS and Systems Manager.

**Tech Stack:** Go 1.25, SQLite, browser JavaScript, Docker/Compose, CloudFormation-managed EC2, Systems Manager, Caddy, Let’s Encrypt DNS-01.

**Spec:** `docs/superpowers/specs/2026-12-27-short-time-aws-deployment-design.md`

## Global Constraints

- AWS policy: maximum **6 GiB**; expiry choices **1, 3, 5, 6, 9, 12, 24, 48 hours**; default **5 hours**.
- 4 MiB chunk size, E2EE v1 and queue behavior stay intact.
- Completed AWS transfer expires at successful finalize time plus selected hours; existing absolute expiry timestamps do not change.
- Incomplete AWS uploads expire after 24 hours without activity.
- Legacy deployment with AWS policy unset preserves **10 GiB**, **1/3/7 days**, and its present UI/API behavior.
- Preserve CasaOS rc.5.3 and its data; no merges to `main`.
- AWS hostname is `transfer-aws.mrhattheit.org`; EC2 app is loopback-only; SSM remains the management path.
- Private keys never enter the app container, source control, logs, or command output.
- Retain the data disk and its contents across application rollback.

## Review Focus

- Conflicting or malformed policy environment values return a safe legacy policy or fail startup, never advertise a limit that the server does not enforce. Test invalid maximum, invalid choices and invalid default.
- Exactly 6 GiB is accepted; one byte over is rejected before an oversized transfer is created. Test both count bound (1536) and final-part size.
- Expiry is finalized once, and incomplete uploads remain cleanable. Test retries/finalize conflicts and clock boundary.
- Browser reload/resume across policy changes never silently turns an older v1 day choice into an hour choice. Test persisted v1 and v2 state.
- Missing data mount, private-key permissions, certificate renewal and unready app never create public ingress. Verify explicit fail-closed deployment gates.

---

### Task 1: Add validated server upload policy

**Files:** Modify `internal/config/config.go`; add focused config tests. Add a policy type/file under `internal/httpx` and focused handler tests.

**Interfaces:** Policy JSON is `{"maxFileBytes":6442450944,"expiryHours":[1,3,5,6,9,12,24,48],"defaultExpiryHours":5}`. Add explicit byte-limit and allowed-hour/default configuration; absent AWS configuration retains existing behavior. `GET /api/policy` returns this struct as JSON.

- [ ] Test `GET /api/policy` for configured AWS policy and legacy default policy.
- [ ] Test invalid/overflowing configuration and ensure defaults are mutually valid.
- [ ] Implement configuration validation and same-origin policy endpoint.
- [ ] Run policy/config tests and existing HTTP route tests.

### Task 2: Enforce exact server-side size and expiry policy

**Files:** Modify `internal/httpx/e2ee.go`, HTTP tests; modify storage transfer model, schema, migration and finalize transaction in `internal/storage/e2ee.go` and `internal/storage/storage.go`; add migration and expiry tests.

**Interfaces:** AWS create body uses `expiryHours`; legacy body uses `expiryDays`. New metadata exposes the appropriate expiry unit and `expiresAt`; expiry options validated against server configuration. Transfer rows add nullable `expiry_hours`; legacy rows remain NULL there.

- [ ] Test every allowed hour value, default selection, invalid values, 1536-part maximum, exact 6 GiB and one byte over.
- [ ] Test migration preserves old rows, blobs and absolute expiry values; verify rollback behavior is documented.
- [ ] Test incomplete upload cleanup at 24 hours and completed expiry from finalize time, including duplicate finalize.
- [ ] Implement transactional schema migration and configured finalization policy; preserve the old unconfigured path.
- [ ] Run `go test -count=1 ./internal/storage ./internal/httpx ./internal/config` and `go vet ./internal/...`.

### Task 3: Make browser consume the server policy safely

**Files:** Modify `web/app.js`, `web/app_download.js` only if a specific existing limit blocks valid AWS links; modify relevant Playwright/browser test files.

**Interfaces:** Home page fetches `/api/policy` before upload controls are enabled. AWS recovery state v2 uses `expiryHours`; v1 recovery state is never silently reinterpreted. The downloader's old 10 GiB defensive ceiling is retained for historical links.

- [ ] Test policy loading, all choices, default 5 hours and exact file byte ceiling.
- [ ] Test invalid/unavailable policy leaves upload disabled with a recoverable diagnostic.
- [ ] Test v1 day-state and v2 hour-state reload/resume behavior.
- [ ] Implement policy-derived labels, selection and create request; preserve legacy day-policy behavior.
- [ ] Run JS syntax checks, targeted browser tests and E2EE upload/download regression.

### Task 4: Define reproducible AWS runtime

**Files:** Create `infra/aws/Caddyfile`, `docker-compose.aws.yml`, systemd unit/drop-in and AWS deployment/renewal instructions. Update `.dockerignore` to exclude `Bench-Rc53/`, `BAOCAO/`, `SERVER-INFO/` from workspace builds.

**Interfaces:** Caddy listens on 80/443, redirects HTTP to HTTPS, and proxies to `127.0.0.1:18080`. Compose binds app only on loopback, uses explicit `/srv/transfer-data/data` and read-only certificate file mounts, `user: 65532:65532`, and pinned image digest. systemd requires `/srv/transfer-data` and has `ExecStartPre=mountpoint -q /srv/transfer-data`.

- [ ] Add configuration tests/checks for loopback binding, mount dependency and private key isolation.
- [ ] Build from a clean tracked source context; verify no reports/fixtures are sent to Docker.
- [ ] Add runtime and renewal files with actual certificate paths and least-privilege ownership.
- [ ] Render/validate Compose and Caddy configuration without opening public ingress.
- [ ] Run targeted static checks and inspect resulting build-context file list/size.

### Task 5: Build and stage the pinned short-time image

**Files:** Update AWS compose and `infra/aws/README.md` with deployed tag/digest and operations evidence; commit source changes on `short-time`.

**Interfaces:** Build image from tracked branch content, assign a new short-time release tag, push to the authorized registry, and deploy by immutable digest. Never overwrite the rc.5.3 tag.

- [ ] Run all Go/browser regression checks and build the linux/amd64 image.
- [ ] Push the new tag, capture registry digest, and configure Compose with that digest.
- [ ] Deploy through SSM with ports 80/443 still closed; verify mount, `/api/healthz`, policy JSON, loopback binding, Docker health and no app access to TLS key.
- [ ] Verify local Caddy TLS and an E2EE upload/download round-trip using a small fixture and matching SHA-256.
- [ ] Commit and push release source to `origin/short-time`; record digest and rollback compatibility.

### Task 6: Enable public HTTPS and smoke-test

**Files:** Deployment evidence in `infra/aws/README.md`; no changes to CasaOS.

- [ ] Verify current certificate chain, hostname, validity and renewal plan. Do not print or copy private key material.
- [ ] Only after staging tests pass, create a CloudFormation change set that opens TCP 80/443 to the internet; inspect that no other inbound rule changes and execute it.
- [ ] Verify public A-record IP, HTTPS and HTTP redirect, certificate, health and policy.
- [ ] Run a browser E2EE round trip and compare SHA-256. Test size/expiry policy at non-production small cases where possible.
- [ ] Document the manual TXT renewal steps and remove obsolete ACME TXT only after issuance verification.

### Task 7: Hand off only — benchmark by a separate agent

The deployment agent stops after Task 6 and provides `docs/benchmarks/aws-short-time-agent.md`. The following measurements are for the next agent only.

**Files:** Update AWS deployment/benchmark runbook and handoff notes.

- [ ] Run the existing comparable dataset and preserve original fixtures and historical measurements.
- [ ] Record actual route, queue settings, UTC CPU/memory/disk metrics, requests, results and SHA-256.
- [ ] Separate direct AWS HTTPS results from CasaOS-via-Tunnel rc.5.3 baseline; state comparability limitations.
- [ ] Verify rollback image compatibility and data-volume retention; report AWS resources and estimated active costs.
