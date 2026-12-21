"""Task 2 tests: independent rc.5 crypto vectors and browser Worker checks.

Runs the real web/rc5.js + web/rc5_worker.js in Chromium from a tiny local
fixture server (no Go build). Python side derives keys/decrypts with the
`cryptography` package so the Worker vectors are checked independently.

Run: python -B tests/rc5_crypto.py
"""
from __future__ import annotations

import asyncio
import base64
import gzip
import hashlib
import json
import os
import random
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlsplit

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

ROOT = Path(__file__).resolve().parent.parent
WEB = ROOT / "web"
WORKER_JS = WEB / "rc5_worker.js"
RC5_JS = WEB / "rc5.js"
VENDOR_JS = WEB / "vendor" / "sha256.min.js"
VENDOR_LICENSE = WEB / "vendor" / "LICENSE.sha256"

# SHA-256 of the pinned npm package js-sha256@0.11.1 build/sha256.min.js.
# The npm tarball's SHA-512 was verified against the approved spec:
# o6WSo/LUvY2uC4j7mO50a2ms7E/EAdbP0swigLV+nzHKTTaYnaLIWJ02VdXrsJX0vGedDESQnLsOekr94ryfjg==
VENDOR_SHA256 = "4b53da9acab6a5d4010107be2025002fe1a22da64804dd5200b46895cb899219"

MAX_PART = 4 * 1024 * 1024
MAX_BODY = MAX_PART + 64 * 1024 + 29
MAX_MANIFEST_BODY = 512 * 1024
MAX_SIZE = 10 * 1024 * 1024 * 1024


def missing_worker_message() -> None:
    print("FAIL: missing Worker (expected web/rc5.js and web/rc5_worker.js)")
    raise SystemExit(1)


def check_files() -> None:
    if not WORKER_JS.is_file() or not RC5_JS.is_file():
        missing_worker_message()
    if not VENDOR_JS.is_file():
        print("FAIL: missing vendored js-sha256 (web/vendor/sha256.min.js)")
        raise SystemExit(1)
    if not VENDOR_LICENSE.is_file():
        print("FAIL: missing vendored license (web/vendor/LICENSE.sha256)")
        raise SystemExit(1)


# ---------------------------------------------------------------------------
# Independent crypto helpers (Python cryptography)
# ---------------------------------------------------------------------------
def derive(secret: bytes, upload_id: str, kind: str) -> bytes:
    assert kind in ("part", "manifest")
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
    secret: bytes,
    upload_id: str,
    kind: str,
    index: int,
    count: int,
    flag: int,
    payload: bytes,
    nonce: bytes | None = None,
    aad_count: int | None = None,
    aad_kind: str | None = None,
) -> bytes:
    if nonce is None:
        nonce = os.urandom(12)
    assert len(nonce) == 12
    key = derive(secret, upload_id, kind)
    ad = aad(upload_id, aad_kind or kind, index, count if aad_count is None else aad_count)
    ct = AESGCM(key).encrypt(nonce, bytes([flag]) + payload, ad)
    return nonce + ct


def open_record(
    secret: bytes,
    upload_id: str,
    kind: str,
    index: int,
    count: int,
    body: bytes,
) -> tuple[int, bytes]:
    assert len(body) >= 29
    key = derive(secret, upload_id, kind)
    pt = AESGCM(key).decrypt(body[:12], body[12:], aad(upload_id, kind, index, count))
    assert len(pt) >= 1
    return pt[0], pt[1:]


def b64(data: bytes) -> str:
    return base64.b64encode(data).decode("ascii")


def unb64(text: str) -> bytes:
    return base64.b64decode(text)


def base64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def det(n: int, seed: int) -> bytes:
    return random.Random(seed).randbytes(n)


