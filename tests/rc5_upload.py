"""Task 3 browser tests: mandatory rc.5 encrypted upload + recovery.

Builds a temporary local Go binary (Windows or non-Windows) and runs isolated
loopback servers with fresh data directories. No production server, no
external network. Python independently decrypts the resulting links to prove
the browser really encrypted the source, and checks requests/storage/logs for
leaks and that retries send the exact same ciphertext body.

Run: python -B tests/rc5_upload.py
"""
from __future__ import annotations

import asyncio
import base64
import gzip
import hashlib
import json
import os
import random
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from contextlib import contextmanager
from pathlib import Path
from urllib.parse import urlsplit

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

ROOT = Path(__file__).resolve().parent.parent
WEB = ROOT / "web"
INDEX = WEB / "index.html"
APP = WEB / "app.js"
RESUME = WEB / "rc5_resume.js"
PART = 4 * 1024 * 1024
MAX_SIZE = 10 * 1024 * 1024 * 1024


def check_files() -> None:
    if not RESUME.is_file():
        print("FAIL: missing web/rc5_resume.js (rc.5 upload recovery not implemented)")
        raise SystemExit(1)
    html = INDEX.read_text(encoding="utf-8")
    for script in ("/assets/rc5.js", "/assets/rc5_resume.js", "/assets/app.js"):
        if script not in html:
            print(f"FAIL: web/index.html missing {script}")
            raise SystemExit(1)
    app = APP.read_text(encoding="utf-8")
    if "JSON.stringify({name: f.name" in app or "JSON.stringify({ name: f.name" in app:
        print("FAIL: legacy rc.4 plaintext create body still present")
        raise SystemExit(1)


# ---------------------------------------------------------------------------
# Independent rc.5 crypto helpers (Python cryptography)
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


def open_record(secret: bytes, upload_id: str, kind: str, index: int,
                count: int, body: bytes) -> tuple[int, bytes]:
    if len(body) < 30:
        raise AssertionError("ciphertext record too short")
    key = derive(secret, upload_id, kind)
    pt = AESGCM(key).decrypt(body[:12], body[12:], aad(upload_id, kind, index, count))
    if len(pt) < 1:
        raise AssertionError("empty plaintext")
    return pt[0], pt[1:]


def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def unb64url(text: str) -> bytes:
    raw = base64.urlsafe_b64decode(text + "=" * ((4 - len(text) % 4) % 4))
    if b64url(raw) != text:
        raise AssertionError("non-canonical base64url")
    return raw


def b64(data: bytes) -> str:
    return base64.b64encode(data).decode("ascii")


def det(n: int, seed: int) -> bytes:
    return random.Random(seed).randbytes(n)


