#!/usr/bin/env python3
"""Release checks for the rc.5 candidate.

Run from the repository root:

    python -B tests/rc5_release.py
    python -B tests/rc5_release.py --no-docker
    python -B tests/rc5_release.py --docker

The default runs the static packaging/configuration checks, a local binary
end-to-end check (fresh storage, old-volume refusal, encrypted traffic,
restart persistence, disabled admin and bounded admin listing), and the Docker
check when a local Docker daemon is available (directly or through
`wsl -d Ubuntu-22.04 -- docker` on Windows).

Docker checks use only uniquely named disposable containers, volumes, a
temporary local image tag and loopback high ports. They never touch existing
containers, volumes, images, or deployments. Nothing is published.
"""
from __future__ import annotations

import base64
import hashlib
import json
import os
import platform
import re
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
import uuid
from pathlib import Path

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

ROOT = Path(__file__).resolve().parent.parent
VERSION = "2.0.0-rc.5.3"
RC4_VERSION = "2.0.0-rc.4.0"
OPEN = urllib.request.build_opener(urllib.request.ProxyHandler({}))


class Checks:
    def __init__(self) -> None:
        self.failures: list[str] = []
        self.lines: list[str] = []

    def check(self, cond: bool, message: str) -> bool:
        if not cond:
            self.failures.append(message)
            print("FAIL:", message)
        return bool(cond)

    def ok(self, message: str) -> None:
        self.lines.append(message)
        print("ok", message)


def read_text(rel: str | Path) -> str:
    return (ROOT / rel).read_text(encoding="utf-8")


# ---------------------------------------------------------------------------
# Static packaging, documentation and release configuration checks
# ---------------------------------------------------------------------------
def check_static(c: Checks) -> None:
    version_go = read_text("version.go")
    c.check(
        re.search(rf'var\s+version\s*=\s*"{re.escape(VERSION)}"', version_go) is not None,
        f"version.go default must be {VERSION} (old dev/rc.4 configuration detected)",
    )

    dockerfile = read_text("Dockerfile")
    froms = re.findall(r"(?m)^FROM\s+(.+?)\s*$", dockerfile)
    c.check(len(froms) == 2, f"Dockerfile must have build + one runtime stage (found {len(froms)})")
    c.check(
        any(re.search(r"(?:^|\s)golang:1\.25-alpine\b", f) for f in froms),
        "Dockerfile builder must be golang:1.25-alpine (matches go.mod Go 1.25 requirement)",
    )
    c.check(
        any(re.match(r"^busybox:stable@sha256:[0-9a-f]{64}$", f.strip()) for f in froms),
        "Dockerfile runtime must be the pinned BusyBox image",
    )
    c.check(
        len(re.findall(rf"(?m)^ARG VERSION={re.escape(VERSION)}\s*$", dockerfile)) >= 2,
        f"Dockerfile build and runtime ARG VERSION defaults must be {VERSION}",
    )
    c.check(
        f"{RC4_VERSION}" not in dockerfile and "VERSION=dev" not in dockerfile,
        "Dockerfile still contains old version configuration",
    )
    for literal in [
        "USER 65532:65532",
        "ENV DATA_DIR=/data",
        "EXPOSE 18080",
        "EXPOSE 18443",
        "HEALTHCHECK",
        'ENTRYPOINT ["/transfer"]',
        'CMD ["--data", "/data", "--listen", "0.0.0.0:18080"]',
        "/usr/local/bin/status",
        "/usr/local/bin/dashboard",
    ]:
        c.check(literal in dockerfile, f"Dockerfile missing {literal!r}")

    dockerignore = read_text(".dockerignore")
    for item in [".git", "tests", "data", ".env", "transfer.exe"]:
        c.check(item in dockerignore.splitlines(), f".dockerignore must exclude {item!r}")

    compose_common = [
        "container_name: transfer-rc5",
        "read_only: true",
        'user: "65532:65532"',
        "- no-new-privileges:true",
        "mem_limit: 256m",
        "memswap_limit: 256m",
        "pids_limit: 256",
        "cap_drop:",
        "- ALL",
        '# - "192.168.1.61:18443:18443"',
        'test: ["CMD", "/transfer", "-healthcheck"]',
    ]
    casaos = read_text("docker-compose.casaos.yml")
    for literal in [
        f"image: hoantrieu/file-transfer-exe:{VERSION}",
        "- /DATA/AppData/transfer-exe-rc5/data:/data",
        'ADMIN_TOKEN: ""',
        'LAN_HTTPS_URL: ""',
        'TRUST_PROXY: "0"',
        'COMPRESS: "auto"',
        "HEALTHCHECK_URL: http://127.0.0.1:18080/api/healthz",
        *compose_common,
    ]:
        c.check(literal in casaos, f"docker-compose.casaos.yml missing {literal!r}")
    for bad in [RC4_VERSION, "rc4", "transfer-exe-rc4", "leaves these operations unprotected"]:
        c.check(bad not in casaos, f"docker-compose.casaos.yml still contains old config {bad!r}")

    for name, image_line in [
        ("docker-compose.homelab.yml", f"${{TRANSFER_TAG:-{VERSION}}}"),
        ("docker-compose.yml", f"transfer:{VERSION}"),
    ]:
        text = read_text(name)
        for literal in [
            image_line,
            "transfer_rc5_data:/data",
            "transfer_rc5_data:",
            "- ADMIN_TOKEN=${ADMIN_TOKEN:-}",
            "- LAN_HTTPS_URL=${LAN_HTTPS_URL:-}",
            "- COMPRESS=${COMPRESS:-auto}",
            "- HEALTHCHECK_URL=http://127.0.0.1:18080/api/healthz",
            *compose_common,
        ]:
            c.check(literal in text, f"{name} missing {literal!r}")
        for bad in [RC4_VERSION, "transfer_rc4_data", "rc4", "rc.4"]:
            c.check(bad not in text, f"{name} still contains old config {bad!r}")

    # Documentation must cover the rc.5 operational contract.
    docs = {
        "README.md": read_text("README.md"),
        "DEPLOY.md": read_text("DEPLOY.md"),
        "RELEASE_NOTES.md": read_text("RELEASE_NOTES.md"),
    }
    for name, text in docs.items():
        low = text.lower()
        c.check(VERSION in text, f"{name} must name {VERSION}")
        c.check("LAN_HTTPS_URL" in text, f"{name} must document LAN_HTTPS_URL")
        c.check("e2ee-v1" in low, f"{name} must describe e2ee-v1")
        c.check(
            "https" in low
            and ("loopback" in low or "localhost" in low or "127.0.0.1" in low)
            and any(
                phrase in low
                for phrase in [
                    "requires https",
                    "https is required",
                    "plain http",
                    "http on lan",
                    "insecure context",
                    "not a secure context",
                ]
            ),
            f"{name} must explain the HTTPS/loopback requirement and blocked HTTP LAN",
        )
        c.check(
            "key" in low
            and any(w in low for w in ["lost", "lose", "losing", "loss"])
            and any(
                phrase in low
                for phrase in [
                    "cannot be recovered",
                    "can't be recovered",
                    "cannot be read",
                    "no copy",
                    "unrecoverable",
                    "permanently",
                    "lost forever",
                    "beyond recovery",
                ]
            ),
            f"{name} must explain the consequences of losing the key",
        )
        c.check(
            "web crypto" in low
            and "worker" in low
            and any(w in low for w in ["file system access", "showsavefilepicker", "save picker"])
            and "64 mib" in low
            and "blob" in low,
            f"{name} must document browser support and the 64 MiB Blob fallback",
        )
        c.check(
            ("transfer-exe-rc5/data" in text or "transfer_rc5_data" in text)
            and any(w in low for w in ["fresh", "separate", "new volume", "new data"])
            and any(
                w in low
                for w in ["not migrated", "no migration", "not supported", "refuses", "reject", "incompatible"]
            ),
            f"{name} must document fresh rc.5 storage separate from older volumes",
        )
        c.check(
            ("rc.4" in low or "rc4" in low)
            and any(w in low for w in ["rollback", "roll back", "return to", "fall back"])
            and any(
                w in low
                for w in [
                    "separate volume",
                    "own volume",
                    "its own volume",
                    "unchanged",
                    "untouched",
                    "do not modify",
                    "without modifying",
                    "leave the rc.4",
                    "keep the rc.4",
                ]
            ),
            f"{name} must document rc.4 rollback on a separate/untouched volume",
        )
        c.check(
            "admin_token" in low
            and any(w in low for w in ["disabled", "disable", "off"])
            and "403" in low
            and "bounded" in low
            and ("200" in low or "100" in low),
            f"{name} must document disabled admin on empty ADMIN_TOKEN and bounded listing",
        )

    deploy = docs["DEPLOY.md"]
    for token in ("192.168.1.61:18443:18443", "ca.crt", "ca.key", "sha256sum"):
        c.check(token in deploy, f"DEPLOY.md missing LAN HTTPS setup: {token}")
    c.check(
        "Go 1.25" in docs["README.md"] and "Go 1.24" not in docs["README.md"],
        "README.md must document the Go 1.25 build requirement",
    )
    c.check(
        "docker build" in deploy and f"--build-arg VERSION={VERSION}" in deploy,
        "DEPLOY.md must give the local rc.5 image build command",
    )
    for name, text in docs.items():
        c.check("LAN_HTTPS_URL" in text, f"{name} must document opt-in LAN HTTPS")
    c.check("Get-FileHash" in deploy, "DEPLOY.md must document Windows CA hash verification")
    c.check(
        "sudo install -d -o 65532 -g 65532 -m 750 /DATA/AppData/transfer-exe-rc5/data" in deploy,
        "DEPLOY.md must create the fresh rc.5 bind directory with correct ownership",
    )
    c.check(
        "https://" in deploy and "nginx" in deploy and "TRUST_PROXY=1" in deploy,
        "DEPLOY.md must retain HTTPS reverse-proxy guidance",
    )

    dashboard = read_text("internal/dashboard/dashboard.go")
    c.check("e2ee-v1" in dashboard, "Linux dashboard must identify e2ee-v1")
    c.check(
        "saved=" not in dashboard and "gzip=" not in dashboard,
        "Linux dashboard must not show unobservable compression ratios",
    )

    terminal = read_text("tests/casaos_terminal.sh")
    c.check(
        "COMPRESS" not in terminal and "e2ee-v1" in terminal,
        "tests/casaos_terminal.sh must check rc.5 dashboard output instead of COMPRESS",
    )

    if not c.failures:
        c.ok("static rc.5 packaging, runtime limits, docs, admin and dashboard configuration")