def compressible(n: int) -> bytes:
    phrase = b"The quick brown fox jumps over the lazy dog. 0123456789\n"
    return (phrase * ((n // len(phrase)) + 1))[:n]


def sample_offsets(n: int, index: int) -> list[int]:
    """Mirror of the Worker's documented 32 x 2048-byte AUTO sampler."""
    assert n > 65536
    mask = 0xFFFFFFFF
    offsets = []
    for r in range(32):
        start = (r * n) // 32
        end = ((r + 1) * n) // 32
        room = end - start - 2048
        x = (index * 0x9E3779B1 + r * 0x85EBCA6B) & mask
        x ^= x >> 16
        x = (x * 0x7FEB352D) & mask
        x ^= x >> 15
        x = (x * 0x846CA68B) & mask
        x ^= x >> 16
        offsets.append(start + (x % (room + 1) if room > 0 else 0))
    return offsets


# ---------------------------------------------------------------------------
# Local fixture server (independent of the Go build)
# ---------------------------------------------------------------------------
class FixtureServer:
    def __init__(self, prepend_worker: str = ""):
        self.prepend_worker = prepend_worker
        fixture = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):  # never log requests/secret fragments
                return

            def do_GET(self):
                path = urlsplit(self.path).path
                if path == "/__harness.html":
                    body = b'<!doctype html><meta charset="utf-8"><title>fixture</title><script src="/rc5.js"></script>'
                    content_type = "text/html; charset=utf-8"
                elif path == "/rc5.js":
                    body = RC5_JS.read_bytes()
                    content_type = "text/javascript; charset=utf-8"
                elif path == "/rc5_worker.js":
                    body = WORKER_JS.read_bytes()
                    if fixture.prepend_worker:
                        body = fixture.prepend_worker.encode("utf-8") + b"\n" + body
                    content_type = "text/javascript; charset=utf-8"
                elif path == "/vendor/sha256.min.js":
                    body = VENDOR_JS.read_bytes()
                    content_type = "text/javascript; charset=utf-8"
                else:
                    self.send_error(404)
                    return
                self.send_response(200)
                self.send_header("Content-Type", content_type)
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Cache-Control", "no-store")
                self.end_headers()
                self.wfile.write(body)

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()
        self.base = f"http://127.0.0.1:{self.httpd.server_address[1]}"

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(timeout=5)


JS_HELPERS = r"""
window.T = {
  b64(bytes) {
    let s = "";
    const step = 0x8000;
    for (let i = 0; i < bytes.length; i += step) {
      s += String.fromCharCode(...bytes.subarray(i, i + step));
    }
    return btoa(s);
  },
  unb64(text) {
    const bin = atob(text);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  },
  async initW(key, secretB64, id, count) {
    if (window.__workers && window.__workers.has(key)) {
      window.__workers.get(key).close();
      window.__workers.delete(key);
    }
    window.__workers = window.__workers || new Map();
    const w = RC5.worker();
    const secret = T.unb64(secretB64);
    const out = await w.call("init", {secret, id, count});
    window.__workers.set(key, w);
    return out;
  },
  closeW(key) {
    if (window.__workers && window.__workers.has(key)) {
      window.__workers.get(key).close();
      window.__workers.delete(key);
    }
  },
  async sealW(key, dataB64, index, mode) {
    const w = window.__workers.get(key);
    const u = T.unb64(dataB64);
    const res = await w.call("sealPart", {data: u.buffer, index, mode}, [u.buffer]);
    return {body: T.b64(new Uint8Array(res.body)), sha256: res.sha256,
            encoding: res.encoding, bodyLength: res.body.byteLength};
  },
  async openW(key, bodyB64, index, expected, sha256) {
    const w = window.__workers.get(key);
    const u = T.unb64(bodyB64);
    const res = await w.call("openPart",
      {body: u.buffer, index, expected, sha256}, [u.buffer]);
    return T.b64(new Uint8Array(res));
  },
  async sealManifestW(key, manifest) {
    const w = window.__workers.get(key);
    const res = await w.call("sealManifest", {manifest});
    return T.b64(new Uint8Array(res));
  },
  async openManifestW(key, bodyB64) {
    const w = window.__workers.get(key);
    const u = T.unb64(bodyB64);
    const res = await w.call("openManifest", {body: u.buffer}, [u.buffer]);
    return res;
  },
  async hashChunksW(chunksB64) {
    const w = RC5.worker();
    try {
      await w.call("hashStart", {});
      for (const c of chunksB64) {
        const u = T.unb64(c);
        await w.call("hashUpdate", {data: u.buffer}, [u.buffer]);
      }
      return await w.call("hashEnd", {});
    } finally {
      w.close();
    }
  },
  async rejectMsg(fn) {
    try { await fn(); return null; }
    catch (e) { return String(e && e.message !== undefined ? e.message : e); }
  },
  async sealRawBytes(key, bytes, index, mode) {
    const w = window.__workers.get(key);
    const res = await w.call("sealPart", {data: bytes.buffer, index, mode}, [bytes.buffer]);
    return {body: T.b64(new Uint8Array(res.body)), sha256: res.sha256,
            encoding: res.encoding, bodyLength: res.body.byteLength};
  },
  async openDigestW(key, bodyB64, index, expected, sha256) {
    const w = window.__workers.get(key);
    const u = T.unb64(bodyB64);
    const res = await w.call("openPart",
      {body: u.buffer, index, expected, sha256}, [u.buffer]);
    const bytes = new Uint8Array(res);
    const d = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
    return {length: bytes.length,
            sha256: Array.from(d).map(b => b.toString(16).padStart(2, "0")).join("")};
  }
};
"""


async def make_page(browser, base: str, init_script: str | None = None):
    page = await browser.new_page()
    logs: list[str] = []
    errors: list[str] = []
    page.on("console", lambda m: logs.append(m.text))
    page.on("pageerror", lambda e: errors.append(str(e)))
    if init_script:
        await page.add_init_script(init_script)
    await page.goto(base + "/__harness.html")
    await page.evaluate(JS_HELPERS)
    return page, logs, errors


def assert_no_secret_logs(logs: list[str], errors: list[str], secret: bytes) -> None:
    secret_hex = secret.hex()
    secret_b64 = base64.b64encode(secret).decode("ascii")
    blob = "\n".join(logs + errors)
    assert secret_hex not in blob, "secret hex leaked to console/pageerror"
    assert secret_b64 not in blob, "secret base64 leaked to console/pageerror"
    assert not errors, f"page errors: {errors}"


# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------
def test_vendor() -> None:
    digest = hashlib.sha256(VENDOR_JS.read_bytes()).hexdigest()
    assert digest == VENDOR_SHA256, f"vendor digest mismatch: {digest}"
    text = VENDOR_JS.read_text(encoding="utf-8")
    assert "@version 0.11.1" in text and "@license MIT" in text
    license_text = VENDOR_LICENSE.read_text(encoding="utf-8")
    for needle in ("MIT License", "Chen, Yi-Cyuan", "Permission is hereby granted"):
        assert needle in license_text, f"license missing {needle}"
    print("ok vendor sha256 0.11.1 digest + MIT license")


async def test_supported_and_links(browser, base: str, id1: str, secret1: bytes) -> None:
    page, logs, errors = await make_page(browser, base)
    try:
        info = await page.evaluate("""() => ({
            secure: window.isSecureContext,
            supported: RC5.supported(),
            workerApi: typeof RC5.worker,
            linkApi: typeof RC5.link,
            parseApi: typeof RC5.parse
        })""")
        assert info["secure"] and info["supported"], info
        assert info["workerApi"] == "function"
        assert info["linkApi"] == "function"
        assert info["parseApi"] == "function"

        secret_b64url = base64url(secret1)
        expected_link = f"/d/{id1}#v1.{secret_b64url}"
        got = await page.evaluate(
            """({id, secretB64}) => {
                const secret = T.unb64(secretB64);
                const link = RC5.link(id, secret);
                const a = RC5.parse("#v1." + link.split("#v1.")[1]);
                const b = RC5.parse(link.split("#")[1]);
                return {link, isU8: a instanceof Uint8Array, alen: a.length,
                        ahex: Array.from(a).map(x => x.toString(16).padStart(2,"0")).join(""),
                        bhex: Array.from(b).map(x => x.toString(16).padStart(2,"0")).join("")};
            }""",
            {"id": id1, "secretB64": b64(secret1)},
        )
        assert got["link"] == expected_link, (got["link"], expected_link)
        assert got["isU8"] and got["alen"] == 32
        assert got["ahex"] == secret1.hex() == got["bhex"]
        assert expected_link.startswith(f"/d/{id1}#v1.")

        bad_calls = await page.evaluate(
            """({id, secretB64}) => {
                const valid = T.unb64(secretB64);
                const badSecret = [
                    new Uint8Array(31), new Uint8Array(33),
                    new Uint8Array(32).buffer,
                    Array.from(valid)
                ];
                const linkBad = [];
                for (const value of badSecret) {
                    try { RC5.link(id, value); linkBad.push("accepted"); }
                    catch (e) { linkBad.push("rejected"); }
                }
                for (const badId of ["", "short", "../" + id, id + "A", "!" + id.slice(1),
                                     "AAAAAAAAAAAAAAAAAAAAAB", "AAAAAAAAAAAAAAAAAAAAA="]) {
                    try { RC5.link(badId, valid); linkBad.push("accepted:" + badId); }
                    catch (e) { linkBad.push("rejected"); }
                }
                return linkBad;
            }""",
            {"id": id1, "secretB64": b64(secret1)},
        )
        assert all(x == "rejected" for x in bad_calls), bad_calls

        good = "#v1." + base64url(secret1)
        bad_fragments = [
            "", "#", "#v1.", "v1.", "v2." + secret_b64url,
            "#v1." + base64url(secret1[:-1]),
            "#v1." + base64url(secret1 + b"\x00"),
            "#v1." + secret_b64url + "=",
            "#v1." + secret_b64url[:-1] + "+",
            "#v1." + secret_b64url[:-1] + "/",
            "#v1." + secret_b64url + "A",
            "#v1." + secret_b64url + "&x=1",
            " #v1." + secret_b64url,
            "#v1." + secret_b64url[:10] + " " + secret_b64url[11:],
            None, 123, {},
        ]
        # Non-canonical trailing bits: flip the final unused base64url bit.
        last = secret_b64url[-1]
        alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
        idx = alphabet.index(last)
        assert idx % 4 == 0  # 32 bytes -> 2 significant bits in last char
        bad_fragments.append("#v1." + secret_b64url[:-1] + alphabet[idx + 1])

        parsed = await page.evaluate(
            """({good, bad}) => {
                const out = {good: !!(RC5.parse(good) instanceof Uint8Array), bad: []};
                for (const value of bad) {
                    try { RC5.parse(value); out.bad.push("accepted:" + String(value)); }
                    catch (e) { out.bad.push("rejected"); }
                }
                return out;
            }""",
            {"good": good, "bad": bad_fragments},
        )
        assert parsed["good"], parsed
        assert all(x == "rejected" for x in parsed["bad"]), parsed["bad"]
        assert_no_secret_logs(logs, errors, secret1)
    finally:
        await page.close()

    # Missing Worker / Web Crypto must make supported() false, without throwing.
    no_worker_page, _, errors = await make_page(
        browser, base,
        "Object.defineProperty(window, 'Worker', {value: undefined, configurable: true});",
    )
    try:
        assert await no_worker_page.evaluate("RC5.supported()") is False
    finally:
        await no_worker_page.close()

    insecure_page, _, errors = await make_page(
        browser, base,
        "Object.defineProperty(window, 'isSecureContext', {value: false, configurable: true});",
    )
    try:
        assert await insecure_page.evaluate("RC5.supported()") is False
    finally:
        await insecure_page.close()
    assert not errors, errors
    print("ok supported(), link/parse 32-byte fragment validation")


async def test_hash(browser, base: str, id1: str, secret1: bytes) -> None:
    page, logs, errors = await make_page(browser, base)
    try:
        # Incremental hash, including empty chunks and SHA-256 block boundaries.
        chunks = [b"", b"a", det(55, 1), det(1, 2), det(63, 3), det(64, 4),
                  det(65, 5), det(1000, 6), det(70000, 7), b""]
        expected = hashlib.sha256(b"".join(chunks)).hexdigest()
        got = await page.evaluate(
            "chunks => T.hashChunksW(chunks)",
            [b64(c) for c in chunks],
        )
        assert got == expected, (got, expected)

        # hashStart must work before init; init must not reset an active hash.
        chunks2 = [det(1234, 8), det(5000, 9)]
        chunks2_b64 = [b64(c) for c in chunks2]
        got2 = await page.evaluate(
            """async ({secretB64, id, chunks}) => {
                const w = RC5.worker();
                try {
                    await w.call("hashStart", {});
                    const a = T.unb64(chunks[0]);
                    await w.call("hashUpdate", {data: a.buffer}, [a.buffer]);
                    // Exercise init between hash updates: hash state must survive init.
                    const secret = T.unb64(secretB64);
                    await w.call("init", {secret, id, count: 2});
                    const b = T.unb64(chunks[1]);
                    await w.call("hashUpdate", {data: b.buffer}, [b.buffer]);
                    return {hex: await w.call("hashEnd", {})};
                } finally { w.close(); }
            }""",
            {"secretB64": b64(secret1), "id": id1, "chunks": chunks2_b64},
        )
        assert got2["hex"] == hashlib.sha256(b"".join(chunks2)).hexdigest()

        # hashUpdate/hashEnd without hashStart reject; hashEnd resets; hashStart resets.
        errs = await page.evaluate("""async () => {
            const w = RC5.worker();
            const out = {};
            try {
                out.updateNoStart = await T.rejectMsg(() => w.call("hashUpdate", {data: new ArrayBuffer(1)}));
                out.endNoStart = await T.rejectMsg(() => w.call("hashEnd", {}));
                await w.call("hashStart", {});
                await w.call("hashUpdate", {data: new ArrayBuffer(1)});
                const one = await w.call("hashEnd", {});
                out.endTwice = await T.rejectMsg(() => w.call("hashEnd", {}));
                await w.call("hashStart", {});
                out.empty = await w.call("hashEnd", {});
                await w.call("hashStart", {});
                await w.call("hashUpdate", {data: new ArrayBuffer(1)});
                await w.call("hashStart", {});
                await w.call("hashUpdate", {data: new ArrayBuffer(1)});
                out.reset = await w.call("hashEnd", {});
                out.one = one;
                out.badData = await T.rejectMsg(() => w.call("hashUpdate", {data: "abc"}));
            } finally { w.close(); }
            return out;
        }""")
        assert errs["updateNoStart"], errs
        assert errs["endNoStart"], errs
        assert errs["endTwice"], errs
        assert errs["badData"], errs
        assert errs["empty"] == hashlib.sha256(b"").hexdigest()
        assert errs["one"] == hashlib.sha256(b"\x00").hexdigest()
        assert errs["reset"] == hashlib.sha256(b"\x00").hexdigest()
        assert_no_secret_logs(logs, errors, secret1)
    finally:
        await page.close()
    print("ok incremental SHA-256 (pre-init, block boundaries, reset/errors)")


async def test_init_and_seal(browser, base: str, id1: str, secret1: bytes, secret2: bytes) -> None:
    page, logs, errors = await make_page(browser, base)
    count = 3
    try:
        init_out = await page.evaluate(
            "({s,id,count}) => T.initW('a', s, id, count)",
            {"s": b64(secret1), "id": id1, "count": count},
        )
        assert init_out is True, init_out

        # init validation rejects malformed material.
        bad_inits = await page.evaluate(
            """async ({id, secretB64}) => {
                const good = T.unb64(secretB64);
                const checks = [
                    {secret: new Uint8Array(31), id, count: 1},
                    {secret: new Uint8Array(33), id, count: 1},
                    {secret: Array.from(good), id, count: 1},
                    {secret: good, id: "", count: 1},
                    {secret: good, id: "../" + id.slice(3), count: 1},
                    {secret: good, id: "AAAAAAAAAAAAAAAAAAAAAB", count: 1},
                    {secret: good, id, count: 0},
                    {secret: good, id, count: 2561},
                    {secret: good, id, count: 1.5},
                    {secret: good, id, count: "3"},
                    {secret: good, id: "AAAAAAAAAAAAAAAAAAAAA=", count: 1},
                ];
                const out = [];
                for (const payload of checks) {
                    const w = RC5.worker();
                    try { await w.call("init", payload); out.push("accepted"); }
                    catch (e) { out.push("rejected"); }
                    finally { w.close(); }
                }
                return out;
            }""",
            {"id": id1, "secretB64": b64(secret1)},
        )
        assert all(x == "rejected" for x in bad_inits), bad_inits

        # sealPart is unusable before init and after close.
        pre_init = await page.evaluate(
            """async () => {
                const w = RC5.worker();
                try {
                    const m = await T.rejectMsg(() => w.call("sealPart",
                        {data: new ArrayBuffer(5), index: 1, mode: "off"}));
                    const m2 = await T.rejectMsg(() => w.call("openPart",
                        {body: new ArrayBuffer(30), index: 1, expected: 1, sha256: "0".repeat(64)}));
                    const m3 = await T.rejectMsg(() => w.call("sealManifest", {manifest: {}}));
                    const m4 = await T.rejectMsg(() => w.call("openManifest", {body: new ArrayBuffer(30)}));
                    w.close();
                    const m5 = await T.rejectMsg(() => w.call("hashStart", {}));
                    return [m, m2, m3, m4, m5];
                } finally { w.close(); }
            }"""
        )
        assert all(pre_init), pre_init

        # Invalid sealPart inputs.
        bad_seals = await page.evaluate(
            """async () => {
                const out = [];
                const one = new Uint8Array([1]);
                const bad = [
                    {data: new ArrayBuffer(0), index: 1, mode: "off"},
                    {data: new Uint8Array(4194305), index: 1, mode: "off"},
                    {data: one, index: 0, mode: "off"},
                    {data: one, index: 4, mode: "off"},
                    {data: one, index: 1.5, mode: "off"},
                    {data: one, index: "1", mode: "off"},
                    {data: one, index: 1, mode: "raw"},
                    {data: one, index: 1, mode: "gzip"},
                    {data: one, index: 1, mode: "OFF"},
                    {data: one, index: 1},
                    {data: "abc", index: 1, mode: "off"},
                ];
                for (const payload of bad) {
                    out.push(await T.rejectMsg(() =>
                        window.__workers.get("a").call("sealPart", payload)));
                }
                return out;
            }"""
        )
        assert all(bad_seals), bad_seals

        cases = [
            ("off-one", 1, "off", b"Z", "raw"),
            ("off-comp", 2, "off", compressible(65537), "raw"),
            ("force-comp", 1, "force", compressible(1000), "gzip"),
            ("force-random", 2, "force", det(65537, 20), "gzip"),
            ("auto-64k-comp", 3, "auto", compressible(65536), "gzip"),
            ("auto-64k1-comp", 1, "auto", compressible(65537), "gzip"),
            ("auto-64k1-random", 2, "auto", det(65537, 21), "raw"),
            ("auto-comp", 3, "auto", compressible(200000), "gzip"),
            ("auto-random", 1, "auto", det(200000, 22), "raw"),
        ]

        # Sampling threshold / position vectors (mirrors documented sampler).
        n = 200000
        base_data = bytearray(det(n, 23))
        w1 = sample_offsets(n, 1)
        for off in w1:
            base_data[off:off + 2048] = bytes(2048)
        cases.append(("auto-sample-positive", 1, "auto", bytes(base_data), "gzip"))

        base_data2 = bytearray(det(n, 24))
        # Zero every byte in a span except the bytes that index 1 samples.
        for r in range(32):
            start = (r * n) // 32
            end = ((r + 1) * n) // 32
            off = w1[r]
            base_data2[start:off] = bytes(off - start)
            base_data2[off + 2048:end] = bytes(end - (off + 2048))
        cases.append(("auto-sample-negative", 1, "auto", bytes(base_data2), "raw"))

        # Region where index 1 and index 2 sample different windows: part 1 sees
        # the compressible window (~3% of sample), part 2 misses it.
        w2 = sample_offsets(n, 2)
        region = next(r for r in range(32)
                      if w1[r] + 2048 <= w2[r] or w2[r] + 2048 <= w1[r])
        base_data3 = bytearray(det(n, 25))
        base_data3[w1[region]:w1[region] + 2048] = bytes(2048)
        cases.append(("auto-pos-part1", 1, "auto", bytes(base_data3), "gzip"))
        cases.append(("auto-pos-part2", 2, "auto", bytes(base_data3), "raw"))

        sealed = {}
        for name, index, mode, data, expected_enc in cases:
            res = await page.evaluate(
                "({dataB64,index,mode}) => T.sealW('a', dataB64, index, mode)",
                {"dataB64": b64(data), "index": index, "mode": mode},
            )
            sealed[name] = res
            assert res["encoding"] == expected_enc, (name, res["encoding"], expected_enc)
            body = unb64(res["body"])
            assert len(body) <= MAX_BODY and len(body) >= 30, (name, len(body))
            assert res["bodyLength"] == len(body)
            assert res["sha256"] == hashlib.sha256(body).hexdigest(), name
            assert len(res["sha256"]) == 64 and res["sha256"] == res["sha256"].lower()
            flag, payload = open_record(secret1, id1, "part", index, count, body)
            if expected_enc == "raw":
                assert flag == 0 and payload == data, name
                assert len(body) == len(data) + 29, (name, len(body))
            else:
                assert flag == 1, name
                assert gzip.decompress(payload) == data, name
                if mode == "auto":
                    assert len(payload) < len(data), name

        # Random IV each call: same input produces a different head and body.
        again = await page.evaluate(
            "({dataB64}) => T.sealW('a', dataB64, 1, 'off')",
            {"dataB64": b64(b"same input")},
        )
        first = sealed["off-one"]["body"]
        again2 = await page.evaluate(
            "({dataB64}) => T.sealW('a', dataB64, 1, 'off')",
            {"dataB64": b64(b"same input")},
        )
        b1, b2 = unb64(again["body"]), unb64(again2["body"])
        assert b1[:12] != b2[:12], "IV reused"
        assert again["sha256"] != again2["sha256"]
        assert first != again["body"]

        # max-size part acceptance with a compressible 4 MiB payload and
        # sealer/open roundtrip (body stays small, so it crosses the bridge).
        big = await page.evaluate("""async () => {
            const w = window.__workers.get("a");
            const zeros = new Uint8Array(4194304);
            const res = await w.call("sealPart", {data: zeros.buffer, index: 1, mode: "auto"}, [zeros.buffer]);
            const bodyBytes = new Uint8Array(res.body);
            const body = T.b64(bodyBytes);
            const bodyLength = bodyBytes.length;
            const sha256 = res.sha256;
            const opened = await w.call("openPart",
                {body: res.body, index: 1, expected: 4194304, sha256}, [res.body]);
            const bytes = new Uint8Array(opened);
            const d = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
            return {encoding: res.encoding, body, bodyLength,
                    sha256, openedLength: bytes.length,
                    openedHash: Array.from(d).map(b => b.toString(16).padStart(2, "0")).join("")};
        }""")
        assert big["encoding"] == "gzip"
        assert big["bodyLength"] <= MAX_BODY and big["openedLength"] == 4194304
        assert big["openedHash"] == hashlib.sha256(bytes(4194304)).hexdigest()
        big_body = unb64(big["body"])
        assert len(big_body) == big["bodyLength"]
        assert hashlib.sha256(big_body).hexdigest() == big["sha256"]
        big_flag, big_payload = open_record(secret1, id1, "part", 1, count, big_body)
        assert big_flag == 1 and gzip.decompress(big_payload) == bytes(4194304)

        # Independent vector sanity for manifest key separation (same secret/id).
        assert derive(secret1, id1, "part") != derive(secret1, id1, "manifest")
        assert derive(secret1, id1, "part") != derive(secret2, id1, "part")
        assert_no_secret_logs(logs, errors, secret1)
    finally:
        await page.close()

    # Missing CompressionStream: auto falls back to RAW, force rejects safely.
    no_gz = FixtureServer(
        "Object.defineProperty(self, 'CompressionStream', {value: undefined, configurable: true});"
    )
    try:
        page2, logs2, errors2 = await make_page(browser, no_gz.base)
        try:
            await page2.evaluate(
                "({s,id}) => T.initW('n', s, id, 1)",
                {"s": b64(secret1), "id": id1},
            )
            res_auto = await page2.evaluate(
                """async () => {
                    const data = new TextEncoder().encode("compress me ".repeat(1000));
                    const w = window.__workers.get("n");
                    const r = await w.call("sealPart", {data: data.buffer, index: 1, mode: "auto"}, [data.buffer]);
                    const body = new Uint8Array(r.body);
                    return {encoding: r.encoding, body: T.b64(body), sha256: r.sha256};
                }"""
            )
            assert res_auto["encoding"] == "raw"
            body = unb64(res_auto["body"])
            flag, payload = open_record(secret1, id1, "part", 1, 1, body)
            assert flag == 0 and payload == b"compress me " * 1000
            err = await page2.evaluate(
                """async () => {
                    const data = new TextEncoder().encode("compress me ".repeat(1000));
                    return T.rejectMsg(() => window.__workers.get("n").call(
                        "sealPart", {data: data.buffer, index: 1, mode: "force"}, [data.buffer]));
                }"""
            )
            assert err and "secret" not in err.lower(), err
            assert_no_secret_logs(logs2, errors2, secret1)
        finally:
            await page2.close()
    finally:
        no_gz.close()
    print("ok sealPart RAW/GZIP/auto/force, sampling threshold/positions, 64K+1, 4MiB, no-gzip fallback")


async def test_open_part(browser, base: str, id1: str, secret1: bytes, secret2: bytes) -> None:
    page, logs, errors = await make_page(browser, base)
    count = 3
    try:
        await page.evaluate(
            "({s,id}) => T.initW('a', s, id, 3)",
            {"s": b64(secret1), "id": id1},
        )
        # Independent Python-encrypted vectors opened by the Worker.
        raw_data = det(4096, 30)
        raw_body = seal_record(secret1, id1, "part", 2, count, 0, raw_data, nonce=b"\x01" * 12)
        gz_payload = gzip.compress(compressible(65537))
        gz_body = seal_record(secret1, id1, "part", 1, count, 1, gz_payload, nonce=b"\x02" * 12)
        small_gz_data = det(1234, 31)
        small_gz_body = seal_record(secret1, id1, "part", 3, count, 1,
                                    gzip.compress(small_gz_data))
        for body, index, expected, data in [
            (raw_body, 2, len(raw_data), raw_data),
            (gz_body, 1, 65537, compressible(65537)),
            (small_gz_body, 3, len(small_gz_data), small_gz_data),
        ]:
            sha = hashlib.sha256(body).hexdigest()
            got = await page.evaluate(
                "({body,index,expected,sha}) => T.openW('a', body, index, expected, sha)",
                {"body": b64(body), "index": index, "expected": expected, "sha": sha},
            )
            assert unb64(got) == data, f"openPart mismatch index {index}"

        # Minimal valid raw record (1 byte) with body length 30.
        one_body = seal_record(secret1, id1, "part", 1, count, 0, b"Q")
        assert len(one_body) == 30
        got = await page.evaluate(
            "({body,sha}) => T.openW('a', body, 1, 1, sha)",
            {"body": b64(one_body), "sha": hashlib.sha256(one_body).hexdigest()},
        )
        assert unb64(got) == b"Q"

        # Rejection vectors: run in page, expect an error message string.
        wrong_key_body = seal_record(secret2, id1, "part", 1, count, 0, b"hello")
        truncated = raw_body[:-1]
        tampered = bytearray(raw_body)
        tampered[20] ^= 1
        tampered = bytes(tampered)
        wrong_index_body = seal_record(secret1, id1, "part", 2, count, 0, b"hello")
        truncated_gzip = gz_body[:-2]
        # Valid encryption/authentication, but gzip expands beyond expected 1024.
        bomb_payload = gzip.compress(bytes(100000))
        bomb_body = seal_record(secret1, id1, "part", 1, count, 1, bomb_payload)
        bad_flag_body = seal_record(secret1, id1, "part", 1, count, 2, b"abc")
        size_mismatch_body = seal_record(secret1, id1, "part", 1, count, 0, b"abcd")
        gzip_short_body = seal_record(secret1, id1, "part", 1, count, 1,
                                      gzip.compress(b"short"))
        bad_gzip_body = seal_record(secret1, id1, "part", 1, count, 1, b"not a gzip stream")
        truncated_valid_gzip = gzip.compress(compressible(5000))[:-4]
        truncated_gzip_stream = seal_record(secret1, id1, "part", 1, count, 1,
                                            truncated_valid_gzip)

        reject_cases = [
            ("wrong-key", b64(wrong_key_body), 1, 5, hashlib.sha256(wrong_key_body).hexdigest()),
            ("wrong-index", b64(wrong_index_body), 3, 5, hashlib.sha256(wrong_index_body).hexdigest()),
            ("wrong-sha", b64(raw_body), 2, len(raw_data), "0" * 64),
            ("uppercase-sha", b64(raw_body), 2, len(raw_data),
             hashlib.sha256(raw_body).hexdigest().upper()),
            ("truncated-sha", b64(truncated), 2, len(raw_data),
             hashlib.sha256(truncated).hexdigest()),
            ("tampered-sha", b64(tampered), 2, len(raw_data),
             hashlib.sha256(tampered).hexdigest()),
            ("truncated-gzip", b64(truncated_gzip), 1, 65537,
             hashlib.sha256(truncated_gzip).hexdigest()),
            ("gzip-too-long", b64(bomb_body), 1, 1024,
             hashlib.sha256(bomb_body).hexdigest()),
            ("gzip-short", b64(gzip_short_body), 1, 10,
             hashlib.sha256(gzip_short_body).hexdigest()),
            ("gzip-invalid", b64(bad_gzip_body), 1, 5,
             hashlib.sha256(bad_gzip_body).hexdigest()),
            ("gzip-truncated-stream", b64(truncated_gzip_stream), 1, 5000,
             hashlib.sha256(truncated_gzip_stream).hexdigest()),
            ("raw-expected-small", b64(size_mismatch_body), 1, 3,
             hashlib.sha256(size_mismatch_body).hexdigest()),
            ("raw-expected-large", b64(size_mismatch_body), 1, 5,
             hashlib.sha256(size_mismatch_body).hexdigest()),
            ("bad-flag", b64(bad_flag_body), 1, 3,
             hashlib.sha256(bad_flag_body).hexdigest()),
            ("bad-index-0", b64(one_body), 0, 1, hashlib.sha256(one_body).hexdigest()),
            ("bad-index-4", b64(one_body), 4, 1, hashlib.sha256(one_body).hexdigest()),
            ("bad-expected-0", b64(one_body), 1, 0, hashlib.sha256(one_body).hexdigest()),
            ("bad-expected-big", b64(one_body), 1, 4194305,
             hashlib.sha256(one_body).hexdigest()),
            ("bad-sha-format", b64(one_body), 1, 1, "xyz"),
            ("body-too-short", b64(b"x" * 29), 1, 1, hashlib.sha256(b"x" * 29).hexdigest()),
        ]
        results = await page.evaluate(
            """async (cases) => {
                const out = [];
                for (const c of cases) {
                    out.push([c[0], await T.rejectMsg(() =>
                        T.openW('a', c[1], c[2], c[3], c[4]))]);
                }
                return out;
            }""",
            reject_cases,
        )
        for name, msg in results:
            assert msg, f"openPart accepted rejected vector {name}"

        # Oversized body rejection (no need to hash 4 MiB of zeros in Python).
        oversize = await page.evaluate("""async () => {
            const body = new ArrayBuffer(4259870);
            const sha = "0".repeat(64);
            return T.rejectMsg(() => window.__workers.get("a").call(
                "openPart", {body, index: 1, expected: 1, sha256: sha}, [body]));
        }""")
        assert oversize

        # Swapped sealed bodies between indices.
        sealed1 = await page.evaluate(
            "({d}) => T.sealW('a', d, 1, 'off')",
            {"d": b64(det(100, 32))},
        )
        sealed2 = await page.evaluate(
            "({d}) => T.sealW('a', d, 2, 'off')",
            {"d": b64(det(100, 33))},
        )
        swap_err = await page.evaluate(
            """async ({b1, s1}) => {
                return T.rejectMsg(() => T.openW('a', b1, 2, 100, s1));
            }""",
            {"b1": sealed1["body"], "s1": sealed1["sha256"]},
        )
        assert swap_err
        assert sealed2["sha256"] != sealed1["sha256"]

        # Wrong count in worker state rejects a body bound to count=3.
        wrong_count_err = await page.evaluate(
            """async ({s,id,body,sha}) => {
                const w = RC5.worker();
                const secret = T.unb64(s);
                await w.call("init", {secret, id, count: 2});
                const u = T.unb64(body);
                let msg = null;
                try {
                    await w.call("openPart", {body: u.buffer, index: 2, expected: 4096, sha256: sha}, [u.buffer]);
                } catch (e) { msg = String(e && e.message || e); }
                finally { w.close(); }
                return msg;
            }""",
            {"s": b64(secret1), "id": id1, "body": b64(raw_body),
             "sha": hashlib.sha256(raw_body).hexdigest()},
        )
        assert wrong_count_err

        assert_no_secret_logs(logs, errors, secret1)
    finally:
        await page.close()
    print("ok openPart independent vectors + wrong key/index/count/swap/truncate/gzip-bomb")


async def test_manifest(browser, base: str, id1: str, secret1: bytes, secret2: bytes) -> None:
    page, logs, errors = await make_page(browser, base)
    count = 3
    size = 4194304 * 2 + 12345
    try:
        await page.evaluate(
            "({s,id}) => T.initW('a', s, id, 3)",
            {"s": b64(secret1), "id": id1},
        )
        part_sha_a = "a" * 64
        part_sha_b = hashlib.sha256(b"b").hexdigest()
        part_sha_c = "0123456789abcdef" * 4
        manifest = {
            "version": "e2ee-v1",
            "id": id1,
            "name": "báo cáo (cuối).txt",
            "mime": "text/plain",
            "size": size,
            "sha256": hashlib.sha256(b"original").hexdigest(),
            "count": count,
            "parts": [
                {"storedSize": 4194304 + 29, "sha256": part_sha_a},
                {"storedSize": 30, "sha256": part_sha_b},
                {"storedSize": MAX_BODY, "sha256": part_sha_c},
            ],
        }
        sealed_b64 = await page.evaluate(
            "manifest => T.sealManifestW('a', manifest)",
            manifest,
        )
        sealed_body = unb64(sealed_b64)
        assert 30 <= len(sealed_body) <= MAX_MANIFEST_BODY
        flag, payload = open_record(secret1, id1, "manifest", 0, count, sealed_body)
        assert flag == 0
        assert json.loads(payload.decode("utf-8")) == manifest

        sealed_again = unb64(await page.evaluate(
            "manifest => T.sealManifestW('a', manifest)", manifest))
        assert sealed_again[:12] != sealed_body[:12]

        # Worker opens Python-encrypted manifest and returns verified object.
        py_manifest_body = seal_record(
            secret1, id1, "manifest", 0, count, 0,
            json.dumps(manifest, ensure_ascii=False, separators=(",", ":")).encode("utf-8"),
        )
        opened = await page.evaluate(
            "body => T.openManifestW('a', body)",
            b64(py_manifest_body),
        )
        assert opened == manifest, opened

        # sealPart / openPart manifest path is separate from part key.
        part_key_body = seal_record(secret1, id1, "part", 0, count, 0, b"{}")
        reject_manifest_bodies = [
            ("wrong-key", seal_record(secret2, id1, "manifest", 0, count, 0, b"{}")),
            ("part-aad", part_key_body),
            ("wrong-index-aad", seal_record(secret1, id1, "manifest", 1, count, 0, b"{}")),
            ("wrong-count-aad", seal_record(secret1, id1, "manifest", 0, count, 0, b"{}", aad_count=2)),
            ("tampered", py_manifest_body[:-1] + bytes([py_manifest_body[-1] ^ 1])),
            ("truncated", py_manifest_body[:-1]),
            ("flag-gzip", seal_record(secret1, id1, "manifest", 0, count, 1, b"{}")),
            ("flag-bad", seal_record(secret1, id1, "manifest", 0, count, 2, b"{}")),
            ("bad-utf8", seal_record(secret1, id1, "manifest", 0, count, 0, b"\xff\xfe")),
            ("not-json", seal_record(secret1, id1, "manifest", 0, count, 0, b"hello")),
            ("oversized", seal_record(secret1, id1, "manifest", 0, count, 0, b" " * MAX_MANIFEST_BODY)),
            ("short-body", b"x" * 29),
        ]
        assert count == 3
        # Wrong key: use a worker initialized with secret2.
        await page.evaluate(
            "({s,id}) => T.initW('b', s, id, 3)",
            {"s": b64(secret2), "id": id1},
        )
        results = await page.evaluate(
            """async (cases) => {
                const out = [];
                for (const c of cases) {
                    const key = c[0] === "wrong-key" ? "b" : "a";
                    out.push([c[0], await T.rejectMsg(() => T.openManifestW(key, c[1]))]);
                }
                return out;
            }""",
            [[name, b64(body)] for name, body in reject_manifest_bodies],
        )
        for name, msg in results:
            assert msg, f"openManifest accepted {name}"

        # Schema / metadata validation with correctly authenticated payloads.
        def enc(obj):
            raw = obj if isinstance(obj, bytes) else json.dumps(obj, ensure_ascii=False,
                                                              separators=(",", ":")).encode("utf-8")
            return b64(seal_record(secret1, id1, "manifest", 0, count, 0, raw))

        def mutated(**changes):
            obj = json.loads(json.dumps(manifest))
            obj.update(changes)
            return obj

        schema_bad = {
            "wrong-version": mutated(version="e2ee-v1.1"),
            "wrong-id": mutated(id=base64url(bytes(range(1, 17)))),
            "wrong-count": mutated(count=2),
            "count-mismatch-size": mutated(size=4194304 * 3 + 1),
            "size-zero": mutated(size=0),
            "size-too-big": mutated(size=MAX_SIZE + 1),
            "size-float": mutated(size=123.5),
            "bad-sha": mutated(sha256="ABCDEF" * 8),
            "bad-sha-short": mutated(sha256="abcd"),
            "parts-short": mutated(parts=manifest["parts"][:2]),
            "parts-long": mutated(parts=manifest["parts"] + [manifest["parts"][0]]),
            "part-stored-29": mutated(parts=[{"storedSize": 29, "sha256": part_sha_a}] + manifest["parts"][1:]),
            "part-stored-too-big": mutated(parts=manifest["parts"][:2] + [{"storedSize": MAX_BODY + 1, "sha256": part_sha_a}]),
            "part-stored-float": mutated(parts=[{"storedSize": 30.5, "sha256": part_sha_a}] + manifest["parts"][1:]),
            "part-sha-upper": mutated(parts=[{"storedSize": 30, "sha256": "F" * 64}] + manifest["parts"][1:]),
            "part-extra-key": mutated(parts=[{"storedSize": 30, "sha256": part_sha_a, "x": 1}] + manifest["parts"][1:]),
            "name-empty": mutated(name=""),
            "name-slash": mutated(name="a/b.txt"),
            "name-backslash": mutated(name="a\\b.txt"),
            "name-traversal": mutated(name=".."),
            "name-dot": mutated(name="."),
            "name-nul": mutated(name="evil\u0000.txt"),
            "name-control": mutated(name="evil\u001f.txt"),
            "name-too-long": mutated(name="x" * 300),
            "name-wrong-type": mutated(name=5),
            "mime-wrong-type": mutated(mime=[]),
            "mime-control": mutated(mime="text/plain\r\nX: y"),
            "extra-top-key": mutated(extra=1),
            "missing-mime": {k: v for k, v in manifest.items() if k != "mime"},
            "array-json": [1, 2, 3],
            "null-json": None,
        }
        schema_cases = [(name, enc(obj)) for name, obj in schema_bad.items()]
        schema_results = await page.evaluate(
            """async (cases) => {
                const out = [];
                for (const c of cases) {
                    out.push([c[0], await T.rejectMsg(() => T.openManifestW('a', c[1]))]);
                }
                return out;
            }""",
            schema_cases,
        )
        for name, msg in schema_results:
            assert msg, f"openManifest accepted invalid manifest {name}"

        # sealManifest validates its input too.
        seal_bad = [
            mutated(version="nope"),
            mutated(parts=[{"storedSize": 29, "sha256": part_sha_a}] + manifest["parts"][1:]),
            mutated(name="../escape"),
            mutated(size=MAX_SIZE + 1),
        ]
        seal_results = await page.evaluate(
            """async (cases) => {
                const out = [];
                for (const m of cases) {
                    out.push(await T.rejectMsg(() => T.sealManifestW('a', m)));
                }
                return out;
            }""",
            seal_bad,
        )
        assert all(seal_results), seal_results

        # Name/emoji and minimum manifest roundtrip.
        small_manifest = {
            "version": "e2ee-v1", "id": id1, "name": "x.bin", "mime": "",
            "size": 1, "sha256": hashlib.sha256(b"x").hexdigest(),
            "count": 1,
            "parts": [{"storedSize": 30, "sha256": hashlib.sha256(b"y").hexdigest()}],
        }
        await page.evaluate(
            "({s,id}) => T.initW('c', s, id, 1)",
            {"s": b64(secret1), "id": id1},
        )
        small_body = unb64(await page.evaluate(
            "m => T.sealManifestW('c', m)", small_manifest))
        small_open = await page.evaluate(
            "b => T.openManifestW('c', b)", b64(small_body))
        assert small_open == small_manifest
        assert_no_secret_logs(logs, errors, secret1)
    finally:
        await page.close()
    print("ok sealManifest/openManifest independent vectors, schema and unsafe metadata checks")


async def test_api_notes(browser, base: str, id1: str, secret1: bytes) -> None:
    """Check worker wrapper contract: concurrent calls, transfers, close, filtered errors."""
    page, logs, errors = await make_page(browser, base)
    try:
        result = await page.evaluate(
            """async ({s, id}) => {
                const w = RC5.worker();
                const out = {};
                out.apiKeys = Object.keys(w).sort();
                const secret = T.unb64(s);
                out.init = await w.call("init", {secret, id, count: 2});
                // Fire three seal calls concurrently; all must resolve.
                const make = (n) => {
                    const data = new Uint8Array(50000 + n);
                    data.fill(n);
                    return w.call("sealPart", {data: data.buffer, index: n, mode: "off"}, [data.buffer]);
                };
                const parts = await Promise.all([make(1), make(2)]);
                out.concurrent = parts.map(p => [p.encoding, p.sha256.length, p.body.byteLength]);
                out.unknownOp = await T.rejectMsg(() => w.call("bogus", {}));
                out.badPayload = await T.rejectMsg(() => w.call("sealPart", null));
                w.close();
                out.afterClose = await T.rejectMsg(() => w.call("hashStart", {}));
                out.secondClose = (() => { try { w.close(); return "ok"; } catch (e) { return "threw"; } })();
                return out;
            }""",
            {"s": b64(secret1), "id": id1},
        )
        assert result["apiKeys"] == ["call", "close"], result["apiKeys"]
        assert result["init"] is True
        assert result["concurrent"] == [
            ["raw", 64, 50000 + 1 + 29],
            ["raw", 64, 50000 + 2 + 29],
        ], result["concurrent"]
        assert result["unknownOp"] and result["badPayload"] and result["afterClose"]
        assert result["secondClose"] in ("ok", "threw")
        assert_no_secret_logs(logs, errors, secret1)
    finally:
        await page.close()
    print("ok RC5.worker call/close contract, concurrent calls, filtered errors")


async def main() -> None:
    check_files()
    test_vendor()

    id1 = base64url(bytes(range(16)))
    id2 = base64url(bytes(range(16, 32)))
    assert len(id1) == 22 and len(id2) == 22
    secret1 = bytes(range(32))
    secret2 = hashlib.sha256(b"rc5-other-secret").digest()
    assert len(secret1) == 32 and len(secret2) == 32

    try:
        from playwright.async_api import async_playwright
    except Exception as exc:  # pragma: no cover
        print(f"FAIL: missing Worker test dependency playwright: {exc}")
        raise SystemExit(1)

    fixture = FixtureServer()
    try:
        async with async_playwright() as pw:
            browser = await pw.chromium.launch(headless=True)
            try:
                await test_supported_and_links(browser, fixture.base, id1, secret1)
                await test_hash(browser, fixture.base, id1, secret1)
                await test_init_and_seal(browser, fixture.base, id1, secret1, secret2)
                await test_open_part(browser, fixture.base, id1, secret1, secret2)
                await test_manifest(browser, fixture.base, id1, secret1, secret2)
                await test_api_notes(browser, fixture.base, id1, secret1)
            finally:
                await browser.close()
    finally:
        fixture.close()
    print("RC5 CRYPTO TESTS OK")


if __name__ == "__main__":
    asyncio.run(main())