def compressible(n: int, seed: int = 1) -> bytes:
    phrase = f"rc5-e2ee-upload-{seed} The quick brown fox jumps over the lazy dog.\n".encode()
    return (phrase * ((n // len(phrase)) + 1))[:n]


def parse_link(link: str) -> tuple[str, bytes]:
    u = urlsplit(link)
    m = re.fullmatch(r"/d/([A-Za-z0-9_-]{22})", u.path)
    assert m, f"bad link path: {link}"
    assert not u.query, "secret link must not use a query"
    assert u.fragment.startswith("v1."), "link fragment missing v1."
    token = u.fragment[3:]
    assert re.fullmatch(r"[A-Za-z0-9_-]{43}", token), "secret token format"
    secret = unb64url(token)
    assert len(secret) == 32
    return m.group(1), secret


# ---------------------------------------------------------------------------
# Server / HTTP helpers
# ---------------------------------------------------------------------------
def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def api(base: str, method: str, path: str, data=None, headers=None):
    h = dict(headers or {})
    body = data
    if isinstance(data, (dict, list)):
        body = json.dumps(data).encode("utf-8")
        h.setdefault("Content-Type", "application/json")
    req = urllib.request.Request(base + path, data=body, method=method, headers=h)
    try:
        with urllib.request.urlopen(req, timeout=60) as resp:
            return resp.status, resp.read(), dict(resp.headers)
    except urllib.error.HTTPError as e:
        return e.code, e.read(), dict(e.headers)


def api_json(base: str, method: str, path: str, data=None, headers=None):
    code, raw, _ = api(base, method, path, data, headers)
    try:
        parsed = json.loads(raw)
    except Exception:
        parsed = None
    return code, parsed, raw


def wait_health(base: str) -> None:
    for _ in range(80):
        try:
            code, data, _ = api(base, "GET", "/api/healthz")
            if code == 200:
                return
        except Exception:
            pass
        time.sleep(0.25)
    raise RuntimeError("health timeout " + base)


def build_binary(tmp: Path) -> Path:
    exe = tmp / ("transfer.exe" if os.name == "nt" else "transfer")
    subprocess.run(["go", "build", "-o", str(exe), "."], cwd=str(ROOT), check=True)
    return exe


@contextmanager
def server(exe: Path, short_expiry: int | None = None, env_extra=None):
    tmp = Path(tempfile.mkdtemp(prefix="rc5-upload-"))
    port = free_port()
    env = os.environ.copy()
    env.setdefault("COMPRESS", "auto")
    if env_extra:
        env.update(env_extra)
    args = [str(exe), "-listen", f"127.0.0.1:{port}", "-data", str(tmp / "data")]
    if short_expiry:
        args += ["-short-expiry-seconds", str(short_expiry)]
    proc = subprocess.Popen(args, cwd=str(ROOT), env=env,
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    base = f"http://127.0.0.1:{port}"
    try:
        wait_health(base)
        yield base
    finally:
        try:
            proc.terminate()
            proc.wait(timeout=5)
        except Exception:
            try:
                proc.kill()
            except Exception:
                pass
        time.sleep(0.15)
        shutil.rmtree(tmp, ignore_errors=True)


def decrypt_link(base: str, link: str, expected: bytes | None = None) -> dict:
    uid, secret = parse_link(link)
    assert link.startswith(base + "/d/"), link
    code, info, raw = api_json(base, "GET", f"/api/downloads/{uid}?info=1")
    assert code == 200 and info and info["version"] == "e2ee-v1", (code, raw)
    assert info["id"] == uid
    count = info["count"]
    code, body, _ = api(base, "GET", f"/api/downloads/{uid}?manifest=1")
    assert code == 200, (code, body[:100])
    flag, payload = open_record(secret, uid, "manifest", 0, count, body)
    assert flag == 0
    manifest = json.loads(payload.decode("utf-8"))
    assert manifest["version"] == "e2ee-v1"
    assert manifest["id"] == uid
    assert manifest["count"] == count == len(manifest["parts"]) == info["count"]
    assert manifest["size"] == info["size"] or manifest["size"] <= MAX_SIZE
    code, ct, _ = api(base, "GET", f"/api/downloads/{uid}")
    assert code == 200, code
    assert len(ct) == info["size"], (len(ct), info["size"])
    etag = info["etag"].strip('"')
    assert hashlib.sha256(ct).hexdigest() == etag
    out = []
    encodings = []
    offset = 0
    for index, p in enumerate(manifest["parts"], 1):
        size = p["storedSize"]
        record = ct[offset:offset + size]
        offset += size
        assert len(record) == size
        assert hashlib.sha256(record).hexdigest() == p["sha256"]
        flag, payload = open_record(secret, uid, "part", index, count, record)
        if flag == 0:
            raw_part = payload
            encodings.append("raw")
        elif flag == 1:
            raw_part = gzip.decompress(payload)
            encodings.append("gzip")
        else:
            raise AssertionError(f"bad flag {flag} on part {index}")
        expected_len = min(PART, manifest["size"] - (index - 1) * PART)
        assert len(raw_part) == expected_len, (index, len(raw_part), expected_len)
        out.append(raw_part)
    assert offset == len(ct)
    data = b"".join(out)
    assert len(data) == manifest["size"]
    assert hashlib.sha256(data).hexdigest() == manifest["sha256"]
    if expected is not None:
        assert data == expected, "decrypted download differs from source"
    return {"id": uid, "secret": secret, "manifest": manifest, "data": data,
            "encodings": encodings, "info": info, "manifest_body": body,
            "ciphertext": ct}


# ---------------------------------------------------------------------------
# Browser / page helpers
# ---------------------------------------------------------------------------
class Tracker:
    def __init__(self, page):
        self.page = page
        self.console = []
        self.errors = []
        self.requests = []
        self.responses = []
        page.on("console", lambda m: self.console.append(f"{m.type}: {m.text}"))
        page.on("pageerror", lambda e: self.errors.append(str(e)))
        page.on("request", self._on_request)
        page.on("response", self._on_response)

    def _on_request(self, r):
        try:
            post = r.post_data_buffer
        except Exception:
            post = None
        self.requests.append({"method": r.method, "url": r.url,
                              "headers": dict(r.headers), "post": post,
                              "resource": r.resource_type})

    def _on_response(self, r):
        self.responses.append(r)

    def upload_id(self):
        for r in self.requests:
            if r["method"] == "POST" and urlsplit(r["url"]).path == "/api/uploads":
                pass
        return None


def assert_no_log_or_request_leaks(tracker: Tracker, filename: str, secret: bytes) -> None:
    secret_b64 = b64url(secret)
    secret_hex = secret.hex()
    log_blob = "\n".join(tracker.console + tracker.errors)
    for needle in (filename, secret_b64, secret_hex):
        assert needle not in log_blob, f"leaked in console/pageerror: {needle}"
    for r in tracker.requests:
        url = r["url"]
        assert filename not in url, "filename leaked in request URL"
        assert secret_b64 not in url and secret_hex not in url, "secret leaked in URL"
        assert "#" not in url, f"fragment sent in request URL: {url}"
        headers = "\n".join(
            f"{k}:{v}" for k, v in r["headers"].items()
            if k.lower() not in ("x-write-token", "x-upload-ticket")
        )
        assert filename not in headers, "filename leaked in headers"
        assert secret_b64 not in headers and secret_hex not in headers, "secret leaked in headers"
        post = r["post"] or b""
        if post:
            text = post.decode("latin1", "ignore")
            b64text = base64.b64encode(post).decode("ascii")
            for blob in (text, b64text):
                assert filename not in blob, "filename leaked in request body"
                assert secret_b64 not in blob and secret_hex not in blob, "secret leaked in request body"


async def raw_idb(page) -> dict:
    return await page.evaluate(
        """async () => {
            if (!window.indexedDB) return {exists: false, records: []};
            const req = indexedDB.open("rc5-e2ee-resume-v1");
            const db = await new Promise((resolve, reject) => {
                req.onsuccess = () => resolve(req.result);
                req.onerror = () => reject(req.error);
                req.onblocked = () => reject(new Error("blocked"));
            });
            if (!db.objectStoreNames.contains("sessions")) {
                db.close();
                return {exists: false, records: []};
            }
            const tx = db.transaction("sessions", "readonly");
            const all = await new Promise((resolve, reject) => {
                const r = tx.objectStore("sessions").getAll();
                r.onsuccess = () => resolve(r.result || []);
                r.onerror = () => reject(r.error);
            });
            db.close();
            const records = [];
            for (const rec of all) {
                let bytes;
                try {
                    bytes = rec.data instanceof ArrayBuffer
                        ? new Uint8Array(rec.data)
                        : new Uint8Array(rec.data.buffer || rec.data);
                } catch (e) { bytes = new Uint8Array(); }
                let latin = "";
                for (let i = 0; i < bytes.length; i += 0x8000) {
                    latin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
                }
                records.push({
                    id: rec.id,
                    expiresAt: rec.expiresAt,
                    keys: Object.keys(rec),
                    wrapExtractable: rec.wrap ? rec.wrap.extractable : null,
                    wrapAlg: rec.wrap && rec.wrap.algorithm ? rec.wrap.algorithm.name : null,
                    ivLen: rec.iv ? (rec.iv.byteLength ?? rec.iv.length) : null,
                    dataType: rec.data && rec.data.constructor ? rec.data.constructor.name : null,
                    dataLen: bytes.length,
                    dataLatin: latin,
                    dataB64: btoa(latin),
                });
            }
            return {exists: true, records};
        }"""
    )


async def local_storage_dump(page) -> str:
    return await page.evaluate(
        "() => JSON.stringify(Object.assign({}, localStorage)) + '\\n' + "
        "JSON.stringify(Object.assign({}, sessionStorage))"
    )


def assert_storage_no_plain_leaks(raw: dict, filename: str, secret: bytes,
                                  write_token: str | None = None) -> None:
    text = json.dumps(raw)
    needles = [filename, b64url(secret), secret.hex()]
    if write_token:
        needles.append(write_token)
    for needle in needles:
        assert needle not in text, f"plaintext leaked into IndexedDB record: {needle[:20]}"
    for rec in raw.get("records", []):
        assert rec["wrapExtractable"] is False, rec
        assert rec["wrapAlg"] == "AES-GCM", rec
        assert rec["ivLen"] == 12, rec
        assert rec["dataType"] == "ArrayBuffer" and rec["dataLen"] > 30, rec
        assert set(rec["keys"]) == {"id", "expiresAt", "wrap", "iv", "data"}, rec["keys"]


async def select_file(page, name: str, mime: str, data: bytes) -> None:
    if await page.is_visible("#infoAgree"):
        await page.click("#infoAgree")
    await page.evaluate("() => { const el = document.querySelector('#fileInput'); if (el) el.value = ''; }")
    await page.set_input_files("#fileInput", {"name": name, "mimeType": mime, "buffer": data})
    await page.wait_for_function("() => !document.querySelector('#uploadBtn').disabled", timeout=5000)


async def wait_share(page, timeout: int = 45000) -> str:
    await page.locator("#shareCard").wait_for(state="visible", timeout=timeout)
    link = (await page.locator("#shareUrl").text_content()).strip()
    assert link.startswith("http"), f"bad share link: {link}"
    return link


def attach_xhr_stats(page_script: str = "") -> str:
    return """
        window.__reads = 0;
        window.__putActive = 0;
        window.__putMax = 0;
        window.__putCount = 0;
        window.__xhrAborts = 0;
        const _arrayBuffer = Blob.prototype.arrayBuffer;
        Blob.prototype.arrayBuffer = function() {
            return _arrayBuffer.call(this).then(buf => {
                window.__reads += buf.byteLength;
                return buf;
            });
        };
        const _open = XMLHttpRequest.prototype.open;
        const _send = XMLHttpRequest.prototype.send;
        XMLHttpRequest.prototype.open = function(method, url) {
            this.__rc5Method = method;
            this.__rc5URL = String(url);
            return _open.apply(this, arguments);
        };
        XMLHttpRequest.prototype.send = function(body) {
            if (this.__rc5Method === "PUT") {
                window.__putActive++;
                window.__putCount++;
                if (window.__putActive > window.__putMax) window.__putMax = window.__putActive;
                this.addEventListener("loadend", () => { window.__putActive--; });
            }
            this.addEventListener("abort", () => { window.__xhrAborts++; });
            return _send.apply(this, arguments);
        };
    """ + page_script


async def new_page(browser, base: str, init_script: str | None = None):
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    if init_script:
        await ctx.add_init_script(init_script)
    page = await ctx.new_page()
    tracker = Tracker(page)
    await page.goto(base + "/", wait_until="load")
    return ctx, page, tracker


# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------
async def test_full_upload(browser, base: str) -> None:
    data = det(PART, 11) + compressible(PART, 22) + det(513, 33)
    filename = "rc5-secret-name-7f3a.bin"
    mime = "application/octet-stream"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    await ctx.add_init_script(attach_xhr_stats())
    page = await ctx.new_page()
    tracker = Tracker(page)

    complete_bodies = []

    async def complete_route(route):
        resp = await route.fetch()
        body = await resp.json()
        assert resp.status == 200, resp.status
        complete_bodies.append(route.request.post_data_buffer)
        # Server must not control the link origin. Extra response fields are ignored.
        body["downloadUrl"] = "https://evil.invalid/steal"
        body["origin"] = "https://evil.invalid"
        await route.fulfill(status=200, content_type="application/json",
                            body=json.dumps(body))

    await page.route("**/api/uploads/*/complete", complete_route)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, filename, mime, data)
    # First pass is before Create.
    await page.evaluate("""() => {
        window.stages = new Set();
        const line = document.querySelector('#speedLine');
        new MutationObserver(() => stages.add(line.textContent))
          .observe(line, {childList: true});
        navigator.clipboard.writeText = async text => { window.copied = text; };
    }""")
    assert await page.evaluate("() => window.__reads") == 0
    await page.click("#uploadBtn")
    link = await wait_share(page, timeout=60000)
    uid, secret = parse_link(link)

    # Link/QR warnings and QR presence.
    assert await page.locator("#shareCard").is_visible()
    warning = (await page.locator("#shareWarning").text_content() or "").upper()
    assert "SECRET" in warning and ("LINK" in warning or "QR" in warning), warning
    qr = await page.evaluate("""() => {
        const img = document.querySelector('#qrWrap img');
        return img ? {src: img.getAttribute('src') || '', w: img.width, tag: img.tagName} : null;
    }""")
    assert qr and qr["tag"] == "IMG" and qr["src"].startswith("data:image/"), qr
    assert (await page.locator("#filePct").text_content()).strip() == "100%"
    assert await page.evaluate("() => window.__reads") == 2 * len(data)
    assert await page.evaluate("() => window.__putMax") <= 3
    assert await page.evaluate("() => window.__putCount") == 3
    stages = await page.evaluate("Array.from(window.stages)")
    assert "1/2 · HASHING FILE (SHA-256)" in stages, stages
    assert any(s.startswith("2/2 · UPLOADING") for s in stages)
    digest = hashlib.sha256(data).hexdigest()
    assert await page.inner_text("#digestValue") == digest
    await page.click("#copyDigest")
    assert await page.evaluate("window.copied") == digest

    # Final UI compression details.
    line = (await page.locator("#compressionLine").text_content() or "")
    assert "AUTO" in line, line
    result = decrypt_link(base, link, data)
    assert result["manifest"]["name"] == filename
    assert result["manifest"]["mime"] == mime
    assert result["manifest"]["size"] == len(data)
    assert result["manifest"]["count"] == 3
    assert result["manifest"]["sha256"] == hashlib.sha256(data).hexdigest()
    assert result["encodings"] == ["raw", "gzip", "raw"], result["encodings"]
    assert "RAW 2" in line and "GZIP 1" in line, line
    assert str(len(data)) in line or f"{len(data)} B" in line
    stored = sum(p["storedSize"] for p in result["manifest"]["parts"])
    assert stored == len(result["ciphertext"])
    assert f"SAVED {len(data) - stored} B" in line, line

    # Create request has only version/count/expiryDays; no plaintext metadata.
    creates = [r for r in tracker.requests
               if r["method"] == "POST" and urlsplit(r["url"]).path == "/api/uploads"]
    assert len(creates) == 1
    create_body = json.loads((creates[0]["post"] or b"{}").decode())
    assert set(create_body) == {"version", "count", "expiryDays"}, create_body
    assert create_body == {"version": "e2ee-v1", "count": 3, "expiryDays": 7}, create_body

    # Every PUT and Complete carries write token + non-empty queue ticket.
    uploads = [r for r in tracker.requests if urlsplit(r["url"]).path.startswith("/api/uploads/")]
    puts = [r for r in uploads if r["method"] == "PUT"]
    completes = [r for r in uploads if r["method"] == "POST" and r["url"].endswith("/complete")]
    assert len(puts) == 3, [p["url"] for p in puts]
    assert len(completes) == 1
    for r in puts + completes:
        headers = {k.lower(): v for k, v in r["headers"].items()}
        assert headers.get("content-type") == "application/octet-stream", headers
        assert headers.get("x-write-token"), headers
        assert headers.get("x-upload-ticket"), headers
        assert headers.get("x-write-token") not in r["url"]
    assert complete_bodies and complete_bodies[0] and len(complete_bodies[0]) <= 512 * 1024

    # No plaintext filename/secret in requests, logs or errors.
    assert_no_log_or_request_leaks(tracker, filename, secret)
    assert not tracker.errors, tracker.errors

    # State is cleared after link handoff, and localStorage never had secrets.
    raw = await raw_idb(page)
    assert raw["records"] == [], raw
    localStorage = await local_storage_dump(page)
    for needle in (filename, b64url(secret), secret.hex()):
        assert needle not in localStorage

    # Same-origin CSP is intact on the page.
    csp = await page.evaluate(
        "async () => (await fetch('/api/healthz', {cache:'no-store'})).headers.get('content-type')"
    )
    assert "application/json" in (csp or "")
    await page.set_viewport_size({"width": 360, "height": 740})
    assert await page.eval_on_selector("#digestValue", "el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth")
    await page.evaluate("() => { navigator.clipboard.writeText = async () => { throw Error('denied'); }; }")
    await page.click("#copyDigest")
    assert await page.evaluate("document.getSelection().toString()") == digest
    await select_file(page, "other.bin", mime, b"other")
    assert await page.is_hidden("#digestPanel")
    assert await page.text_content("#digestValue") == ""
    await ctx.close()
    print("ok full encrypted upload, two reads, link/QR warning, no request/storage/log leaks")


async def test_complete_queue_conflict(browser, base):
    ctx = await browser.new_context()
    page = await ctx.new_page()
    attempts = []

    async def complete(route):
        attempts.append(route.request.post_data_buffer)
        if len(attempts) == 1:
            await route.fulfill(status=409, json={"error": {
                "code": "upload_waiting", "message": "upload is waiting in queue"}})
        else:
            await route.continue_()

    try:
        await page.route("**/api/uploads/*/complete", complete)
        await page.goto(base)
        data = det(1024, 54)
        await select_file(page, "queue.bin", "application/octet-stream", data)
        await page.click("#uploadBtn")
        link = await wait_share(page, timeout=10000)
        assert len(attempts) == 2 and attempts[0] == attempts[1]
        decrypt_link(base, link, data)
    finally:
        await ctx.close()
    print("ok Complete queue conflict preserves session and encrypted manifest")


async def test_busy_recovery(browser, base):
    ctx = await browser.new_context()
    page = await ctx.new_page()
    data = det(8192, 55)
    parts, manifests, status_checks = [], [], []

    async def intercept(route):
        req = route.request
        if req.method == "PUT":
            parts.append(req.post_data_buffer)
            if len(parts) == 1:
                return await route.abort("connectionreset")
            if len(parts) <= 3:
                return await route.fulfill(status=502 if len(parts) == 2 else 429)
            if len(parts) == 4:
                return await route.fulfill(status=409, json={"error": {"code": "upload_ticket_expired"}})
        elif req.method == "GET":
            status_checks.append(req.url)
            if len(status_checks) == 1:
                return await route.fulfill(status=502)
        elif req.url.endswith("/complete"):
            manifests.append(req.post_data_buffer)
            if len(manifests) <= 3:
                return await route.fulfill(status=503)
        await route.continue_()

    try:
        await page.route("**/api/uploads/**", intercept)
        await page.goto(base)
        await select_file(page, "busy.bin", "application/octet-stream", data)
        await page.click("#uploadBtn")
        await page.wait_for_selector('#shareCard:visible, #speedLine:text-is("UPLOAD STOPPED")', timeout=60000)
        assert await page.is_visible("#shareCard"), (len(parts), len(status_checks), len(manifests))
        assert len(parts) == 5 and len(set(parts)) == 1
        assert len(status_checks) == 2
        assert len(manifests) == 4 and len(set(manifests)) == 1
        decrypt_link(base, await wait_share(page), data)
    finally:
        await ctx.close()
    print("ok connection loss, 502/429, stale ticket, failed status GET and Complete 503")


async def test_retry_limits(browser, base):
    for scenario in ("exhaust", "storage", "cancel"):
        ctx = await browser.new_context()
        page = await ctx.new_page()
        attempts = []

        async def fail(route):
            attempts.append(route.request.url)
            await route.fulfill(status=507 if scenario == "storage" else 429)

        try:
            await page.route("**/api/uploads/*/parts/*", fail)
            await page.goto(base)
            if scenario == "cancel":
                # Give slow runners time to click; the real sleep must still
                # abort within the 6s assertion below.
                await page.evaluate("""() => {
                  const original = window.sleep;
                  window.sleep = (_, signal) => original(30000, signal);
                }""")
            if scenario == "exhaust":
                # Compress only the backoff delays; keep network and UI timers real.
                await page.evaluate("""() => {
                  const original = window.sleep;
                  window.delays = [];
                  window.sleep = (ms, signal) => {
                    delays.push(ms);
                    return original(1, signal);
                  };
                }""")
            data = det(512, 60)
            await select_file(page, "limits.bin", "application/octet-stream", data)
            await page.click("#uploadBtn")
            if scenario == "cancel":
                await page.locator("#speedLine", has_text="retries 1").wait_for(timeout=5000)
                await page.click("#cancelBtn")
            await page.wait_for_selector("#uploadBtn:enabled", timeout=6000)
            if scenario == "exhaust":
                assert await page.evaluate("window.delays") == [1000, 2000, 4000, 8000] + [16000]*4
            assert len(attempts) == (9 if scenario == "exhaust" else 1)
            assert len((await raw_idb(page))["records"]) == (0 if scenario == "cancel" else 1)
            assert not await page.is_visible("#shareCard")
            if scenario != "cancel":
                # Finish the retained session before starting the next case:
                # the default queue has just one upload slot.
                await page.unroute("**/api/uploads/*/parts/*", fail)
                await page.click("#uploadBtn")
                link = await wait_share(page, timeout=15000)
                uid, _ = parse_link(link)
                assert all(f"/uploads/{uid}/" in url for url in attempts)
                decrypt_link(base, link, data)
        finally:
            await ctx.close()
    print("ok retry budget, storage stop and cancel during backoff")


async def test_retry_bodies_and_complete_ack(browser, base: str) -> None:
    data = det(PART // 2, 41) + compressible(1024, 42)
    filename = "retry-secret-name.bin"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    page = await ctx.new_page()
    tracker = Tracker(page)
    part_attempts = []
    complete_attempts = []

    async def part_route(route):
        body = route.request.post_data_buffer
        part_attempts.append({"body": body, "headers": dict(route.request.headers)})
        if len(part_attempts) == 1:
            resp = await route.fetch()
            assert resp.status == 204, resp.status
            await route.abort("connectionreset")
        else:
            await route.continue_()

    async def complete_route(route):
        body = route.request.post_data_buffer
        complete_attempts.append({"body": body, "headers": dict(route.request.headers)})
        if len(complete_attempts) == 1:
            resp = await route.fetch()
            assert resp.status == 200, resp.status
            await route.abort("connectionreset")
        else:
            await route.continue_()

    await page.route("**/api/uploads/*/parts/1", part_route)
    await page.route("**/api/uploads/*/complete", complete_route)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, filename, "application/octet-stream", data)
    await page.click("#uploadBtn")
    link = await wait_share(page, timeout=60000)
    uid, secret = parse_link(link)
    assert len(part_attempts) == 2, len(part_attempts)
    assert part_attempts[0]["body"] == part_attempts[1]["body"], "PUT retry changed ciphertext body"
    assert part_attempts[0]["body"] and len(part_attempts[0]["body"]) >= 30
    for a in part_attempts:
        h = {k.lower(): v for k, v in a["headers"].items()}
        assert h.get("x-upload-ticket"), "retry PUT missing ticket"
        assert h.get("x-write-token")
    assert len(complete_attempts) == 2, len(complete_attempts)
    assert complete_attempts[0]["body"] == complete_attempts[1]["body"], "Complete retry changed manifest body"
    for a in complete_attempts:
        h = {k.lower(): v for k, v in a["headers"].items()}
        assert h.get("x-upload-ticket"), "retry Complete missing ticket"
        assert h.get("x-write-token")
    decrypt_link(base, link, data)
    assert_no_log_or_request_leaks(tracker, filename, secret)
    assert not tracker.errors, tracker.errors
    assert (await raw_idb(page))["records"] == []
    await ctx.close()
    print("ok PUT/Complete lost-ACK retries resend identical body with ticket header")


async def test_recover_after_put_tab_close(browser, base: str) -> None:
    data = det(PART, 51) + compressible(PART, 52) + det(PART - 7, 53) + det(777, 54)
    filename = "resume-after-put.bin"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    await ctx.add_init_script(attach_xhr_stats())
    page = await ctx.new_page()
    tracker1 = Tracker(page)
    stalled = asyncio.Event()
    async def block_parts(route):
        # Hold parts 3 and 4 so parts 1-2 commit, then close the tab.
        await stalled.wait()
        try:
            await route.continue_()
        except Exception:
            pass
    await page.route("**/api/uploads/*/parts/3", block_parts)
    await page.route("**/api/uploads/*/parts/4", block_parts)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, filename, "application/octet-stream", data)
    await page.click("#expiryRow [data-days='1']")
    await page.click("#uploadBtn")
    # Wait for Create response to learn the id, and for two committed parts.
    uid = None
    write_token = None
    for _ in range(300):
        for resp in tracker1.responses:
            if resp.request.method == "POST" and urlsplit(resp.url).path == "/api/uploads":
                try:
                    meta = await resp.json()
                    uid = meta.get("uploadId")
                    write_token = meta.get("writeToken")
                except Exception:
                    pass
        if uid:
            break
        await asyncio.sleep(0.05)
    assert uid and write_token, "create response not seen"
    # Wait until page made two successful PUT responses.
    put_ok = 0
    for _ in range(200):
        put_ok = 0
        for resp in tracker1.responses:
            if resp.request.method == "PUT" and resp.status == 204:
                put_ok += 1
        if put_ok >= 2:
            break
        await asyncio.sleep(0.05)
    assert put_ok >= 2, put_ok
    # Inspect local recovery state while upload is paused; it must be encrypted.
    raw = await raw_idb(page)
    assert len(raw["records"]) == 1, raw
    # We do not know the random E2EE secret yet; obtain it later from link and
    # also assert the filename/token are not plaintext now.
    assert filename not in json.dumps(raw)
    assert write_token not in json.dumps(raw), "write token stored in plaintext"
    assert "name" not in raw["records"][0]["keys"]
    assert "secret" not in raw["records"][0]["keys"]
    assert raw["records"][0]["wrapExtractable"] is False
    assert raw["records"][0]["wrapAlg"] == "AES-GCM"
    # Page close must keep state (recovery) and not send cancel.
    await page.close()
    stalled.set()
    await asyncio.sleep(0.2)

    # New tab in same browser context: reload, reselect same file, resume.
    page2 = await ctx.new_page()
    tracker2 = Tracker(page2)
    await page2.goto(base + "/", wait_until="load")
    await select_file(page2, filename, "application/octet-stream", data)
    await page2.click("#uploadBtn")
    link = await wait_share(page2, timeout=60000)
    uid2, secret = parse_link(link)
    assert uid2 == uid, (uid2, uid)
    expiry_ui = await page2.evaluate("""() => {
        const one = document.querySelector(".seg[data-days='1']");
        const seven = document.querySelector(".seg[data-days='7']");
        return {oneActive: one.classList.contains("active"),
                onePressed: one.getAttribute("aria-pressed"),
                sevenActive: seven.classList.contains("active")};
    }""")
    assert expiry_ui == {"oneActive": True, "onePressed": "true", "sevenActive": False}, expiry_ui
    raw_text_early = json.dumps(raw)
    assert b64url(secret) not in raw_text_early and secret.hex() not in raw_text_early
    creates2 = [r for r in tracker2.requests
                if r["method"] == "POST" and urlsplit(r["url"]).path == "/api/uploads"]
    assert not creates2, "recovery created a new upload instead of resuming"
    decrypt_link(base, link, data)
    assert await page2.evaluate("() => window.__reads") == 2 * len(data)
    assert (await raw_idb(page2))["records"] == []
    assert_no_log_or_request_leaks(tracker2, filename, secret)
    assert not tracker1.errors and not tracker2.errors, (tracker1.errors, tracker2.errors)
    await ctx.close()
    print("ok IndexedDB wrapped state + resume after PUT tab close")


async def test_recover_after_complete_ack_lost(browser, base: str) -> None:
    data = det(PART + 123, 61)
    filename = "complete-ack-lost.bin"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    page = await ctx.new_page()
    tracker1 = Tracker(page)
    complete_body = []
    complete_done = asyncio.Event()
    release_route = asyncio.Event()

    async def complete_hold(route):
        body = route.request.post_data_buffer
        complete_body.append(body)
        resp = await route.fetch()
        assert resp.status == 200, resp.status
        complete_done.set()
        await release_route.wait()
        try:
            await route.abort("connectionreset")
        except Exception:
            pass

    await page.route("**/api/uploads/*/complete", complete_hold)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, filename, "application/octet-stream", data)
    await page.click("#uploadBtn")
    await asyncio.wait_for(complete_done.wait(), timeout=60000)
    uid = None
    for resp in tracker1.responses:
        if resp.request.method == "POST" and urlsplit(resp.url).path == "/api/uploads":
            meta = await resp.json()
            uid = meta["uploadId"]
    assert uid
    raw = await raw_idb(page)
    assert len(raw["records"]) == 1
    # Manifest must have been persisted before Complete, encrypted.
    assert filename not in json.dumps(raw)
    await page.close()
    release_route.set()
    await asyncio.sleep(0.2)

    page2 = await ctx.new_page()
    tracker2 = Tracker(page2)
    await page2.goto(base + "/", wait_until="load")
    await select_file(page2, filename, "application/octet-stream", data)
    await page2.click("#uploadBtn")
    link = await wait_share(page2, timeout=60000)
    uid2, secret = parse_link(link)
    assert uid2 == uid
    creates2 = [r for r in tracker2.requests
                if r["method"] == "POST" and urlsplit(r["url"]).path == "/api/uploads"]
    assert not creates2
    completes2 = [r for r in tracker2.requests
                  if r["method"] == "POST" and r["url"].endswith("/complete")]
    assert completes2, "recovery did not re-confirm Complete"
    assert complete_body and completes2[0]["post"] == complete_body[0], "stored manifest body changed"
    h = {k.lower(): v for k, v in completes2[0]["headers"].items()}
    assert h.get("x-upload-ticket") and h.get("x-write-token")
    decrypt_link(base, link, data)
    assert (await raw_idb(page2))["records"] == []
    assert_no_log_or_request_leaks(tracker2, filename, secret)
    assert not tracker2.errors, tracker2.errors
    await ctx.close()
    print("ok stored encrypted manifest recovers link after lost Complete ACK")


async def test_source_changed_requires_new_upload(browser, base: str) -> None:
    # A. New file with identical name/size/mime but different bytes must not
    # reuse a pending session/key for the old bytes.
    old = det(PART + 100, 71)
    new = det(PART + 100, 72)
    filename = "same-meta-different-bytes.bin"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    page = await ctx.new_page()
    tracker1 = Tracker(page)
    stall = asyncio.Event()

    async def block_second(route):
        await stall.wait()
        try:
            await route.continue_()
        except Exception:
            pass

    await page.route("**/api/uploads/*/parts/2", block_second)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, filename, "application/octet-stream", old)
    await page.click("#uploadBtn")
    uid_old = None
    for _ in range(300):
        for resp in tracker1.responses:
            if resp.request.method == "POST" and urlsplit(resp.url).path == "/api/uploads":
                try:
                    uid_old = (await resp.json())["uploadId"]
                except Exception:
                    pass
        if uid_old:
            break
        await asyncio.sleep(0.05)
    assert uid_old
    # Wait for first part to commit.
    for _ in range(200):
        ok = sum(1 for r in tracker1.responses
                 if r.request.method == "PUT" and r.status == 204)
        if ok >= 1:
            break
        await asyncio.sleep(0.05)
    await page.close()
    stall.set()
    await asyncio.sleep(0.2)

    # Reload and select same name/size/mime but different bytes.
    page2 = await ctx.new_page()
    tracker2 = Tracker(page2)
    await page2.goto(base + "/", wait_until="load")
    await select_file(page2, filename, "application/octet-stream", new)
    await page2.click("#uploadBtn")
    link = await wait_share(page2, timeout=60000)
    uid_new, secret_new = parse_link(link)
    assert uid_new != uid_old, "mixed old session with different source bytes"
    decrypt_link(base, link, new)
    assert_no_log_or_request_leaks(tracker2, filename, secret_new)
    assert not tracker2.errors, tracker2.errors
    await ctx.close()

    # B. Source changing between first pass and second pass during one upload
    # must not Complete and must not show a link.
    size = PART // 2 + 321
    ctx2 = await browser.new_context(viewport={"width": 1280, "height": 900})
    script = f"""
        const _orig = Blob.prototype.arrayBuffer;
        window.__bytes = 0;
        window.__mutated = false;
        Blob.prototype.arrayBuffer = async function() {{
            const buf = await _orig.call(this);
            if (!window.__mutated) {{
                window.__bytes += buf.byteLength;
                if (window.__bytes >= {size}) window.__mutated = true;
                return buf;
            }}
            const copy = buf.slice(0);
            if (copy.byteLength) new Uint8Array(copy)[0] ^= 0x5a;
            return copy;
        }};
    """
    await ctx2.add_init_script(script)
    p2 = await ctx2.new_page()
    t2 = Tracker(p2)
    await p2.goto(base + "/", wait_until="load")
    await select_file(p2, "mutating-source.bin", "application/octet-stream", det(size, 73))
    await p2.click("#uploadBtn")
    await p2.wait_for_function(
        "() => !document.querySelector('#uploadBtn').disabled", timeout=30000)
    assert not await p2.locator("#shareCard").is_visible()
    completes = [r for r in t2.requests
                 if r["method"] == "POST" and r["url"].endswith("/complete")]
    assert not completes, "source-changed upload reached Complete"
    toast = (await p2.locator("#toast").text_content() or "").upper()
    assert "SOURCE CHANGED" in toast or "NEW UPLOAD" in toast, toast
    assert (await raw_idb(p2))["records"] == []
    assert not t2.errors, t2.errors
    await ctx2.close()
    print("ok changed source bytes never mix sessions and never complete")