# ---------------------------------------------------------------------------
# Independent rc.5 crypto helpers (matches the spec contract)
# ---------------------------------------------------------------------------
def derive(secret: bytes, upload_id: str, kind: str) -> bytes:
    return HKDF(
        algorithm=hashes.SHA256(),
        length=32,
        salt=upload_id.encode("utf-8"),
        info=f"e2ee-v1/{kind}".encode("ascii"),
    ).derive(secret)


def aad(upload_id: str, kind: str, index: int, count: int) -> bytes:
    return json.dumps(
        ["e2ee-v1", upload_id, kind, index, count],
        separators=(",", ":"),
        ensure_ascii=False,
    ).encode("utf-8")


def seal_record(
    secret: bytes, upload_id: str, kind: str, index: int, count: int, flag: int, payload: bytes
) -> bytes:
    nonce = os.urandom(12)
    key = derive(secret, upload_id, kind)
    ct = AESGCM(key).encrypt(
        nonce, bytes([flag]) + payload, aad(upload_id, kind, index, count)
    )
    return nonce + ct


def open_record(
    secret: bytes, upload_id: str, kind: str, index: int, count: int, body: bytes
) -> tuple[int, bytes]:
    key = derive(secret, upload_id, kind)
    pt = AESGCM(key).decrypt(body[:12], body[12:], aad(upload_id, kind, index, count))
    return pt[0], pt[1:]


def secret_forms(secret: bytes) -> list[bytes]:
    return [
        secret,
        secret.hex().encode("ascii"),
        base64.urlsafe_b64encode(secret).rstrip(b"="),
        base64.b64encode(secret).rstrip(b"="),
    ]


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


def http_request(
    base: str,
    method: str,
    path: str,
    body: bytes | dict | None = None,
    headers: dict[str, str] | None = None,
    timeout: float = 30,
) -> tuple[int, bytes, dict[str, str]]:
    h = dict(headers or {})
    data: bytes | None
    if isinstance(body, dict):
        data = json.dumps(body, separators=(",", ":")).encode("utf-8")
        h.setdefault("Content-Type", "application/json")
    else:
        data = body
    req = urllib.request.Request(base + path, data=data, method=method, headers=h)
    try:
        with OPEN.open(req, timeout=timeout) as res:
            return res.status, res.read(), {k.lower(): v for k, v in res.headers.items()}
    except urllib.error.HTTPError as err:
        return err.code, err.read(), {k.lower(): v for k, v in err.headers.items()}


def wait_health(base: str, proc: subprocess.Popen | None = None, log_path: Path | None = None) -> dict:
    last = None
    for _ in range(120):
        if proc is not None and proc.poll() is not None:
            extra = log_path.read_text(errors="replace") if log_path and log_path.exists() else ""
            raise AssertionError(f"server exited early with {proc.returncode}\n{extra}")
        try:
            code, raw, _ = http_request(base, "GET", "/api/healthz", timeout=2)
            if code == 200:
                return json.loads(raw)
            last = f"HTTP {code} {raw!r}"
        except Exception as exc:  # connection refused while starting
            last = str(exc)
        time.sleep(0.15)
    extra = log_path.read_text(errors="replace") if log_path and log_path.exists() else ""
    raise AssertionError(f"health timeout at {base}: {last}\n{extra}")


