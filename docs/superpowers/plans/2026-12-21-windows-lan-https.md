# Windows EXE LAN HTTPS Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add the existing opt-in private-CA HTTPS listener to the Windows EXE while preserving HTTP, E2EE, storage and GUI controls.

**Architecture:** Reuse `internal/lanhttps` and the existing `httpx.Server` handler. Keep `control.Controller` as the HTTP lifecycle owner, use a shared lifecycle API in `internal/lanhttps`, and expose both origins through the status tracker. HTTPS is enabled only when `LAN_HTTPS_URL` is valid.

**Tech Stack:** Go 1.25+, Gio Windows GUI, `net/http`, `crypto/tls`, Chromium/Playwright, PowerShell.

**Spec:** `docs/superpowers/specs/2026-12-21-windows-lan-https-design.md`

## Global Constraints

- `LAN_HTTPS_URL` empty means no CA directory, HTTPS listener or firewall change.
- Only canonical `https://<private IPv4>:<port>` values on ports 1024–65535 are accepted.
- No automatic CA installation, firewall mutation, public certificate dependency or plaintext fallback.
- CA and server certificates use the existing `internal/lanhttps` behavior.
- Existing HTTP, E2EE protocol, SQLite schema, storage path and queue behavior remain unchanged.
- Do not publish Docker images, push Git or deploy CasaOS.

## Review Focus

- HTTP GUI restart and port changes must not leak or duplicate the HTTPS listener.
- Windows data paths and reparse points must fail closed without replacing an existing CA.
- LAN HTTPS startup failure must be visible in the GUI and must not silently advertise a URL.
- Direct requests with forged proxy headers, wrong Host or wrong Origin must be rejected.
- A browser using the LAN origin must create links/QRs with the LAN origin and complete E2EE upload/download.

---

### Task 1: Define Windows listener lifecycle with failing tests

**Files:**
- Create: `internal/lanhttps/listener.go`
- Create: `internal/lanhttps/windows_test.go`
- Modify: `main_windows.go`
- Test: `internal/lanhttps/windows_test.go`

**Interfaces:**
- Consumes: `lanhttps.Parse`, `lanhttps.Wrap`, `lanhttps.TLSConfig`.
- Produces: Windows-only helper with explicit start, shutdown and error behavior for `LAN_HTTPS_URL`.

- [ ] **Step 1: Write the failing tests**

  Add tests for:
  - empty `LAN_HTTPS_URL` does not create `lan-tls` and returns a disabled listener state;
  - valid LAN URL starts TLS, answers `/api/healthz`, and shuts down cleanly;
  - invalid URL and occupied TLS port return errors without advertising an HTTPS URL;
  - shutdown closes both HTTP and HTTPS listeners.

- [ ] **Step 2: Run the tests and verify the expected failure**

  Run:

  ```powershell
  go test -count=1 ./internal/lanhttps
  ```

  Expected: the new Windows lifecycle API is missing or the assertions fail before implementation.

- [ ] **Step 3: Implement the minimal Windows lifecycle**

  Add a listener lifecycle to `internal/lanhttps` and integrate it in `main_windows.go`:
  - parse `LAN_HTTPS_URL` before storage initialization;
  - create `tls.Config` only when enabled;
  - bind a separate TCP listener on the configured port;
  - serve `lanhttps.Wrap(lanAddr, srv.Handler())` using `ServeTLS`;
  - return a shutdown function that calls `http.Server.Shutdown`;
  - records the HTTPS origin only after bind and TLS initialization succeed.

  Keep the existing HTTP `control.Controller` responsible for its port UI and restart. The GUI restart action must stop/restart the HTTPS server around the HTTP controller restart without regenerating the CA.

- [ ] **Step 4: Run tests and verify they pass**

  Run:

  ```powershell
  go test -count=1 ./internal/lanhttps
  go test -count=1 ./...
  ```

  Expected: all package tests pass and the HTTPS lifecycle tests pass on Windows.

- [ ] **Step 5: Commit**

  ```powershell
  git add internal/lanhttps/listener.go internal/lanhttps/windows_test.go main_windows.go
  git commit -m "feat: integrate LAN HTTPS listener into Windows EXE"
  ```

### Task 2: Make GUI status and operational errors explicit

**Files:**
- Modify: `main_windows.go`
- Modify: `internal/status/status.go` only if the existing URL/log snapshot cannot represent both origins
- Test: `internal/lanhttps/windows_test.go`

**Interfaces:**
- Consumes: Task 1 listener lifecycle.
- Produces: dashboard URLs containing the working HTTPS LAN origin and safe error messages when HTTPS is unavailable.

- [ ] **Step 1: Write the failing assertions**

  Extend tests to assert:
  - status URLs include the HTTPS LAN origin only after successful bind;
  - an invalid or occupied TLS port sets a useful server error/log and does not include the HTTPS origin;
  - HTTP URLs remain present when HTTPS is disabled.

- [ ] **Step 2: Run the tests and verify RED**

  Run:

  ```powershell
  go test -count=1 ./internal/lanhttps
  ```

  Expected: status integration assertions fail because Windows currently only reports HTTP origins.