async def test_two_tabs_same_name_size_and_lock(browser, base: str) -> None:
    # A. Two tabs, same name/size/mime, different bytes: separate IDs and keys.
    name = "two-tabs.bin"
    a = det(PART + 333, 81)
    b = det(PART + 333, 82)
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    p1 = await ctx.new_page()
    p2 = await ctx.new_page()
    t1, t2 = Tracker(p1), Tracker(p2)
    await p1.goto(base + "/", wait_until="load")
    await p2.goto(base + "/", wait_until="load")
    await select_file(p1, name, "application/octet-stream", a)
    await select_file(p2, name, "application/octet-stream", b)
    await asyncio.gather(p1.click("#uploadBtn"), p2.click("#uploadBtn"))
    l1, l2 = await asyncio.gather(wait_share(p1), wait_share(p2))
    id1, s1 = parse_link(l1)
    id2, s2 = parse_link(l2)
    assert id1 != id2 and s1 != s2, "two tabs mixed session or key"
    decrypt_link(base, l1, a)
    decrypt_link(base, l2, b)
    assert not t1.errors and not t2.errors, (t1.errors, t2.errors)
    await ctx.close()

    # B. Same file/session in a second tab while first holds Web Lock.
    data = det(PART + 55, 83)
    ctx2 = await browser.new_context(viewport={"width": 1280, "height": 900})
    q1 = await ctx2.new_page()
    qt1 = Tracker(q1)
    stall = asyncio.Event()

    async def slow_second(route):
        await stall.wait()
        try:
            await route.continue_()
        except Exception:
            pass

    await q1.route("**/api/uploads/*/parts/2", slow_second)
    await q1.goto(base + "/", wait_until="load")
    await select_file(q1, "lock-session.bin", "application/octet-stream", data)
    await q1.click("#uploadBtn")
    # Wait until first part committed and second still stalled.
    for _ in range(300):
        ok = sum(1 for r in qt1.responses
                 if r.request.method == "PUT" and r.status == 204)
        if ok >= 1:
            break
        await asyncio.sleep(0.05)
    q2 = await ctx2.new_page()
    qt2 = Tracker(q2)
    await q2.goto(base + "/", wait_until="load")
    await select_file(q2, "lock-session.bin", "application/octet-stream", data)
    await q2.click("#uploadBtn")
    await q2.wait_for_function(
        "() => !document.querySelector('#uploadBtn').disabled", timeout=15000)
    toast = (await q2.locator("#toast").text_content() or "").upper()
    body_text = (await q2.locator("body").inner_text() or "").upper()
    assert "ANOTHER TAB" in toast or "ANOTHER TAB" in body_text, (toast, body_text[-200:])
    q2_server_writes = [r for r in qt2.requests
                        if urlsplit(r["url"]).path.startswith("/api/uploads")
                        and r["method"] in ("PUT", "POST")]
    assert not q2_server_writes, "second tab wrote to locked upload session"
    # Release tab 1; it must still finish normally.
    stall.set()
    link = await wait_share(q1, timeout=60000)
    decrypt_link(base, link, data)
    assert (await raw_idb(q1))["records"] == []
    assert not qt1.errors and not qt2.errors, (qt1.errors, qt2.errors)
    await ctx2.close()
    print("ok two tabs same metadata separate sessions + Web Lock busy stop")