def start_local(exe: Path, data_dir: Path, port: int, log_path: Path, env_extra: dict | None = None):
    log = open(log_path, "wb")
    env = os.environ.copy()
    if env_extra:
        env.update(env_extra)
    proc = subprocess.Popen(
        [str(exe), "--data", str(data_dir), "--listen", f"127.0.0.1:{port}"],
        cwd=str(ROOT),
        env=env,
        stdout=log,
        stderr=subprocess.STDOUT,
    )
    try:
        wait_health(f"http://127.0.0.1:{port}", proc, log_path)
    except Exception:
        stop_local(proc, log)
        raise
    return proc, log


def stop_local(proc: subprocess.Popen, log) -> None:
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)
    try:
        log.close()
    except Exception:
        pass


class TrafficProxy:
    """Loopback TCP recorder: captures every byte in both directions."""

    def __init__(self, target_host: str, target_port: int) -> None:
        self.target = (target_host, target_port)
        self.records: list[bytes] = []
        self.lock = threading.Lock()
        self.sockets: list[socket.socket] = []
        self.running = True
        self.server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self.server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.server.bind(("127.0.0.1", 0))
        self.server.listen(16)
        self.port = int(self.server.getsockname()[1])
        self.thread = threading.Thread(target=self._accept, daemon=True)
        self.thread.start()

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.port}"

    def _accept(self) -> None:
        while self.running:
            try:
                client, _ = self.server.accept()
            except OSError:
                return
            try:
                upstream = socket.create_connection(self.target, timeout=10)
            except OSError:
                client.close()
                continue
            with self.lock:
                self.sockets.extend([client, upstream])
            for src, dst in ((client, upstream), (upstream, client)):
                threading.Thread(target=self._pipe, args=(src, dst), daemon=True).start()

    def _pipe(self, src: socket.socket, dst: socket.socket) -> None:
        try:
            while self.running:
                data = src.recv(65536)
                if not data:
                    break
                with self.lock:
                    self.records.append(data)
                dst.sendall(data)
        except OSError:
            pass
        finally:
            try:
                dst.shutdown(socket.SHUT_WR)
            except OSError:
                pass

    def captured(self) -> bytes:
        with self.lock:
            return b"".join(self.records)

    def stop(self) -> None:
        self.running = False
        try:
            self.server.close()
        except OSError:
            pass
        with self.lock:
            socks = list(self.sockets)
        for s in socks:
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            try:
                s.close()
            except OSError:
                pass
        self.thread.join(timeout=2)