- [ ] **Step 3: Implement status integration**

  Update `main_windows.go` to combine `urlsForPort(...)` with the successful LAN
  HTTPS URL. Log the LAN URL and the instruction to export `ca.crt`; never log
  `ca.key`, secret fragments or full transfer links. Surface configuration and
  bind errors without filesystem paths or private key contents.

- [ ] **Step 4: Run tests and verify GREEN**

  Run:

  ```powershell
  go test -count=1 ./...
  go vet ./...
  ```

  Expected: all Go tests and vet pass.

- [ ] **Step 5: Commit**

  ```powershell
  git add main_windows.go internal/status
  git commit -m "feat: advertise Windows LAN HTTPS status safely"
  ```

### Task 3: Windows integration and release verification

**Files:**
- Modify: `tests/rc5_lan_https.py`
- Modify: `tests/rc5_release.py`
- Modify: `README.md`
- Modify: `DEPLOY.md`
- Modify: `RELEASE_NOTES.md`
- Modify: `build.bat`

**Interfaces:**
- Consumes: Task 1 and Task 2 Windows HTTPS listener and status behavior.
- Produces: `dist/TRANSFER-EXE-2.0.0-rc.5.2-win64.exe` with documented LAN HTTPS setup and repeatable checks.

- [ ] **Step 1: Add a failing Windows integration check**

  Add a Windows runner that:
  - builds the EXE with `CGO_ENABLED=0` and version `2.0.0-rc.5.2`;
  - starts it with a temporary data directory, HTTP port and `LAN_HTTPS_URL`;
  - reads `ca.crt`, validates the certificate chain and IP SAN;
  - checks HTTP health and HTTPS health with the CA;
  - verifies CA bytes survive restart;
  - rejects wrong Host/Origin and key paths;
  - runs Chromium with the CA/SPKI trust setup and verifies upload, link origin,
    QR presence, download and SHA-256.

- [ ] **Step 2: Run the integration check and verify RED**

  Run:

  ```powershell
  python -B tests/rc5_lan_https_windows.py .\dist\TRANSFER-EXE-2.0.0-rc.5.2-win64.exe
  ```

  Expected: it fails before Windows integration because HTTPS is not available in the EXE.

- [ ] **Step 3: Implement packaging and documentation**

  Add `LAN_HTTPS_URL` to Windows build/run documentation, explain Windows
  Private-network firewall setup, export only `ca.crt`, verify its SHA-256, and
  explicitly warn never to distribute `ca.key`. Keep HTTP loopback behavior
  documented. Update `build.bat` to accept the rc.5.2 version consistently
  without changing the default development workflow.

- [ ] **Step 4: Run the complete verification**

  Run:

  ```powershell
  go test -count=1 ./...
  go test -race -count=1 ./...
  go vet ./...
  python -B tests/rc5_crypto.py
  python -B tests/rc5_upload.py
  python -B tests/rc5_download.py
  python -B tests/rc5_release.py --docker
  python -B tests/rc5_lan_https_windows.py .\dist\TRANSFER-EXE-2.0.0-rc.5.2-win64.exe
  ```

  Expected: all commands exit 0; the Windows integration reports matching
  SHA-256 and the release checks report `RC5 RELEASE CHECKS OK`.

- [ ] **Step 5: Build and inspect the EXE**

  ```powershell
  $env:VERSION="2.0.0-rc.5.2"
  .\build.bat
  Copy-Item .\transfer.exe .\dist\TRANSFER-EXE-2.0.0-rc.5.2-win64.exe
  go version -m .\dist\TRANSFER-EXE-2.0.0-rc.5.2-win64.exe
  ```

  Verify `GOOS=windows`, `GOARCH=amd64`, `CGO_ENABLED=0`, and the reported
  health version `2.0.0-rc.5.2`.

- [ ] **Step 6: Commit**

  ```powershell
  git add tests/rc5_lan_https_windows.py tests/rc5_release.py README.md DEPLOY.md RELEASE_NOTES.md build.bat
  git commit -m "test: verify Windows EXE LAN HTTPS and document self-signed CA"
  ```

## Verification record

- Windows Go 1.27.4 build: `GOOS=windows GOARCH=amd64 CGO_ENABLED=0`, build info reports rc.5.2 through the executable health response.
- `python -B tests/rc5_lan_https_windows.py dist/TRANSFER-EXE-2.0.0-rc.5.2-win64.exe`: passed Chromium E2EE upload/download, wrong Host/Origin and CA checks; 1,048,613 bytes, digest recorded in test output.
- Go full and race suites, vet, crypto/upload/download suites, and Docker release checks: passed.
- Windows artifact: `dist/TRANSFER-EXE-2.0.0-rc.5.2-win64.exe`, 23,598,080 bytes, SHA-256 `4E76713D5C0DEAC6669DD4034BB3F6A061347F18D3DCEA3DB69AF8E82691F504`. It is in ignored `dist/`, intentionally not committed.
- This validates loopback-hosted HTTPS using the Windows private IP and pinned server SPKI, not physical LAN access, Windows root-store installation, or Firewall behavior.