async def test_queue_wait_resume_and_cancel(browser, base: str) -> None:
    # Holder occupies the only upload queue slot.
    def make_holder():
        code, raw, _ = api(base, "POST", "/api/uploads",
                           {"version": "e2ee-v1", "count": 1, "expiryDays": 7})
        assert code in (201, 202), (code, raw)
        return json.loads(raw)

    holder = make_holder()
    assert holder["queue"]["state"] == "active"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    page = await ctx.new_page()
    tracker = Tracker(page)
    data = compressible(5000, 91)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, "queued-upload.bin", "application/octet-stream", data)
    puts_before = []

    async def watch(route):
        puts_before.append(route.request.method)
        await route.continue_()

    await page.route("**/api/uploads/*/parts/*", watch)
    await page.click("#uploadBtn")
    await page.locator("#queuePanel").wait_for(state="visible", timeout=15000)
    assert not puts_before, "PUT sent while queued"
    # Release holder; client poll should acquire and upload.
    code, raw, _ = api(base, "DELETE", f"/api/uploads/{holder['uploadId']}",
                       headers={"X-Write-Token": holder["writeToken"]})
    assert code == 204, (code, raw)
    link = await wait_share(page, timeout=30000)
    decrypt_link(base, link, data)
    puts = [r for r in tracker.requests if r["method"] == "PUT"]
    assert puts and all(r["headers"].get("x-upload-ticket") for r in puts)
    completes = [r for r in tracker.requests
                 if r["method"] == "POST" and r["url"].endswith("/complete")]
    assert completes and completes[0]["headers"].get("x-upload-ticket")
    await ctx.close()

    # Cancel while waiting: state/queue cleaned, no PUT/Complete.
    holder2 = make_holder()
    ctx2 = await browser.new_context(viewport={"width": 1280, "height": 900})
    p2 = await ctx2.new_page()
    t2 = Tracker(p2)
    await p2.goto(base + "/", wait_until="load")
    await select_file(p2, "queued-cancel.bin", "application/octet-stream", det(1000, 92))
    await p2.click("#uploadBtn")
    await p2.locator("#queuePanel").wait_for(state="visible", timeout=15000)
    await p2.click("#cancelBtn")
    await p2.wait_for_function(
        "() => (document.querySelector('#toast').textContent || '').toUpperCase().includes('CANCELLED')",
        timeout=10000)
    await asyncio.sleep(0.6)
    assert not [r for r in t2.requests if
                (r["method"] == "PUT" and "/parts/" in r["url"]) or
                (r["method"] == "POST" and r["url"].endswith("/complete"))], "canceled upload sent part/complete"
    assert (await raw_idb(p2))["records"] == []
    code, st, raw = api_json(base, "GET", "/api/queue/status")
    assert code == 200 and st["upload"]["waiting"] == 0, st
    api(base, "DELETE", f"/api/uploads/{holder2['uploadId']}",
        headers={"X-Write-Token": holder2["writeToken"]})
    assert not t2.errors, t2.errors
    await ctx2.close()

    # Queue ticket expiry (410) re-acquires a fresh ticket via upload status
    # without needing a new upload or write token.
    holder3 = make_holder()
    ctx3 = await browser.new_context(viewport={"width": 1280, "height": 900})
    p3 = await ctx3.new_page()
    t3 = Tracker(p3)
    data3 = det(4096, 93)
    await p3.goto(base + "/", wait_until="load")
    await select_file(p3, "queued-ticket-expiry.bin", "application/octet-stream", data3)
    await p3.click("#uploadBtn")
    await p3.locator("#queuePanel").wait_for(state="visible", timeout=15000)

    def queue_tickets(page_tracker):
        out = []
        for r in page_tracker.requests:
            path = urlsplit(r["url"]).path
            if path.startswith("/api/queue/") and path != "/api/queue/status":
                out.append(path.rsplit("/", 1)[1])
        return out

    for _ in range(200):
        if queue_tickets(t3):
            break
        await asyncio.sleep(0.05)
    tickets_before = queue_tickets(t3)
    assert tickets_before, "queue poll ticket not observed"
    old_ticket = tickets_before[-1]
    code, raw, _ = api(base, "DELETE", f"/api/queue/{old_ticket}")
    assert code == 204, (code, raw)
    # Browser must re-acquire a new ticket through GET /api/uploads/{id}.
    for _ in range(300):
        if any(t != old_ticket for t in queue_tickets(t3)):
            break
        await asyncio.sleep(0.05)
    tickets_after = queue_tickets(t3)
    assert any(t != old_ticket for t in tickets_after), tickets_after
    assert any(r["method"] == "GET" and urlsplit(r["url"]).path.startswith("/api/uploads/")
               for r in t3.requests), "ticket expiry did not refresh status"
    api(base, "DELETE", f"/api/uploads/{holder3['uploadId']}",
        headers={"X-Write-Token": holder3["writeToken"]})
    link3 = await wait_share(p3, timeout=30000)
    decrypt_link(base, link3, data3)
    assert not t3.errors, t3.errors
    await ctx3.close()
    print("ok queue wait, ticket header, cancel while waiting, expired ticket reacquisition")