def upload_encrypted(
    base: str,
    plaintext: bytes,
    filename: str,
    mime: str = "text/plain",
    expiry_days: int = 7,
) -> dict:
    secret = os.urandom(32)
    code, raw, headers = http_request(
        base,
        "POST",
        "/api/uploads",
        {"version": "e2ee-v1", "count": 1, "expiryDays": expiry_days},
    )
    assert code == 201, (code, raw[:500])
    assert headers.get("cache-control") == "no-store"
    assert "access-control-allow-origin" not in headers
    sess = json.loads(raw)
    uid = sess["uploadId"]
    write_token = sess["writeToken"]
    ticket = sess["queue"]["ticketId"]
    record = seal_record(secret, uid, "part", 1, 1, 0, plaintext)
    manifest = {
        "version": "e2ee-v1",
        "id": uid,
        "name": filename,
        "mime": mime,
        "size": len(plaintext),
        "sha256": hashlib.sha256(plaintext).hexdigest(),
        "count": 1,
        "parts": [
            {"storedSize": len(record), "sha256": hashlib.sha256(record).hexdigest()}
        ],
    }
    manifest_plain = json.dumps(manifest, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    manifest_record = seal_record(secret, uid, "manifest", 0, 1, 0, manifest_plain)
    headers = {
        "Content-Type": "application/octet-stream",
        "X-Write-Token": write_token,
        "X-Upload-Ticket": ticket,
    }
    code, raw, _ = http_request(base, "PUT", f"/api/uploads/{uid}/parts/1", record, headers)
    assert code == 204, (code, raw[:500])
    code, raw, _ = http_request(base, "POST", f"/api/uploads/{uid}/complete", manifest_record, headers)
    assert code == 200, (code, raw[:500])
    out = json.loads(raw)
    expected_etag = '"' + hashlib.sha256(record).hexdigest() + '"'
    assert out["uploadId"] == uid and out["etag"] == expected_etag, out
    return {
        "id": uid,
        "secret": secret,
        "write_token": write_token,
        "ticket": ticket,
        "plaintext": plaintext,
        "filename": filename,
        "record": record,
        "manifest": manifest,
        "manifest_record": manifest_record,
        "etag": expected_etag,
    }


def verify_download(base: str, up: dict) -> bytes:
    uid = up["id"]
    code, raw, headers = http_request(base, "GET", f"/api/downloads/{uid}?info=1")
    assert code == 200, (code, raw[:500])
    info = json.loads(raw)
    assert info["version"] == "e2ee-v1" and info["id"] == uid, info
    assert info["count"] == 1 and info["size"] == len(up["record"]), info
    assert info["etag"] == up["etag"], info
    assert "name" not in info and "mime" not in info and "sha256" not in info, info
    raw_info = json.dumps(info)
    assert up["filename"] not in raw_info and up["plaintext"].decode("ascii") not in raw_info
    assert headers.get("cache-control") == "no-store"
    assert "access-control-allow-origin" not in headers

    code, manifest_body, headers = http_request(base, "GET", f"/api/downloads/{uid}?manifest=1")
    assert code == 200 and manifest_body == up["manifest_record"], (code, len(manifest_body))
    assert headers.get("content-type") == "application/octet-stream"
    assert "content-encoding" not in headers
    flag, manifest_plain = open_record(up["secret"], uid, "manifest", 0, 1, manifest_body)
    assert flag == 0
    manifest = json.loads(manifest_plain.decode("utf-8"))
    assert manifest == up["manifest"]

    code, cipher, headers = http_request(
        base,
        "GET",
        f"/api/downloads/{uid}",
        headers={
            "Accept-Encoding": "gzip",
            "X-Transfer-Accept-Compressed": "gzip",
            "X-Download-Resume": "new",
        },
        timeout=60,
    )
    assert code == 200, (code, cipher[:500])
    assert cipher == up["record"], (len(cipher), len(up["record"]))
    assert headers.get("etag") == up["etag"]
    assert headers.get("content-type") == "application/octet-stream"
    assert "content-encoding" not in headers
    assert "access-control-allow-origin" not in headers
    assert "content-range" not in headers
    assert "no-store" in headers.get("cache-control", "")
    flag, plain = open_record(up["secret"], uid, "part", 1, 1, cipher)
    assert flag == 0 and plain == up["plaintext"], "decrypted download mismatch"
    assert hashlib.sha256(cipher).hexdigest() == up["manifest"]["parts"][0]["sha256"]
    assert hashlib.sha256(plain).hexdigest() == up["manifest"]["sha256"]
    return cipher


def scan_files_no_leak(directory: Path, needles: list[bytes], allow: list[bytes] | None = None) -> None:
    allow = allow or []
    for path in directory.rglob("*"):
        if not path.is_file():
            continue
        data = path.read_bytes()
        for needle in needles:
            if not needle:
                continue
            if needle in data and not any(needle in a for a in allow):
                raise AssertionError(f"plaintext or secret leaked in {path.name}")


def create_old_rc4_volume(directory: Path) -> tuple[Path, str]:
    directory.mkdir(parents=True, exist_ok=True)
    db = directory / "meta.sqlite"
    conn = sqlite3.connect(db)
    conn.executescript(
        """
        CREATE TABLE uploads (
            id TEXT PRIMARY KEY,
            name TEXT NOT NULL,
            size INTEGER NOT NULL,
            mime TEXT,
            expiry_days INTEGER NOT NULL,
            created_at INTEGER NOT NULL,
            expires_at INTEGER NOT NULL,
            completed INTEGER NOT NULL DEFAULT 0
        );
        CREATE TABLE parts (
            upload_id TEXT NOT NULL,
            part_no INTEGER NOT NULL,
            encoding TEXT NOT NULL,
            PRIMARY KEY (upload_id, part_no)
        );
        INSERT INTO uploads(id,name,size,mime,expiry_days,created_at,expires_at)
        VALUES ('rc4-old-volume-id','old.txt',11,'text/plain',7,1,2);
        INSERT INTO parts(upload_id,part_no,encoding) VALUES ('rc4-old-volume-id',1,'raw');
        """
    )
    conn.commit()
    conn.close()
    digest = hashlib.sha256(db.read_bytes()).hexdigest()
    return db, digest


def check_local_runtime(c: Checks, exe: Path, tmp: Path) -> None:
    # 1. Fresh rc.5 storage, health/version, security headers, disabled admin.
    fresh = tmp / "fresh-data"
    log_path = tmp / "fresh.log"
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    proc, log = start_local(exe, fresh, port, log_path)
    try:
        code, raw, headers = http_request(base, "GET", "/api/healthz")
        health = json.loads(raw)
        assert code == 200 and health == {"status": "ok", "version": VERSION}, (code, health)
        assert headers.get("content-type", "").startswith("application/json")
        assert headers.get("cache-control") == "no-store"
        assert "access-control-allow-origin" not in headers
        assert headers.get("x-content-type-options") == "nosniff"
        assert headers.get("referrer-policy") == "no-referrer"

        code, html, html_headers = http_request(base, "GET", "/")
        assert code == 200
        html_text = html.decode("utf-8", errors="replace")
        assert VERSION in html_text and "{{VERSION}}" not in html_text
        csp = html_headers.get("content-security-policy", "")
        assert "default-src 'self'" in csp and "script-src 'self'" in csp
        assert "worker-src 'self'" in csp and "object-src 'none'" in csp
        assert html_headers.get("x-frame-options") == "DENY"
        assert html_headers.get("referrer-policy") == "no-referrer"
        assert html_headers.get("x-content-type-options") == "nosniff"
        assert "access-control-allow-origin" not in html_headers

        # Cross-origin API calls are rejected and no CORS wildcard is emitted.
        code, raw, headers = http_request(
            base, "GET", "/api/healthz", headers={"Origin": "http://evil.example"}
        )
        assert code == 403, (code, raw)
        assert "access-control-allow-origin" not in headers

        # Empty ADMIN_TOKEN disables admin listing (403), even with a forged bearer.
        for auth in [None, "", "Bearer ", "Bearer anything"]:
            h = {"Authorization": auth} if auth is not None else {}
            code, raw, headers = http_request(base, "GET", "/api/admin/uploads", headers=h)
            assert code == 403, (auth, code, raw)
            assert headers.get("cache-control") == "no-store"
            assert "access-control-allow-origin" not in headers

        # 2. Encrypted upload/download through a recording loopback proxy.
        marker = f"RC5-RELEASE-PLAINTEXT-{uuid.uuid4().hex[:12]}".encode("ascii")
        plaintext = marker + b" - only the browser may see this original content."
        filename = f"secret-{uuid.uuid4().hex[:8]}.txt"
        proxy = TrafficProxy("127.0.0.1", port)
        try:
            up = upload_encrypted(proxy.url, plaintext, filename)
            verify_download(proxy.url, up)
            # Archive/complete responses and metadata must not expose plaintext.
            raw_traffic = proxy.captured()
            needles = [marker, filename.encode("ascii"), *secret_forms(up["secret"])]
            for needle in needles:
                assert needle not in raw_traffic, "plaintext, filename or key appeared in HTTP traffic"
            assert b"POST /api/uploads" in raw_traffic and b"e2ee-v1" in raw_traffic
            assert up["record"] in raw_traffic
        finally:
            proxy.stop()

        # Empty admin token also cannot delete an upload.
        code, raw, _ = http_request(
            base,
            "DELETE",
            f"/api/uploads/{up['id']}",
            headers={"Authorization": "Bearer "},
        )
        assert code == 403, (code, raw)
        # Storage and server logs never contain original plaintext, name or key.
        needles = [marker, filename.encode("ascii"), up["write_token"].encode(), *secret_forms(up["secret"])]
        scan_files_no_leak(fresh, needles)
        blob_files = [p for p in (fresh / "blobs").rglob("*") if p.is_file()]
        assert blob_files, "no encrypted blob stored under data/blobs"
        assert any(p.read_bytes() == up["record"] for p in blob_files), "stored blob differs from ciphertext"
        assert (fresh / "meta.sqlite").exists()
        logs = log_path.read_text(encoding="utf-8", errors="replace")
        for needle in needles:
            assert needle.decode("ascii", errors="ignore") not in logs, "secret or plaintext in server log"

        # 3. Restart persistence: same blob, metadata, ETag and decryptable content.
        stop_local(proc, log)
        proc = None
        port2 = free_port()
        base2 = f"http://127.0.0.1:{port2}"
        proc, log = start_local(exe, fresh, port2, tmp / "fresh-restart.log")
        assert wait_health(base2) == {"status": "ok", "version": VERSION}
        verify_download(base2, up)
        scan_files_no_leak(fresh, needles)
        c.ok("local binary: health/version, bounded runtime, security headers, disabled admin")
        c.ok("local binary: encrypted traffic/storage/logs, fresh storage, restart persistence")
    finally:
        if proc is not None:
            stop_local(proc, log)

    # 4. Old rc.4 volume is refused read-only before any modification.
    old = tmp / "old-rc4-volume"
    old_db, old_hash = create_old_rc4_volume(old)
    before_names = sorted(p.name for p in old.iterdir())
    old_port = free_port()
    old_log = tmp / "old-volume.log"
    old_proc = subprocess.Popen(
        [str(exe), "--data", str(old), "--listen", f"127.0.0.1:{old_port}"],
        cwd=str(ROOT),
        stdout=old_log.open("wb"),
        stderr=subprocess.STDOUT,
    )
    try:
        rejected = False
        for _ in range(30):
            if old_proc.poll() is not None:
                rejected = old_proc.returncode != 0
                break
            try:
                code, _, _ = http_request(f"http://127.0.0.1:{old_port}", "GET", "/api/healthz", timeout=0.3)
                if code == 200:
                    raise AssertionError("rc.5 served an old rc.4 volume")
            except (urllib.error.URLError, ConnectionError, OSError):
                pass
            time.sleep(0.1)
        if old_proc.poll() is None:
            # Windows GUI build surfaces the fatal error in the GUI and does not
            # exit by itself; the server must still not listen or modify storage.
            try:
                http_request(f"http://127.0.0.1:{old_port}", "GET", "/api/healthz", timeout=0.3)
                raise AssertionError("rc.5 accepted an old rc.4 volume")
            except (urllib.error.URLError, ConnectionError, OSError):
                rejected = True
        assert rejected, "rc.5 did not refuse an old rc.4 volume"
        if old_proc.poll() is not None:
            out = old_log.read_text(encoding="utf-8", errors="replace")
            assert "fresh data directory" in out or "incompatible" in out, out
    finally:
        if old_proc.poll() is None:
            old_proc.terminate()
            try:
                old_proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                old_proc.kill()
                old_proc.wait(timeout=5)
    assert hashlib.sha256(old_db.read_bytes()).hexdigest() == old_hash, "old rc.4 DB was modified"
    assert sorted(p.name for p in old.iterdir()) == before_names, "rc.5 created files in old volume"
    assert not (old / "blobs").exists()
    c.ok("local binary: refuses old rc.4 volume byte-identically without side effects")

    # 5. Configured ADMIN_TOKEN: bearer required, bounded pagination, metadata only.
    admin_dir = tmp / "admin-data"
    admin_token = "rc5-release-admin-" + uuid.uuid4().hex
    admin_port = free_port()
    admin_log = tmp / "admin-init.log"
    proc2, log2 = start_local(exe, admin_dir, admin_port, admin_log, {"ADMIN_TOKEN": admin_token})
    stop_local(proc2, log2)
    db = sqlite3.connect(admin_dir / "meta.sqlite")
    now = int(time.time())
    rows = []
    for i in range(205):
        uid = f"{i:022d}"
        rows.append(
            (
                uid,
                "0" * 64,
                "auto",
                1,
                7,
                now + i,
                now + i,
                now + 7 * 86400 + i,
                "uploading",
            )
        )
    db.executemany(
        "INSERT INTO transfers(id,token_hash,compression_mode,count,expiry_days,"
        "created_at,updated_at,expires_at,status) VALUES (?,?,?,?,?,?,?,?,?)",
        rows,
    )
    db.commit()
    db.close()
    admin_port = free_port()
    admin_base = f"http://127.0.0.1:{admin_port}"
    proc3, log3 = start_local(exe, admin_dir, admin_port, tmp / "admin.log", {"ADMIN_TOKEN": admin_token})
    try:
        assert wait_health(admin_base)["version"] == VERSION
        for auth, want in [("", 401), ("Bearer wrong", 401), ("Bearer ", 401), (f"Bearer {admin_token}", 200)]:
            headers = {"Authorization": auth} if auth else {}
            code, raw, _ = http_request(admin_base, "GET", "/api/admin/uploads", headers=headers)
            assert code == want, (auth, code, raw[:200])
        auth_headers = {"Authorization": f"Bearer {admin_token}"}

        def admin_list(query: str) -> list[dict]:
            code, raw, headers = http_request(
                admin_base, "GET", "/api/admin/uploads" + query, headers=auth_headers
            )
            assert code == 200, (query, code, raw[:200])
            assert headers.get("cache-control") == "no-store"
            assert "access-control-allow-origin" not in headers
            return json.loads(raw)

        assert len(admin_list("")) == 100, "default admin list must be bounded to 100"
        assert len(admin_list("?limit=5&offset=2")) == 5
        assert len(admin_list("?limit=1000")) == 200, "admin list must be capped at 200"
        assert len(admin_list("?limit=0&offset=-5")) == 100, "invalid admin window must use safe defaults"
        assert len(admin_list("?offset=10000")) == 0
        for entry in admin_list("?limit=1"):
            for forbidden in ["tokenHash", "manifest", "writeToken", "name", "mime", "secret"]:
                assert forbidden not in entry, (forbidden, entry)
        body = json.dumps(admin_list("?limit=1"))
        assert "tokenHash" not in body and admin_token not in body
        # Empty bearer cannot delete even with configured admin.
        code, raw, _ = http_request(
            admin_base,
            "DELETE",
            f"/api/uploads/{rows[0][0]}",
            headers={"Authorization": "Bearer "},
        )
        assert code == 403, (code, raw)
        c.ok("local binary: configured admin requires bearer and lists bounded metadata-only pages")
    finally:
        stop_local(proc3, log3)


# ---------------------------------------------------------------------------
# Docker backend + disposable Linux/runtime checks
# ---------------------------------------------------------------------------
def wsl_posix_path(path: Path) -> str:
    p = path.resolve()
    s = str(p)
    if len(s) >= 2 and s[1] == ":":
        drive = s[0].lower()
        return f"/mnt/{drive}{s[2:].replace(os.sep, '/')}"
    return s.replace(os.sep, "/")


class DockerBackend:
    def __init__(self, wsl: str | None, docker_exe: str) -> None:
        self.wsl = wsl
        self.docker_exe = docker_exe

    def _base(self, env: dict[str, str] | None) -> list[str]:
        if self.wsl:
            cmd = ["wsl", "-d", self.wsl, "--"]
            if env:
                cmd += ["env", *[f"{k}={v}" for k, v in env.items()]]
            cmd += [self.docker_exe]
            return cmd
        return [self.docker_exe]

    def run(
        self,
        args: list[str],
        *,
        env: dict[str, str] | None = None,
        timeout: float = 600,
        check: bool = True,
        input_text: str | None = None,
    ) -> subprocess.CompletedProcess:
        full_env = os.environ.copy()
        if env and not self.wsl:
            full_env.update(env)
        proc = subprocess.run(
            self._base(env if self.wsl else None) + args,
            input=input_text.encode("utf-8") if input_text is not None else None,
            capture_output=True,
            timeout=timeout,
            env=full_env,
        )
        # Decode bytes ourselves: Python text-mode stdin would turn LF into CRLF
        # on Windows and break /bin/sh stdin scripts inside containers.
        stdout = proc.stdout.decode("utf-8", errors="replace")
        stderr = proc.stderr.decode("utf-8", errors="replace")
        if check and proc.returncode != 0:
            raise RuntimeError(
                f"docker command failed ({proc.returncode}): {' '.join(args)}\n"
                f"{stdout[-4000:]}\n{stderr[-4000:]}"
            )
        return subprocess.CompletedProcess(proc.args, proc.returncode, stdout, stderr)

    def out(self, args: list[str], **kwargs) -> str:
        return self.run(args, **kwargs).stdout.strip()

    def path(self, p: Path) -> str:
        return wsl_posix_path(p) if self.wsl else str(p)


def find_docker() -> DockerBackend | None:
    exe = shutil.which("docker")
    if exe:
        try:
            subprocess.run(
                [exe, "version", "--format", "{{.Server.Version}}"],
                capture_output=True,
                text=True,
                timeout=20,
                check=True,
            )
            subprocess.run(
                [exe, "compose", "version"],
                capture_output=True,
                text=True,
                timeout=20,
                check=True,
            )
            return DockerBackend(None, exe)
        except Exception:
            pass
    if platform.system() == "Windows":
        wsl = shutil.which("wsl")
        if wsl:
            try:
                subprocess.run(
                    ["wsl", "-d", "Ubuntu-22.04", "--", "docker", "version", "--format", "{{.Server.Version}}"],
                    capture_output=True,
                    text=True,
                    timeout=25,
                    check=True,
                )
                subprocess.run(
                    ["wsl", "-d", "Ubuntu-22.04", "--", "docker", "compose", "version"],
                    capture_output=True,
                    text=True,
                    timeout=25,
                    check=True,
                )
                return DockerBackend("Ubuntu-22.04", "docker")
            except Exception:
                pass
    return None


def check_compose_config(d: DockerBackend, c: Checks) -> None:
    cases = [
        ("docker-compose.casaos.yml", {}, f"hoantrieu/file-transfer-exe:{VERSION}", "bind"),
        (
            "docker-compose.homelab.yml",
            {"DOCKERHUB_USER": "releasecheck", "TRANSFER_TAG": VERSION},
            f"releasecheck/file-transfer-exe:{VERSION}",
            "volume",
        ),
        ("docker-compose.yml", {}, f"transfer:{VERSION}", "volume"),
    ]
    for name, env, expected_image, source_type in cases:
        proc = d.run(
            ["compose", "-f", d.path(ROOT / name), "config", "--format", "json"],
            env=env,
            timeout=60,
        )
        cfg = json.loads(proc.stdout)
        svc = cfg["services"]["transfer"]
        c.check(svc.get("image") == expected_image, f"{name} compose image = {svc.get('image')!r}")
        c.check(svc.get("read_only") is True, f"{name} compose read_only")
        c.check(str(svc.get("user")) == "65532:65532", f"{name} compose user = {svc.get('user')!r}")
        c.check(
            str(svc.get("mem_limit")) == str(256 * 1024 * 1024),
            f"{name} compose mem_limit = {svc.get('mem_limit')!r}",
        )
        assert str(svc.get("memswap_limit")) == str(256 * 1024**2), name
        c.check(svc.get("pids_limit") == 256, f"{name} compose pids_limit = {svc.get('pids_limit')!r}")
        sec = svc.get("security_opt") or []
        c.check(
            any("no-new-privileges" in str(x) for x in sec),
            f"{name} compose no-new-privileges = {sec!r}",
        )
        caps = svc.get("cap_drop") or []
        c.check("ALL" in caps, f"{name} compose cap_drop ALL = {caps!r}")
        c.check(svc.get("container_name") == "transfer-rc5", f"{name} compose container name")
        env_map = svc.get("environment") or {}
        c.check(env_map.get("LAN_HTTPS_URL") == "", f"{name} must default LAN HTTPS off")
        admin = env_map.get("ADMIN_TOKEN")
        c.check(admin in (None, ""), f"{name} compose ADMIN_TOKEN default must be empty/disabled")
        c.check(
            env_map.get("COMPRESS") in (None, "auto"),
            f"{name} compose COMPRESS default = {env_map.get('COMPRESS')!r}",
        )
        volumes = svc.get("volumes") or []
        data_vol = next((v for v in volumes if v.get("target") == "/data"), None)
        c.check(data_vol is not None, f"{name} compose must mount /data")
        if data_vol:
            c.check(data_vol.get("type") == source_type, f"{name} compose /data type")
            if source_type == "bind":
                c.check(
                    data_vol.get("source") == "/DATA/AppData/transfer-exe-rc5/data",
                    f"{name} compose bind source = {data_vol.get('source')!r}",
                )
            else:
                c.check(
                    data_vol.get("source") == "transfer_rc5_data",
                    f"{name} compose volume source = {data_vol.get('source')!r}",
                )
        ports = svc.get("ports") or []
        c.check(len(ports) == 1, f"{name} publishes extra ports by default")
        c.check(
            any(str(p.get("target")) == "18080" for p in ports),
            f"{name} compose must publish container port 18080",
        )
        health = svc.get("healthcheck") or {}
        c.check(health.get("test") is not None, f"{name} compose healthcheck")
        config_text = json.dumps(cfg)
        c.check(
            RC4_VERSION not in config_text and "transfer-exe-rc4" not in config_text and "transfer_rc4_data" not in config_text,
            f"{name} compose config still mentions rc.4 storage/image",
        )
    for port in (18443,19443):
        args = ["compose", "-f", d.path(ROOT / "docker-compose.casaos.yml"),
                "-f", d.path(ROOT / "docker-compose.lan.yml"), "config", "--format", "json"]
        env = {"LAN_IP": "192.168.1.61", "LAN_PORT": str(port)}
        svc = json.loads(d.run(args, env=env).stdout)["services"]["transfer"]
        c.check(svc["environment"]["LAN_HTTPS_URL"] == f"https://192.168.1.61:{port}", "LAN URL mismatch")
        c.check(len(svc["ports"]) == 2 and any(
            p.get("host_ip") == env["LAN_IP"] and int(p["published"]) == p["target"] == port
            for p in svc["ports"]), "LAN mapping must match host IP and TLS port")
    if not c.failures:
        c.ok("compose config: base files and optional LAN mapping with default and custom ports")


def docker_exec(d: DockerBackend, cid: str, *args: str, check: bool = True) -> subprocess.CompletedProcess:
    return d.run(["exec", cid, *args], timeout=60, check=check)


def docker_no_leak(d: DockerBackend, cid: str, needles: list[bytes]) -> None:
    logs = d.run(["logs", cid], timeout=60, check=False)
    log_text = (logs.stdout or "") + (logs.stderr or "")
    for needle in needles:
        s = needle.decode("utf-8", errors="ignore")
        if s:
            assert s not in log_text, "plaintext, filename or key leaked in container logs"
    safe_needles = []
    for needle in needles:
        s = needle.decode("utf-8", errors="ignore")
        if s and "\n" not in s and "'" not in s and "\\" not in s:
            safe_needles.append(s)
    if not safe_needles:
        return
    checks = []
    for s in safe_needles:
        checks.append(
            "for f in $(find /data -type f 2>/dev/null); do "
            f"if grep -a -F -q -e '{s}' \"$f\" 2>/dev/null; then echo LEAK:$f; found=1; fi; "
            "done"
        )
    # Feed the script through stdin so neither Windows nor WSL shells expand $.
    script = "found=0\n" + "\n".join(checks) + "\nexit $found\n"
    res = d.run(["exec", "-i", cid, "/bin/sh"], timeout=60, check=False, input_text=script)
    assert res.returncode == 0 and "LEAK:" not in res.stdout, res.stdout + res.stderr


def check_docker_runtime(d: DockerBackend, c: Checks, tmp: Path) -> None:
    run_id = f"{os.getpid()}-{uuid.uuid4().hex[:8]}"
    tag = f"transfer-rc5-release-{run_id}:local"
    vol = f"transfer-rc5-release-{run_id}-data"
    old_vol = f"transfer-rc5-release-{run_id}-old"
    cid = f"transfer-rc5-release-{run_id}"
    cid_old = f"transfer-rc5-release-{run_id}-old"
    container_started = False
    old_container_started = False
    try:
        # Build from the current tree using the Dockerfile default VERSION.
        proc = d.run(
            ["build", "-t", tag, d.path(ROOT)],
            timeout=900,
        )
        assert proc.returncode == 0 or True  # d.run(check=True) already asserted
        c.ok("docker: Linux image builds locally with default rc.5 version")

        d.out(["volume", "create", vol])
        port = free_port()
        # Publish only on loopback at a random high port.
        base_args = [
            "run",
            "-d",
            "--name",
            cid,
            "--read-only",
            "--user",
            "65532:65532",
            "--security-opt",
            "no-new-privileges:true",
            "--cap-drop",
            "ALL",
            "--memory",
            "256m",
            "--memory-swap",
            "256m",
            "--pids-limit",
            "256",
            "--health-interval",
            "1s",
            "--health-timeout",
            "3s",
            "--health-start-period",
            "0s",
            "-p",
            f"127.0.0.1:{port}:18080",
            "-v",
            f"{vol}:/data",
            "-e",
            "ADMIN_TOKEN=",
            "-e",
            "COMPRESS=auto",
            "-e",
            "TRUST_PROXY=0",
            "-e",
            "HEALTHCHECK_URL=http://127.0.0.1:18080/api/healthz",
            tag,
        ]
        cid_out = d.out(base_args)
        container_started = True
        assert cid_out, "docker run returned no container id"
        base = f"http://127.0.0.1:{port}"
        assert wait_health(base) == {"status": "ok", "version": VERSION}

        # Wait for the image healthcheck to report healthy.
        healthy = False
        for _ in range(80):
            info = json.loads(d.out(["inspect", cid]))[0]
            status = info.get("State", {}).get("Health", {}).get("Status")
            if status == "healthy":
                healthy = True
                break
            time.sleep(0.25)
        assert healthy, "container healthcheck did not become healthy"

        info = json.loads(d.out(["inspect", cid]))[0]
        hc = info["HostConfig"]
        assert info["Name"] == "/" + cid, info["Name"]
        assert info["Config"]["User"] == "65532:65532", info["Config"]["User"]
        assert info["Config"]["Image"] == tag
        assert hc.get("ReadonlyRootfs") is True
        assert hc.get("Memory") == 256 * 1024**2, hc.get("Memory")
        assert hc.get("MemorySwap") == hc.get("Memory"), hc.get("MemorySwap")
        assert hc.get("PidsLimit") == 256, hc.get("PidsLimit")
        sec_opts = hc.get("SecurityOpt") or []
        assert any("no-new-privileges" in x for x in sec_opts), sec_opts
        assert hc.get("CapDrop") == ["ALL"], hc.get("CapDrop")
        binds = hc.get("Binds") or []
        assert any(b.startswith(vol + ":/data") for b in binds), binds
        port_bindings = info["NetworkSettings"]["Ports"].get("18080/tcp") or []
        assert port_bindings and all(b["HostIp"] == "127.0.0.1" for b in port_bindings), port_bindings
        assert all(1024 <= int(b["HostPort"]) <= 65535 for b in port_bindings), port_bindings
        assert info["State"].get("OOMKilled") is False

        # Non-root identity, read-only rootfs, writable /data, binary healthcheck.
        res = docker_exec(d, cid, "/transfer", "-healthcheck", check=False)
        assert res.returncode == 0, (res.stdout, res.stderr)
        identity_script = (
            "set -e\n"
            'test "$(id -u):$(id -g)" = 65532:65532\n'
            'test "$(cat /proc/1/comm)" = transfer\n'
            "test -w /data\n"
            "test ! -e /data/lan-tls\n"
            "if touch /readonly-check 2>/dev/null; then exit 1; fi\n"
        )
        res = d.run(
            ["exec", "-i", cid, "/bin/sh"],
            timeout=60,
            check=False,
            input_text=identity_script,
        )
        assert res.returncode == 0, (res.stdout[-2000:], res.stderr[-2000:])
        # Dashboard is directly read-only output; capture it without a shell.
        res = docker_exec(d, cid, "/transfer", "--dashboard-once", check=False)
        dash_out = res.stdout
        assert res.returncode == 0, (dash_out[-2000:], res.stderr[-2000:])
        assert "TRANSFER.EXE" in dash_out and "e2ee-v1" in dash_out, dash_out
        assert "saved=" not in dash_out, dash_out

        # HTTP security headers and disabled admin on empty ADMIN_TOKEN.
        code, raw, headers = http_request(base, "GET", "/api/healthz")
        assert code == 200 and json.loads(raw)["version"] == VERSION
        assert headers.get("cache-control") == "no-store"
        assert "access-control-allow-origin" not in headers
        code, html, html_headers = http_request(base, "GET", "/")
        assert code == 200 and VERSION in html.decode("utf-8", errors="replace")
        assert "default-src 'self'" in html_headers.get("content-security-policy", "")
        assert html_headers.get("referrer-policy") == "no-referrer"
        code, raw, headers = http_request(
            base, "GET", "/api/healthz", headers={"Origin": "http://evil.example"}
        )
        assert code == 403
        for auth in [None, "Bearer anything"]:
            h = {"Authorization": auth} if auth else {}
            code, raw, _ = http_request(base, "GET", "/api/admin/uploads", headers=h)
            assert code == 403, (auth, code, raw)
            code, raw, _ = http_request(
                base, "POST", "/api/uploads", {"name": "rc4", "size": 1, "expiryDays": 7}
            )
            assert code == 400, "rc.4 create contract must be rejected"

        # Encrypted upload/download through recording loopback proxy.
        marker = f"RC5-DOCKER-PLAINTEXT-{uuid.uuid4().hex[:12]}".encode("ascii")
        plaintext = marker + b" original content sent only inside Web Crypto ciphertext."
        filename = f"docker-secret-{uuid.uuid4().hex[:8]}.txt"
        proxy = TrafficProxy("127.0.0.1", port)
        try:
            up = upload_encrypted(proxy.url, plaintext, filename)
            verify_download(proxy.url, up)
            traffic = proxy.captured()
            needles = [marker, filename.encode("ascii"), *secret_forms(up["secret"])]
            for needle in needles:
                assert needle not in traffic, "plaintext, filename or key appeared in Docker traffic"
        finally:
            proxy.stop()

        needles = [marker, filename.encode("ascii"), up["write_token"].encode(), *secret_forms(up["secret"])]
        docker_no_leak(d, cid, needles)
        res = d.run(
            ["exec", "-i", cid, "/bin/sh"],
            timeout=60,
            check=False,
            input_text="find /data/blobs -type f -size +0c | grep -q .\n",
        )
        assert res.returncode == 0, "no non-empty encrypted blob under /data/blobs"

        # Persistence across restart.
        d.run(["restart", cid], timeout=60)
        assert wait_health(base) == {"status": "ok", "version": VERSION}
        healthy = False
        for _ in range(80):
            info = json.loads(d.out(["inspect", cid]))[0]
            if info.get("State", {}).get("Health", {}).get("Status") == "healthy":
                healthy = True
                break
            time.sleep(0.25)
        assert healthy, "container not healthy after restart"
        verify_download(base, up)
        docker_no_leak(d, cid, needles)
        info = json.loads(d.out(["inspect", cid]))[0]
        assert info["State"].get("OOMKilled") is False
        c.ok("docker: bounded runtime, read-only/non-root, health/version, security headers")
        c.ok("docker: disabled admin, encrypted traffic/storage, restart persistence")

        # Old rc.4 volume refusal: container exits, DB byte-identical, no blobs/WAL.
        d.out(["volume", "create", old_vol])
        seed_dir = tmp / "docker-old-seed"
        old_db, old_hash = create_old_rc4_volume(seed_dir)
        d.run(
            [
                "run",
                "--rm",
                "-i",
                "--user",
                "0:0",
                "--entrypoint",
                "/bin/sh",
                "-v",
                f"{old_vol}:/data",
                "-v",
                f"{d.path(seed_dir)}:/seed:ro",
                tag,
            ],
            timeout=60,
            input_text="cp /seed/meta.sqlite /data/meta.sqlite && chown 65532:65532 /data/meta.sqlite && sync\n",
        )
        res = d.run(
            [
                "run",
                "--rm",
                "--name",
                cid_old,
                "--read-only",
                "--user",
                "65532:65532",
                "--security-opt",
                "no-new-privileges:true",
                "--cap-drop",
                "ALL",
                "--memory",
                "256m",
                "--memory-swap",
                "256m",
                "--pids-limit",
                "256",
                "-v",
                f"{old_vol}:/data",
                "-e",
                "ADMIN_TOKEN=",
                "-e",
                "LAN_HTTPS_URL=https://192.168.1.61:18443",
                tag,
            ],
            timeout=30,
            check=False,
        )
        old_container_started = True
        old_out = (res.stdout or "") + (res.stderr or "")
        assert res.returncode != 0, "container accepted old rc.4 volume"
        assert "fresh data directory" in old_out or "incompatible" in old_out, old_out
        res = d.run(
            [
                "run",
                "--rm",
                "-i",
                "--user",
                "0:0",
                "--entrypoint",
                "/bin/sh",
                "-v",
                f"{old_vol}:/data",
                tag,
            ],
            timeout=60,
            input_text=(
                "sha256sum /data/meta.sqlite\n"
                "if [ -e /data/blobs ]; then echo BLOBS_PRESENT; fi\n"
                "ls -A /data\n"
            ),
        )
        check_out = res.stdout
        assert old_hash in check_out, check_out
        assert "BLOBS_PRESENT" not in check_out, check_out
        for bad in ["meta.sqlite-wal", "meta.sqlite-shm", "lan-tls"]:
            assert bad not in check_out, check_out
        c.ok("docker: refuses old rc.4 volume byte-identically without side effects")
    finally:
        if container_started:
            d.run(["rm", "-f", cid], check=False, timeout=30)
        if old_container_started:
            d.run(["rm", "-f", cid_old], check=False, timeout=30)
        # Only remove our unique disposable volumes/tag.
        for v in (vol, old_vol):
            if v in (vol, old_vol):
                d.run(["volume", "rm", "-f", v], check=False, timeout=30)
        d.run(["rmi", "-f", tag], check=False, timeout=60)


def main() -> int:
    mode = "auto"
    for arg in sys.argv[1:]:
        if arg == "--no-docker":
            mode = "no"
        elif arg == "--docker":
            mode = "yes"
        else:
            print(f"unknown argument: {arg}", file=sys.stderr)
            return 2
    c = Checks()
    check_static(c)
    if c.failures:
        print(f"\nSTATIC CHECK FAILED: {len(c.failures)} problem(s) (old or incomplete rc.5 configuration)")
        return 1

    tmp_dir = tempfile.TemporaryDirectory(prefix="rc5-release-")
    tmp = Path(tmp_dir.name)
    try:
        exe_name = "transfer.exe" if os.name == "nt" else "transfer"
        exe = tmp / exe_name
        env = os.environ.copy()
        env["CGO_ENABLED"] = "0"
        build = subprocess.run(
            ["go", "build", "-trimpath", "-ldflags", "-s -w", "-o", str(exe), "."],
            cwd=str(ROOT),
            env=env,
            capture_output=True,
            text=True,
            timeout=300,
        )
        if build.returncode != 0:
            print("FAIL: go build failed")
            print(build.stdout)
            print(build.stderr)
            return 1
        c.ok(f"local build: default version {VERSION}")
        try:
            check_local_runtime(c, exe, tmp)
        except Exception as exc:
            c.failures.append(f"local runtime: {exc}")
            print("FAIL: local runtime:", exc)

        backend = None
        if mode != "no":
            backend = find_docker()
        if backend is not None:
            try:
                check_compose_config(backend, c)
            except Exception as exc:
                c.failures.append(f"compose config: {exc}")
                print("FAIL: compose config:", exc)
            try:
                check_docker_runtime(backend, c, tmp)
            except Exception as exc:
                c.failures.append(f"docker runtime: {exc}")
                print("FAIL: docker runtime:", exc)
        elif mode == "yes":
            c.failures.append("docker requested but no Docker daemon was found")
            print("FAIL: docker requested but no Docker daemon was found")
        else:
            print("skip docker runtime: no local Docker daemon found (use --docker to require it)")
    finally:
        tmp_dir.cleanup()

    if c.failures:
        print(f"\nRC5 RELEASE CHECKS FAILED: {len(c.failures)} problem(s)")
        return 1
    print("\nRC5 RELEASE CHECKS OK")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