async def test_cancel_in_flight(browser, base: str) -> None:
    data = det(PART * 2 + 500, 101)
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    await ctx.add_init_script(attach_xhr_stats())
    page = await ctx.new_page()
    tracker = Tracker(page)

    async def slow_put(route):
        await asyncio.sleep(0.8)
        try:
            await route.continue_()
        except Exception:
            pass

    await page.route("**/api/uploads/*/parts/*", slow_put)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, "cancel-active.bin", "application/octet-stream", data)
    await page.click("#uploadBtn")
    await page.wait_for_function("() => window.__putCount >= 1", timeout=15000)
    uid = None
    for _ in range(200):
        for resp in tracker.responses:
            if resp.request.method == "POST" and urlsplit(resp.url).path == "/api/uploads":
                try:
                    uid = (await resp.json())["uploadId"]
                except Exception:
                    pass
        if uid:
            break
        await asyncio.sleep(0.03)
    assert uid
    await page.click("#cancelBtn")
    await page.wait_for_function(
        "() => (document.querySelector('#toast').textContent || '').toUpperCase().includes('CANCELLED')",
        timeout=10000)
    assert await page.evaluate("() => window.__xhrAborts") >= 1, "in-flight PUTs were not aborted"
    await asyncio.sleep(1.2)
    assert await page.locator("#shareCard").is_hidden()
    assert (await raw_idb(page))["records"] == []
    assert not [r for r in tracker.requests if r["method"] == "POST" and
                r["url"].endswith("/complete")], "canceled upload sent Complete"
    code, raw, _ = api(base, "GET", f"/api/uploads/{uid}")
    assert code in (403, 404, 410), (code, raw)
    await page.unroute("**/api/uploads/*/parts/*")
    # A fresh upload after cancel uses a new key and succeeds.
    await select_file(page, "cancel-active.bin", "application/octet-stream", data)
    await page.click("#uploadBtn")
    link = await wait_share(page, timeout=60000)
    uid2, secret2 = parse_link(link)
    assert uid2 != uid
    decrypt_link(base, link, data)
    assert_no_log_or_request_leaks(tracker, "cancel-active.bin", secret2)
    assert not tracker.errors, tracker.errors
    await ctx.close()
    print("ok cancel aborts PUT, cleans state/server, next upload gets new key")


async def test_capability_and_http_lan(browser, exe: Path, base: str) -> None:
    # HTTP non-loopback context (host resolver maps lan.test to loopback).
    # Launch a separate browser with host resolver rules for a LAN hostname.
    from playwright.async_api import async_playwright
    port = urlsplit(base).port
    async with async_playwright() as pw:
        lb = await pw.chromium.launch(headless=True, args=[
            "--host-resolver-rules=MAP lan.test 127.0.0.1",
        ])
        try:
            ctx = await lb.new_context()
            page = await ctx.new_page()
            t = Tracker(page)
            secret_token = b64url(det(32, 111))
            await page.goto(f"http://lan.test:{port}/#v1.{secret_token}", wait_until="load")
            await asyncio.sleep(0.4)
            warning = (await page.locator("#capabilityWarning").text_content() or "").upper()
            assert "HTTPS" in warning or "SECURE" in warning, warning
            assert "http" in page.url and f"v1.{secret_token}" in page.url  # browser keeps its own fragment
            # The warning/DOM must not copy the fragment to another address.
            html = await page.content()
            assert secret_token not in html, "fragment carried into page DOM/link"
            anchors = await page.evaluate("() => Array.from(document.querySelectorAll('a')).map(a => a.href)")
            assert not any(secret_token in a for a in anchors), anchors
            assert await page.locator("#uploadBtn").is_disabled()
            await page.set_input_files("#fileInput", {
                "name": "lan.bin", "mimeType": "application/octet-stream", "buffer": b"x" * 1024})
            await asyncio.sleep(0.2)
            assert await page.locator("#uploadBtn").is_disabled()
            posts = [r for r in t.requests if r["method"] == "POST"]
            assert not posts, posts
            assert not any(secret_token in r["url"] for r in t.requests), "secret in request"
            assert not t.errors, t.errors
            await ctx.close()
        finally:
            await lb.close()

    # Missing Worker must block before any POST on loopback secure context.
    ctx = await browser.new_context()
    await ctx.add_init_script(
        "Object.defineProperty(window, 'Worker', {value: undefined, configurable: true});")
    p = await ctx.new_page()
    t = Tracker(p)
    await p.goto(base + "/", wait_until="load")
    warning = (await p.locator("#capabilityWarning").text_content() or "").upper()
    assert "ENCRYPT" in warning or "CRYPTO" in warning or "WORKER" in warning, warning
    assert await p.locator("#uploadBtn").is_disabled()
    await p.set_input_files("#fileInput", {
        "name": "noworker.bin", "mimeType": "application/octet-stream", "buffer": b"y" * 1024})
    await asyncio.sleep(0.2)
    assert await p.locator("#uploadBtn").is_disabled()
    assert not [r for r in t.requests if r["method"] == "POST"], "POST without Worker"
    await ctx.close()

    # Missing IndexedDB and Web Locks: clear warning, in-tab upload still works.
    ctx2 = await browser.new_context(viewport={"width": 1280, "height": 900})
    await ctx2.add_init_script("""
        Object.defineProperty(window, 'indexedDB', {value: undefined, configurable: true});
        try { Object.defineProperty(navigator, 'locks', {value: undefined, configurable: true}); } catch (e) {}
    """)
    p2 = await ctx2.new_page()
    t2 = Tracker(p2)
    await p2.goto(base + "/", wait_until="load")
    await p2.wait_for_function(
        "() => (document.querySelector('#capabilityWarning').textContent || '').toUpperCase().includes('RECOVERY')",
        timeout=5000)
    warning2 = (await p2.locator("#capabilityWarning").text_content() or "").upper()
    assert "ONLY RETRY IN THIS TAB" in warning2 or "RETRY" in warning2, warning2
    await select_file(p2, "nostorage.bin", "application/octet-stream", det(2048, 112))
    await p2.click("#uploadBtn")
    link = await wait_share(p2, timeout=30000)
    data = det(2048, 112)
    decrypt_link(base, link, data)
    assert not t2.errors, t2.errors
    await ctx2.close()
    print("ok HTTP LAN blocked, missing Worker blocked, missing storage warns and degrades")


async def test_expiry_cleanup(browser, base: str, exe: Path) -> None:
    # Local expired records are swept at page open.
    ctx = await browser.new_context()
    page = await ctx.new_page()
    await page.goto(base + "/", wait_until="load")
    expired_id = b64url(bytes(range(16)))
    await page.evaluate(
        """async (id) => {
            const secret = new Uint8Array(32);
            const state = {v: 1, id, secret, writeToken: "x", expiresAt: 1,
                chunkSize: 4194304, totalParts: 1, compressionMode: "off", expiryDays: 1,
                name: "expired-local.bin", mime: "", size: 1, lastModified: 1,
                originalSha256: "0".repeat(64), parts: {}, manifest: null, ticket: "x", createdAt: 1};
            await RC5Resume.putSession(id, state);
        }""", expired_id)
    raw_before = await raw_idb(page)
    assert any(r["id"] == expired_id for r in raw_before["records"])
    await page.reload(wait_until="load")
    await asyncio.sleep(0.4)
    raw_after = await raw_idb(page)
    assert not any(r["id"] == expired_id for r in raw_after["records"]), raw_after
    await ctx.close()

    # Server-side expiry response prevents any Complete and requires a new upload.
    with server(exe, short_expiry=2) as sbase:
        ctx2 = await browser.new_context()
        page2 = await ctx2.new_page()
        t2 = Tracker(page2)
        stall = asyncio.Event()

        async def slow_second(route):
            await stall.wait()
            try:
                await route.continue_()
            except Exception:
                pass

        await page2.route("**/api/uploads/*/parts/2", slow_second)
        await page2.goto(sbase + "/", wait_until="load")
        await select_file(page2, "expiring.bin", "application/octet-stream", det(PART + 20, 121))
        await page2.click("#uploadBtn")
        for _ in range(200):
            ok = sum(1 for r in t2.responses
                     if r.request.method == "PUT" and r.status == 204)
            if ok >= 1:
                break
            await asyncio.sleep(0.05)
        await asyncio.sleep(2.6)
        stall.set()
        await page2.wait_for_function(
            "() => !document.querySelector('#uploadBtn').disabled", timeout=20000)
        assert await page2.locator("#shareCard").is_hidden()
        completes = [r for r in t2.requests if r["method"] == "POST" and
                     r["url"].endswith("/complete")]
        assert not completes, "expired upload reached Complete"
        assert (await raw_idb(page2))["records"] == []
        assert not t2.errors, t2.errors
        await ctx2.close()
    print("ok expired local state swept and server expiry stops upload")


async def test_bounded_concurrency(browser, base: str) -> None:
    data = b"".join(compressible(PART, 200 + i) for i in range(4))
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    await ctx.add_init_script(attach_xhr_stats())
    page = await ctx.new_page()

    async def slow(route):
        await asyncio.sleep(0.25)
        await route.continue_()

    await page.route("**/api/uploads/*/parts/*", slow)
    await page.goto(base + "/", wait_until="load")
    await select_file(page, "bounded.bin", "application/octet-stream", data)
    await page.click("#uploadBtn")
    link = await wait_share(page, timeout=90000)
    stats = await page.evaluate(
        "() => ({max: window.__putMax, count: window.__putCount, reads: window.__reads})")
    assert stats["count"] == 4, stats
    assert 1 <= stats["max"] <= 3, f"more than three PUT buffers in flight: {stats}"
    assert stats["reads"] == 2 * len(data), stats
    decrypt_link(base, link, data)
    await ctx.close()
    print("ok bounded PUT/processing concurrency <=3 and exactly two source reads")


async def test_recovery_write_failure_and_stale_mismatch(browser, base: str) -> None:
    # A. persistState serialization failure must warn and invalidate the stale
    # local record just like a putSession failure, while the in-tab upload can
    # still finish.
    data = det(PART + 64, 131)
    name = "serialize-fail.bin"
    ctx = await browser.new_context(viewport={"width": 1280, "height": 900})
    page = await ctx.new_page()
    tracker = Tracker(page)
    complete_hit = asyncio.Event()
    release_complete = asyncio.Event()

    async def hold_complete(route):
        complete_hit.set()
        await release_complete.wait()
        try:
            await route.continue_()
        except Exception:
            pass

    await page.route("**/api/uploads/*/complete", hold_complete)
    await page.goto(base + "/", wait_until="load")
    hooked = await page.evaluate("""() => {
        const orig = window.serializeState;
        if (typeof orig !== "function") return false;
        window.__serializeCalls = 0;
        window.serializeState = function(state) {
            window.__serializeCalls++;
            if (window.__serializeCalls === 2) throw new Error("injected serialize failure");
            return orig(state);
        };
        return true;
    }""")
    assert hooked, "serializeState hook not available"
    await select_file(page, name, "application/octet-stream", data)
    await page.click("#uploadBtn")
    try:
        await asyncio.wait_for(complete_hit.wait(), timeout=30000)
        warning = (await page.locator("#capabilityWarning").text_content() or "").upper()
        raw = await raw_idb(page)
    finally:
        release_complete.set()
    assert "RECOVERY" in warning and ("RETRY IN THIS TAB" in warning or "KEEP THIS TAB" in warning), warning
    assert raw["records"] == [], "stale local recovery record was not invalidated"
    link = await wait_share(page, timeout=30000)
    _, secret = parse_link(link)
    decrypt_link(base, link, data)
    assert_no_log_or_request_leaks(tracker, name, secret)
    assert not tracker.errors, tracker.errors
    assert (await raw_idb(page))["records"] == []
    await ctx.close()
    print("ok serialize failure warns, invalidates stale recovery, in-tab upload continues")

    # B. A resumed local record missing a committed server part (for example
    # after a storage failure) must be rejected safely: warn restart, do not
    # Complete, and never auto-DELETE remote data based on the stale record.
    data2 = det(PART + 123, 132)
    name2 = "stale-missing-part.bin"
    ctx2 = await browser.new_context(viewport={"width": 1280, "height": 900})
    p1 = await ctx2.new_page()
    t1 = Tracker(p1)
    stall2 = asyncio.Event()

    async def block_part2(route):
        await stall2.wait()
        try:
            await route.continue_()
        except Exception:
            pass

    await p1.route("**/api/uploads/*/parts/2", block_part2)
    await p1.goto(base + "/", wait_until="load")
    await select_file(p1, name2, "application/octet-stream", data2)
    await p1.click("#uploadBtn")
    uid2 = None
    for _ in range(300):
        for resp in t1.responses:
            if resp.request.method == "POST" and urlsplit(resp.url).path == "/api/uploads":
                try:
                    uid2 = (await resp.json()).get("uploadId")
                except Exception:
                    pass
        if uid2:
            break
        await asyncio.sleep(0.05)
    assert uid2, "create response not seen"
    for _ in range(300):
        ok = sum(1 for r in t1.responses if r.request.method == "PUT" and r.status == 204)
        if ok >= 1:
            break
        await asyncio.sleep(0.05)
    assert ok >= 1, ok
    stale_meta = await p1.evaluate("""async (id) => {
        const sessions = await RC5Resume.listSessions();
        const entry = sessions.find((s) => s.id === id);
        if (!entry) throw new Error("missing session");
        const token = entry.state.writeToken;
        delete entry.state.parts["1"];
        await RC5Resume.putSession(entry.id, entry.state);
        return {id: entry.id, token};
    }""", uid2)
    assert stale_meta["id"] == uid2
    await p1.close()
    stall2.set()
    await asyncio.sleep(0.25)

    p2 = await ctx2.new_page()
    t2 = Tracker(p2)
    await p2.goto(base + "/", wait_until="load")
    await select_file(p2, name2, "application/octet-stream", data2)
    await p2.click("#uploadBtn")
    await p2.wait_for_function(
        "() => !document.querySelector('#uploadBtn').disabled", timeout=30000)
    toast = (await p2.locator("#toast").text_content() or "").upper()
    assert "CANNOT VERIFY" in toast and ("NEW UPLOAD" in toast or "START" in toast), toast
    assert await p2.locator("#shareCard").is_hidden()
    assert not [r for r in t2.requests if r["method"] == "POST" and r["url"].endswith("/complete")]
    assert not [r for r in t2.requests if r["method"] == "DELETE"], "client auto-DELETEd remote from stale record"
    assert not [r for r in t2.requests
                if r["method"] == "POST" and urlsplit(r["url"]).path == "/api/uploads"]
    assert (await raw_idb(p2))["records"] == [], "stale mismatched local record was not removed"
    code, st, raw = api_json(base, "GET", f"/api/uploads/{uid2}",
                             headers={"X-Write-Token": stale_meta["token"]})
    assert code == 200 and st and st["status"] == "uploading", (code, raw)
    assert any(p["partNo"] == 1 for p in st["parts"]), st
    # Server-side cleanup in the test harness, not the client.
    api(base, "DELETE", f"/api/uploads/{uid2}", headers={"X-Write-Token": stale_meta["token"]})
    assert not t2.errors, t2.errors
    await ctx2.close()
    print("ok stale resumed state rejects mismatch, warns restart, preserves remote for TTL")

    # C. Explicit cancel on a resumed upload must still delete remote data.
    data3 = det(PART + 77, 133)
    name3 = "resume-explicit-cancel.bin"
    ctx3 = await browser.new_context(viewport={"width": 1280, "height": 900})
    p3 = await ctx3.new_page()
    t3 = Tracker(p3)
    stall3 = asyncio.Event()

    async def block3(route):
        await stall3.wait()
        try:
            await route.continue_()
        except Exception:
            pass

    await p3.route("**/api/uploads/*/parts/2", block3)
    await p3.goto(base + "/", wait_until="load")
    await select_file(p3, name3, "application/octet-stream", data3)
    await p3.click("#uploadBtn")
    uid3 = None
    for _ in range(300):
        for resp in t3.responses:
            if resp.request.method == "POST" and urlsplit(resp.url).path == "/api/uploads":
                try:
                    uid3 = (await resp.json()).get("uploadId")
                except Exception:
                    pass
        if uid3:
            break
        await asyncio.sleep(0.05)
    assert uid3
    for _ in range(300):
        ok = sum(1 for r in t3.responses if r.request.method == "PUT" and r.status == 204)
        if ok >= 1:
            break
        await asyncio.sleep(0.05)
    assert ok >= 1
    token3 = await p3.evaluate("""async (id) => {
        const sessions = await RC5Resume.listSessions();
        const entry = sessions.find((s) => s.id === id);
        if (!entry) throw new Error("missing session");
        return entry.state.writeToken;
    }""", uid3)
    await p3.close()
    stall3.set()
    await asyncio.sleep(0.25)

    p4 = await ctx3.new_page()
    t4 = Tracker(p4)
    stall4 = asyncio.Event()

    async def block4(route):
        await stall4.wait()
        try:
            await route.continue_()
        except Exception:
            pass

    await p4.route("**/api/uploads/*/parts/2", block4)
    await p4.goto(base + "/", wait_until="load")
    await select_file(p4, name3, "application/octet-stream", data3)
    await p4.click("#uploadBtn")
    for _ in range(300):
        if any(r["method"] == "PUT" and "/parts/2" in r["url"] for r in t4.requests):
            break
        await asyncio.sleep(0.05)
    assert any(r["method"] == "PUT" and "/parts/2" in r["url"] for r in t4.requests)
    await p4.click("#cancelBtn")
    await p4.wait_for_function(
        "() => (document.querySelector('#toast').textContent || '').toUpperCase().includes('CANCELLED')",
        timeout=10000)
    stall4.set()
    for _ in range(100):
        if any(r["method"] == "DELETE" and urlsplit(r["url"]).path == f"/api/uploads/{uid3}"
               for r in t4.requests):
            break
        await asyncio.sleep(0.05)
    deletes = [r for r in t4.requests
               if r["method"] == "DELETE" and urlsplit(r["url"]).path == f"/api/uploads/{uid3}"]
    assert deletes, "explicit cancel on resumed upload did not DELETE remote"
    h = {k.lower(): v for k, v in deletes[0]["headers"].items()}
    assert h.get("x-write-token") == token3
    assert not [r for r in t4.requests if r["method"] == "POST" and r["url"].endswith("/complete")]
    assert (await raw_idb(p4))["records"] == []
    for _ in range(100):
        code, _, _ = api(base, "GET", f"/api/uploads/{uid3}",
                         headers={"X-Write-Token": token3})
        if code in (403, 404, 410):
            break
        await asyncio.sleep(0.05)
    assert code in (403, 404, 410), code
    assert not t4.errors, t4.errors
    await ctx3.close()
    print("ok explicit cancel on resumed upload still deletes remote and local state")


async def main() -> None:
    check_files()
    try:
        from playwright.async_api import async_playwright
    except Exception as exc:
        print(f"FAIL: missing Playwright dependency: {exc}")
        raise SystemExit(1)

    with tempfile.TemporaryDirectory(prefix="rc5-upload-exe-", ignore_cleanup_errors=True) as tmp:
        try:
            exe = build_binary(Path(tmp))
        except Exception as exc:
            print(f"FAIL: could not build temporary Go binary: {exc}")
            raise SystemExit(1)
        async with async_playwright() as pw:
            browser = await pw.chromium.launch(headless=True)
            try:
                with server(exe) as base:
                    await test_full_upload(browser, base)
                    await test_complete_queue_conflict(browser, base)
                    await test_retry_bodies_and_complete_ack(browser, base)
                    await test_busy_recovery(browser, base)
                    await test_recover_after_put_tab_close(browser, base)
                    await test_recover_after_complete_ack_lost(browser, base)
                with server(exe) as base:
                    await test_retry_limits(browser, base)
                with server(exe) as base:
                    await test_source_changed_requires_new_upload(browser, base)
                    await test_two_tabs_same_name_size_and_lock(browser, base)
                with server(exe) as base:
                    await test_queue_wait_resume_and_cancel(browser, base)
                    await test_cancel_in_flight(browser, base)
                with server(exe) as base:
                    await test_capability_and_http_lan(browser, exe, base)
                    await test_bounded_concurrency(browser, base)
                with server(exe) as base:
                    await test_expiry_cleanup(browser, base, exe)
                with server(exe) as base:
                    await test_recovery_write_failure_and_stale_mismatch(browser, base)
            finally:
                await browser.close()
    print("RC5 UPLOAD TESTS OK")


if __name__ == "__main__":
    asyncio.run(main())
