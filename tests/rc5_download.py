"""Task 4 tests: verified encrypted browser downloads (rc.5 e2ee-v1).

Runs the real web/d.html + web/app_download.js + web/rc5.js + Worker in
headless Chromium against an isolated loopback fixture server. Fixture
transfers are produced from Python's independent cryptography helpers, not
from the browser code under test.

Run: python -B tests/rc5_download.py
"""
from __future__ import annotations

import asyncio
import base64
import gzip
import hashlib
import json
import math
import os
import random
import re
import socket
import sys
import tempfile
import threading
import time
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

ROOT = Path(__file__).resolve().parent.parent
WEB = ROOT / "web"
D_HTML = WEB / "d.html"
APP_DOWNLOAD_JS = WEB / "app_download.js"

MAX_PART = 4 * 1024 * 1024
MAX_BODY = MAX_PART + 64 * 1024 + 29
MAX_MANIFEST = 512 * 1024
MAX_INFO_BODY = 64 * 1024
MAX_SIZE = 10 * 1024 * 1024 * 1024
MAX_BLOB = 64 * 1024 * 1024
WRONG_HASH = "0" * 64

HTML_CSP = (
    "default-src 'self'; script-src 'self'; worker-src 'self'; connect-src 'self'; "
    "img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'; "
    "media-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; "
    "frame-ancestors 'none'"
)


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
) -> bytes:
    nonce = os.urandom(12)
    key = derive(secret, upload_id, kind)
    ct = AESGCM(key).encrypt(nonce, bytes([flag]) + payload, aad(upload_id, kind, index, count))
    return nonce + ct


def base64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def det(n: int, seed: int) -> bytes:
    return random.Random(seed).randbytes(n)


def compressible(n: int) -> bytes:
    phrase = b"The quick brown fox jumps over the lazy dog. 0123456789\n"
    return (phrase * ((n // len(phrase)) + 1))[:n]


def quote_etag(ciphertext: bytes) -> str:
    return '"' + hashlib.sha256(ciphertext).hexdigest() + '"'


def secret_forms(secret: bytes) -> set[str]:
    return {
        secret.hex(),
        base64url(secret),
        base64.b64encode(secret).decode("ascii").rstrip("="),
    }


def json_bytes(obj) -> bytes:
    return json.dumps(obj, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


RESERVED_WINDOWS = {
    "CON", "PRN", "AUX", "NUL",
    *(f"COM{i}" for i in range(1, 10)),
    *(f"LPT{i}" for i in range(1, 10)),
}


def sanitize_name(name: str) -> str:
    """Test mirror of the page's cross-platform save-name sanitizer."""
    out = re.sub(r'[<>:"/\\|?*\x00-\x1f\x7f]', "_", name)
    out = out.strip(" ")
    out = out.rstrip(". ")
    if not out:
        out = "download.bin"
    base = out.split(".", 1)[0].rstrip(" .").upper()
    if base in RESERVED_WINDOWS:
        out = "_" + out
    return out


# ---------------------------------------------------------------------------
# Isolated loopback fixture server
# ---------------------------------------------------------------------------
@dataclass
class Transfer:
    id: str
    secret: bytes
    manifest: dict
    parts: list[bytes]
    manifest_body: bytes
    etag: str
    size: int
    expires_at: int
    download_limit: int = 0
    downloads: int = 0
    info_status: int = 200
    info_override: dict | None = None
    info_raw_bytes: bytes | None = None
    gzip_info: bool = False
    gzip_queue: bool = False
    info_network_error: bool = False
    manifest_network_error: bool = False
    info_delay: float = 0.0
    manifest_delay: float = 0.0
    manifest_status: int = 200
    manifest_override: bytes | None = None
    manifest_gzip: bool = False
    stream_actions: list[dict] = field(default_factory=list)
    queue_wait_polls: int = 0
    queue_remaining: int = 0
    queue_started: bool = False
    stream_count: int = 0

    @property
    def ciphertext(self) -> bytes:
        return b"".join(self.parts)


class QuietHTTPServer(ThreadingHTTPServer):
    daemon_threads = True

    def handle_error(self, request, client_address):  # noqa: D401
        # Client aborts / fault-injection closes are expected in these tests.
        return


class FixtureServer:
    def __init__(self):
        self.lock = threading.RLock()
        self.transfers: dict[str, Transfer] = {}
        self.requests: list[dict] = []
        self.stream_log: list[dict] = []
        self.tokens: dict[str, dict] = {}
        self.token_seq = 0
        self.queue_tickets: dict[str, str] = {}
        self.seq = 0
        fixture = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):
                return

            def do_GET(self):
                fixture.route(self, "GET")

            def do_HEAD(self):
                fixture.route(self, "HEAD")

            def do_POST(self):
                fixture.route(self, "POST")

            def do_DELETE(self):
                fixture.route(self, "DELETE")

        self.httpd = QuietHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()
        self.base = f"http://127.0.0.1:{self.httpd.server_address[1]}"

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        self.thread.join(timeout=5)

    # --- helpers ---------------------------------------------------------
    def new_id(self) -> str:
        with self.lock:
            self.seq += 1
            digest = hashlib.sha256(f"rc5-download-fixture-{self.seq}".encode()).digest()
        return base64url(digest[:16])

    def add_transfer(self, tr: Transfer) -> Transfer:
        with self.lock:
            assert tr.id not in self.transfers
            self.transfers[tr.id] = tr
        return tr

    def info_requests(self, transfer_id: str | None = None) -> list[dict]:
        with self.lock:
            return [
                r for r in self.requests
                if r["path"].startswith("/api/downloads/")
                and (transfer_id is None or r["path"] == f"/api/downloads/{transfer_id}")
                and (r["query"].get("info") == ["1"] or r["path"].endswith("/info"))
            ]

    def manifest_requests(self, transfer_id: str) -> list[dict]:
        with self.lock:
            return [
                r for r in self.requests
                if r["path"] == f"/api/downloads/{transfer_id}"
                and r["query"].get("manifest") == ["1"]
            ]

    def queue_requests(self, transfer_id: str) -> list[dict]:
        with self.lock:
            return [
                r for r in self.requests
                if r["path"] in (f"/api/downloads/{transfer_id}/queue", f"/api/downloads/{transfer_id}")
                and (r["path"].endswith("/queue") or r["query"].get("queue") == ["1"])
            ]

    def queue_acquire_requests(self, transfer_id: str) -> list[dict]:
        with self.lock:
            return [
                r for r in self.requests
                if r["path"] == f"/api/downloads/{transfer_id}/queue"
            ]

    def stream_requests(self, transfer_id: str) -> list[dict]:
        with self.lock:
            return [
                r for r in self.requests
                if r["path"] == f"/api/downloads/{transfer_id}"
                and r["query"].get("info") != ["1"]
                and r["query"].get("manifest") != ["1"]
            ]

    def queue_poll_requests(self) -> list[dict]:
        with self.lock:
            return [r for r in self.requests if r["path"].startswith("/api/queue/") and r["path"] != "/api/queue/status"]

    def download_api_count(self) -> int:
        with self.lock:
            return sum(1 for r in self.requests if r["path"].startswith("/api/downloads/"))

    def make_transfer(
        self,
        *,
        name: str = "sample.txt",
        mime: str = "application/octet-stream",
        data: bytes | None = None,
        parts_plain: list[bytes] | None = None,
        flags: list[str] | None = None,
        sha_override: str | None = None,
    ) -> Transfer:
        if parts_plain is None:
            assert data is not None
            count = math.ceil(len(data) / MAX_PART)
            assert 1 <= count <= 2560
            parts_plain = [data[i * MAX_PART:(i + 1) * MAX_PART] for i in range(count)]
        else:
            data = b"".join(parts_plain)
            count = len(parts_plain)
            assert count == math.ceil(len(data) / MAX_PART)
            assert all(1 <= len(p) <= MAX_PART for p in parts_plain)
        assert flags is None or len(flags) == count
        usage = flags or ["raw"] * count
        tid = self.new_id()
        secret = hashlib.sha256(f"secret-{tid}".encode()).digest()
        bodies: list[bytes] = []
        for i, (plain, mode) in enumerate(zip(parts_plain, usage), start=1):
            if mode == "gzip":
                payload = gzip.compress(plain, mtime=0)
                flag = 1
            else:
                payload = plain
                flag = 0
            body = seal_record(secret, tid, "part", i, count, flag, payload)
            assert 30 <= len(body) <= MAX_BODY
            bodies.append(body)
        manifest = {
            "version": "e2ee-v1",
            "id": tid,
            "name": name,
            "mime": mime,
            "size": len(data),
            "sha256": sha_override if sha_override is not None else hashlib.sha256(data).hexdigest(),
            "count": count,
            "parts": [
                {"storedSize": len(body), "sha256": hashlib.sha256(body).hexdigest()}
                for body in bodies
            ],
        }
        manifest_body = seal_record(
            secret, tid, "manifest", 0, count, 0, json_bytes(manifest)
        )
        assert 30 <= len(manifest_body) <= MAX_MANIFEST
        tr = Transfer(
            id=tid,
            secret=secret,
            manifest=manifest,
            parts=bodies,
            manifest_body=manifest_body,
            etag=quote_etag(b"".join(bodies)),
            size=sum(len(b) for b in bodies),
            expires_at=int(time.time()) + 3600,
        )
        return self.add_transfer(tr)

    def make_large_preflight_transfer(self, *, name: str = "huge.bin") -> Transfer:
        """Metadata-consistent >64 MiB manifest; the stream is never allowed."""
        tid = self.new_id()
        secret = hashlib.sha256(f"secret-{tid}".encode()).digest()
        count = math.ceil((MAX_BLOB + 1) / MAX_PART)
        assert count == 17
        parts = [bytes([i % 256]) * 30 for i in range(count)]
        manifest = {
            "version": "e2ee-v1",
            "id": tid,
            "name": name,
            "mime": "application/octet-stream",
            "size": MAX_BLOB + 1,
            "sha256": hashlib.sha256(b"large fixture original").hexdigest(),
            "count": count,
            "parts": [
                {"storedSize": len(body), "sha256": hashlib.sha256(body).hexdigest()}
                for body in parts
            ],
        }
        assert math.ceil(manifest["size"] / MAX_PART) == count
        manifest_body = seal_record(secret, tid, "manifest", 0, count, 0, json_bytes(manifest))
        assert 30 <= len(manifest_body) <= MAX_MANIFEST
        tr = Transfer(
            id=tid,
            secret=secret,
            manifest=manifest,
            parts=parts,
            manifest_body=manifest_body,
            etag=quote_etag(b"".join(parts)),
            size=sum(len(b) for b in parts),
            expires_at=int(time.time()) + 3600,
        )
        return self.add_transfer(tr)

    def refresh_ciphertext(self, tr: Transfer) -> None:
        tr.etag = quote_etag(tr.ciphertext)
        tr.size = len(tr.ciphertext)

    def info_json(self, tr: Transfer) -> dict:
        return {
            "version": "e2ee-v1",
            "id": tr.id,
            "count": len(tr.parts),
            "size": tr.size,
            "etag": tr.etag,
            "expiresAt": tr.expires_at,
            "expiryDays": 7,
            "downloads": tr.downloads,
            "downloadLimit": tr.download_limit,
        }

    # --- HTTP helpers ----------------------------------------------------
    @staticmethod
    def write_raw(handler, status, headers, body: bytes, *, head=False):
        handler.send_response(status)
        for key, value in headers.items():
            handler.send_header(key, value)
        handler.end_headers()
        if not head and body:
            try:
                handler.wfile.write(body)
                handler.wfile.flush()
            except (BrokenPipeError, ConnectionResetError):
                handler.close_connection = True

    def send_json_bytes(self, handler, status, body, method, *, gzip_encoding=False):
        if gzip_encoding:
            body = gzip.compress(body, mtime=0)
        headers = {
            "Content-Type": "application/json",
            "Cache-Control": "no-store",
            "X-Content-Type-Options": "nosniff",
        }
        if gzip_encoding:
            headers["Content-Encoding"] = "gzip"
        headers["Content-Length"] = str(len(body))
        self.write_raw(handler, status, headers, body, head=(method == "HEAD"))

    def send_json(self, handler, status, obj, method, *, gzip_encoding=False):
        self.send_json_bytes(
            handler, status, json.dumps(obj, ensure_ascii=False, separators=(",", ":")).encode("utf-8"),
            method, gzip_encoding=gzip_encoding,
        )

    def send_json_error(self, handler, status, code, message, method):
        self.send_json(handler, status, {"error": {"code": code, "message": message}}, method)

    @staticmethod
    def abort_without_response(handler):
        handler.close_connection = True
        try:
            handler.connection.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        try:
            handler.connection.close()
        except OSError:
            pass

    # --- routing ---------------------------------------------------------
    def route(self, handler: BaseHTTPRequestHandler, method: str):
        raw = handler.path
        split = urlsplit(raw)
        path = split.path
        query = parse_qs(split.query, keep_blank_values=True)
        headers = {k.lower(): v for k, v in handler.headers.items()}
        with self.lock:
            self.requests.append({
                "method": method,
                "raw_path": raw,
                "path": path,
                "query": query,
                "headers": headers,
            })

        if path.startswith("/d/"):
            self.serve_html(handler, method)
            return
        if path.startswith("/assets/"):
            self.serve_asset(handler, method, path)
            return
        if path == "/":
            self.serve_html(handler, method, file=WEB / "index.html")
            return
        if path == "/api/queue/status":
            self.serve_lane_status(handler, method)
            return
        if path.startswith("/api/queue/"):
            self.serve_queue_ticket(handler, method, path)
            return
        if path.startswith("/api/downloads/"):
            self.serve_download_api(handler, method, path, query, headers)
            return
        self.send_json_error(handler, 404, "not_found", "not found", method)

    def serve_html(self, handler, method, file: Path = D_HTML):
        try:
            body = file.read_bytes().replace(b"{{VERSION}}", b"rc5-test")
        except OSError:
            self.send_json_error(handler, 404, "not_found", "not found", method)
            return
        headers = {
            "Content-Type": "text/html; charset=utf-8",
            "Content-Security-Policy": HTML_CSP,
            "X-Frame-Options": "DENY",
            "Referrer-Policy": "no-referrer",
            "X-Content-Type-Options": "nosniff",
            "Cache-Control": "no-cache",
            "Content-Length": str(len(body)),
        }
        self.write_raw(handler, 200, headers, body, head=(method == "HEAD"))

    def serve_asset(self, handler, method, path: str):
        rel = path[len("/assets/"):]
        if not rel or "\\" in rel or any(part in ("", ".", "..") for part in rel.split("/")):
            self.send_json_error(handler, 404, "not_found", "not found", method)
            return
        target = (WEB / rel).resolve()
        if not target.is_relative_to(WEB.resolve()) or not target.is_file():
            self.send_json_error(handler, 404, "not_found", "not found", method)
            return
        ext = target.suffix.lower()
        ctype = {
            ".js": "text/javascript; charset=utf-8",
            ".css": "text/css; charset=utf-8",
            ".html": "text/html; charset=utf-8",
            ".svg": "image/svg+xml",
            ".ttf": "font/ttf",
            ".mp3": "audio/mpeg",
        }.get(ext, "application/octet-stream")
        body = target.read_bytes()
        headers = {
            "Content-Type": ctype,
            "Cache-Control": "no-cache, max-age=0, must-revalidate",
            "X-Content-Type-Options": "nosniff",
            "Content-Length": str(len(body)),
        }
        self.write_raw(handler, 200, headers, body, head=(method == "HEAD"))

    def serve_lane_status(self, handler, method):
        self.send_json(handler, 200, {
            "upload": {"active": 0, "waiting": 0, "capacity": 1},
            "download": {"active": 0, "waiting": 0, "capacity": 1},
        }, method)

    def serve_queue_ticket(self, handler, method, path: str):
        ticket = path[len("/api/queue/"):]
        if method == "DELETE":
            with self.lock:
                self.queue_tickets.pop(ticket, None)
            handler.send_response(204)
            handler.send_header("Content-Length", "0")
            handler.end_headers()
            return
        if method != "GET":
            self.send_json_error(handler, 405, "method_not_allowed", "method not allowed", method)
            return
        with self.lock:
            tid = self.queue_tickets.get(ticket)
            tr = self.transfers.get(tid) if tid else None
            if tr is None:
                self.send_json(handler, 410, {"state": "expired"}, method)
                return
            if not tr.queue_started:
                tr.queue_started = True
                tr.queue_remaining = tr.queue_wait_polls - 1
                state = "waiting"
            elif tr.queue_remaining > 0:
                tr.queue_remaining -= 1
                state = "waiting"
            else:
                state = "active"
            status = {
                "ticketId": ticket,
                "lane": "download",
                "state": state,
                "position": 1 if state == "waiting" else 0,
                "waiting": 1 if state == "waiting" else 0,
                "active": 1 if state == "active" else 0,
                "capacity": 1,
                "etaSeconds": 3 if state == "waiting" else None,
            }
            gzip_encoding = tr.gzip_queue
        self.send_json(handler, 200, status, method, gzip_encoding=gzip_encoding)

    def serve_download_api(self, handler, method, path: str, query: dict, headers: dict):
        rest = path[len("/api/downloads/"):].rstrip("/")
        queue_only = rest.endswith("/queue")
        legacy_info = rest.endswith("/info")
        if queue_only:
            rest = rest[:-len("/queue")]
        elif legacy_info:
            rest = rest[:-len("/info")]
        if not rest or "/" in rest:
            self.send_json_error(handler, 404, "not_found", "not found", method)
            return
        tid = rest
        with self.lock:
            tr = self.transfers.get(tid)
        if tr is None:
            self.send_json_error(handler, 404, "not_found", "not found", method)
            return

        info_only = query.get("info", [""])[0] == "1" or legacy_info
        manifest_only = query.get("manifest", [""])[0] == "1"
        if queue_only and not info_only and not manifest_only:
            self.serve_queue_acquire(handler, method, tr)
            return
        if info_only:
            self.serve_info(handler, method, tr)
            return
        if manifest_only:
            self.serve_manifest(handler, method, tr)
            return
        self.serve_stream(handler, method, tr, query, headers)

    def serve_info(self, handler, method, tr: Transfer):
        if tr.info_delay > 0:
            time.sleep(tr.info_delay)
        if tr.info_network_error:
            self.abort_without_response(handler)
            return
        if tr.info_status != 200:
            code = "expired" if tr.info_status == 410 else "not_found"
            self.send_json_error(handler, tr.info_status, code, code, method)
            return
        with self.lock:
            if tr.info_raw_bytes is not None:
                body = tr.info_raw_bytes
            else:
                obj = dict(tr.info_override) if tr.info_override is not None else self.info_json(tr)
                body = json_bytes(obj)
            gzip_encoding = tr.gzip_info
        self.send_json_bytes(handler, 200, body, method, gzip_encoding=gzip_encoding)

    def serve_manifest(self, handler, method, tr: Transfer):
        if tr.manifest_delay > 0:
            time.sleep(tr.manifest_delay)
        if tr.manifest_network_error:
            self.abort_without_response(handler)
            return
        if tr.manifest_status != 200:
            self.send_json_error(handler, tr.manifest_status, "not_found", "manifest unavailable", method)
            return
        with self.lock:
            body = tr.manifest_override if tr.manifest_override is not None else tr.manifest_body
            gzip_encoding = tr.manifest_gzip
        if gzip_encoding:
            body = gzip.compress(body, mtime=0)
        headers = {
            "Content-Type": "application/octet-stream",
            "Cache-Control": "private, no-store, no-transform",
            "X-Content-Type-Options": "nosniff",
            "Content-Length": str(len(body)),
        }
        if gzip_encoding:
            headers["Content-Encoding"] = "gzip"
        self.write_raw(handler, 200, headers, body, head=(method == "HEAD"))

    def serve_queue_acquire(self, handler, method, tr: Transfer):
        if method not in ("POST", "GET"):
            self.send_json_error(handler, 405, "method_not_allowed", "method not allowed", method)
            return
        with self.lock:
            ticket = "q-" + tr.id
            self.queue_tickets[ticket] = tr.id
            if tr.queue_wait_polls > 0 and not tr.queue_started:
                state = "waiting"
                tr.queue_remaining = tr.queue_wait_polls
            else:
                state = "active"
            status = {
                "ticketId": ticket,
                "lane": "download",
                "state": state,
                "position": 1 if state == "waiting" else 0,
                "waiting": 1 if state == "waiting" else 0,
                "active": 1 if state == "active" else 0,
                "capacity": 1,
                "etaSeconds": 3 if state == "waiting" else None,
            }
            gzip_encoding = tr.gzip_queue
        self.send_json(handler, 202 if state == "waiting" else 200, status, method, gzip_encoding=gzip_encoding)

    def parse_range(self, header: str | None, total: int):
        if not header:
            return 0, total - 1, False, True
        m = re.fullmatch(r"bytes=(\d+)-(\d*)", header.strip())
        if not m:
            return 0, total - 1, False, False
        start = int(m.group(1))
        end = int(m.group(2)) if m.group(2) else total - 1
        if start > end or end >= total:
            return start, end, True, False
        return start, end, True, True

    def issue_token(self, tr: Transfer, start: int, remaining: int) -> str:
        self.token_seq += 1
        token = f"resume-{self.token_seq}"
        self.tokens[token] = {
            "id": tr.id,
            "etag": tr.etag,
            "start": start,
            "remaining": remaining,
            "expires": time.time() + 900,
        }
        return token

    def serve_stream(self, handler, method, tr: Transfer, query: dict, headers: dict):
        if method not in ("GET", "HEAD"):
            self.send_json_error(handler, 405, "method_not_allowed", "method not allowed", method)
            return
        if tr.info_status != 200:
            code = "expired" if tr.info_status == 410 else "not_found"
            self.send_json_error(handler, tr.info_status, code, code, method)
            return

        token_header = headers.get("x-download-resume", "")
        resume = token_header not in ("", "new")
        range_header = headers.get("range")
        if_range = headers.get("if-range")
        etag = tr.etag

        with self.lock:
            action = tr.stream_actions.pop(0) if tr.stream_actions else {}
            tr.stream_count += 1
        if action.get("abort_before_headers"):
            with self.lock:
                self.stream_log.append({
                    "id": tr.id, "method": method, "status": 0, "aborted_before_headers": True,
                    "request_range": headers.get("range"), "request_if_range": if_range,
                    "request_token": token_header, "resume": resume,
                })
            self.abort_without_response(handler)
            return
        if action.get("status_202"):
            with self.lock:
                ticket = "q-" + tr.id
                self.queue_tickets[ticket] = tr.id
                tr.queue_started = True
                tr.queue_remaining = 0
                self.stream_log.append({
                    "id": tr.id, "method": method, "status": 202,
                    "request_range": headers.get("range"), "request_if_range": if_range,
                    "request_token": token_header, "resume": resume,
                    "gzip": bool(action.get("gzip")),
                })
            self.send_json(handler, 202, {
                "ticketId": ticket, "lane": "download", "state": "waiting",
                "position": 1, "waiting": 1, "active": 0, "capacity": 1, "etaSeconds": 3,
            }, method, gzip_encoding=bool(action.get("gzip")))
            return
        if action.get("status_503"):
            with self.lock:
                self.stream_log.append({
                    "id": tr.id, "method": method, "status": 503,
                    "request_range": headers.get("range"), "request_if_range": if_range,
                    "request_token": token_header, "resume": resume,
                })
            self.send_json_error(handler, 503, "busy", "queue busy", method)
            return

        with self.lock:
            response_etag = action.get("etag", etag)
            if if_range and if_range != etag:
                range_header = None
            start, end, ranged, valid = self.parse_range(range_header, tr.size)
            if not valid:
                entry = {
                    "id": tr.id, "method": method, "status": 416, "range": headers.get("range"),
                    "if_range": if_range, "token": token_header, "resume": resume,
                }
                self.stream_log.append(entry)
                self.send_json_error(handler, 416, "invalid_range", "invalid range", method)
                return
            if resume:
                if not ranged or start < 0 or end != tr.size - 1 or not if_range or if_range != etag:
                    self.stream_log.append({
                        "id": tr.id, "status": 412, "reason": "resume requires range/if-range",
                        "range": headers.get("range"), "if_range": if_range, "token": token_header,
                    })
                    self.send_json_error(handler, 412, "invalid_resume", "resume expired or invalid", method)
                    return
                tok = self.tokens.get(token_header)
                if not tok or tok["id"] != tr.id or tok["etag"] != etag or start < tok["start"] or tok["expires"] < time.time():
                    self.stream_log.append({
                        "id": tr.id, "status": 412, "reason": "token check",
                        "range": headers.get("range"), "if_range": if_range, "token": token_header,
                    })
                    self.send_json_error(handler, 412, "invalid_resume", "resume expired or invalid", method)
                    return
                self.tokens.pop(token_header, None)
                remaining_after = tok["remaining"] - 1
                next_token = self.issue_token(tr, start, remaining_after) if remaining_after > 0 else None
            else:
                if tr.download_limit > 0 and tr.downloads >= tr.download_limit:
                    self.send_json_error(handler, 429, "rate_limited", "download limit reached", method)
                    return
                tr.downloads += 1
                next_token = (
                    self.issue_token(tr, 0, 5)
                    if token_header == "new" and not ranged
                    else None
                )

            cipher = tr.ciphertext
            force_status = action.get("force_status")
            if force_status == 200:
                out_status = 200
                out_body = cipher
                out_ranged = False
            else:
                out_status = 206 if ranged else 200
                out_body = cipher[start:end + 1] if ranged else cipher
                out_ranged = ranged
            out_headers = {
                "Content-Type": "application/octet-stream",
                "Cache-Control": "private, no-store, no-transform",
                "X-Content-Type-Options": "nosniff",
                "Accept-Ranges": "bytes",
                "ETag": response_etag,
                "Content-Length": str(len(out_body)),
            }
            if next_token:
                out_headers["X-Download-Resume"] = next_token
            if out_ranged:
                out_headers["Content-Range"] = f"bytes {start}-{end}/{tr.size}"
            if action.get("gzip"):
                out_body = gzip.compress(out_body, mtime=0)
                out_headers["Content-Encoding"] = "gzip"
                out_headers["Content-Length"] = str(len(out_body))
            if action.get("omit_length"):
                del out_headers["Content-Length"]
                out_headers["Connection"] = "close"
                handler.close_connection = True
            log_entry = {
                "id": tr.id,
                "method": method,
                "status": out_status,
                "request_range": headers.get("range"),
                "request_if_range": if_range,
                "request_token": token_header,
                "resume": resume,
                "start": start if ranged else 0,
                "end": end if ranged else tr.size - 1,
                "etag": response_etag,
                "next_token": next_token,
                "downloaded": tr.downloads,
                "drop": action.get("drop"),
                "content_encoding": out_headers.get("Content-Encoding"),
            }
            self.stream_log.append(log_entry)
            drop = action.get("drop")

        self.write_raw(handler, out_status, out_headers, b"", head=True)
        if method == "HEAD":
            return
        try:
            if drop is not None:
                prefix = out_body[:max(0, int(drop))]
                if prefix:
                    handler.wfile.write(prefix)
                handler.wfile.flush()
                handler.close_connection = True
                # End the response early (truncated Content-Length). A graceful
                # write-side FIN lets the browser consume the delivered prefix
                # before reporting the incomplete body, like a real outage. Give
                # multi-megabyte prefixes time to reach the page before closing.
                time.sleep(0.75 if int(drop) > 100_000 else 0.02)
                try:
                    handler.connection.shutdown(socket.SHUT_WR)
                except OSError:
                    pass
                return
            if out_body:
                handler.wfile.write(out_body)
                handler.wfile.flush()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError, OSError):
            handler.close_connection = True


# ---------------------------------------------------------------------------
# Browser helpers
# ---------------------------------------------------------------------------
def opfs_init_script(*, fail_write_at: int = 0, fail_close: bool = False, no_picker: bool = False) -> str:
    cfg = json.dumps({
        "failWriteAt": fail_write_at,
        "failClose": fail_close,
        "noPicker": no_picker,
    })
    return f"""
(() => {{
  const cfg = {cfg};
  window.__opfs = {{
    pickerCalls: [], createOpts: [], writeCalls: 0, closed: 0, aborted: 0, events: [],
    order: [], pickerActive: null
  }};
  try {{
    const realFetch = window.fetch.bind(window);
    window.fetch = (...args) => {{
      const target = typeof args[0] === "string" ? args[0] : (args[0] && args[0].url) || "";
      window.__opfs.order.push("fetch:" + target);
      return realFetch(...args);
    }};
  }} catch (e) {{}}
  if (cfg.noPicker) {{
    window.showSaveFilePicker = undefined;
    return;
  }}
  window.showSaveFilePicker = async (opts) => {{
    window.__opfs.order.push("picker");
    window.__opfs.pickerActive = navigator.userActivation ? navigator.userActivation.isActive : null;
    window.__opfs.pickerCalls.push({{suggestedName: opts ? opts.suggestedName : null}});
    const dir = await navigator.storage.getDirectory();
    const handle = await dir.getFileHandle("out", {{create: true}});
    return {{
      async createWritable(o) {{
        window.__opfs.createOpts.push(o ? Object.assign({{}}, o) : null);
        const w = await handle.createWritable(o);
        return {{
          async write(data) {{
            const n = ++window.__opfs.writeCalls;
            const len = data && data.length !== undefined ? data.length : (data && data.byteLength) || 0;
            window.__opfs.events.push("write:" + len);
            if (cfg.failWriteAt && n === cfg.failWriteAt) {{
              throw new DOMException("disk full", "QuotaExceededError");
            }}
            return w.write(data);
          }},
          async close() {{
            window.__opfs.closed++;
            window.__opfs.events.push("close");
            if (cfg.failClose) throw new DOMException("close failed", "InvalidStateError");
            return w.close();
          }},
          async abort() {{
            window.__opfs.aborted++;
            window.__opfs.events.push("abort");
            return w.abort();
          }}
        }};
      }}
    }};
  }};
}})();
"""


URL_LOG_SCRIPT = """
(() => {
  window.__urls = { created: 0, revoked: 0 };
  const c = URL.createObjectURL.bind(URL);
  URL.createObjectURL = (blob) => { window.__urls.created++; return c(blob); };
  const r = URL.revokeObjectURL.bind(URL);
  URL.revokeObjectURL = (url) => { window.__urls.revoked++; return r(url); };
})();
"""

SHORT_META_TIMEOUT_SCRIPT = """
(() => {
  const realSetTimeout = window.setTimeout.bind(window);
  window.setTimeout = (fn, ms, ...args) =>
    realSetTimeout(fn, Number(ms) >= 15000 ? 120 : ms, ...args);
})();
"""


async def make_page(browser, init_scripts: list[str] | None = None):
    context = await browser.new_context()
    # Exercise returning visitors; rc5_info.py covers explicit first acceptance.
    await context.add_init_script("localStorage.setItem('transfer.terms.v1', 'accepted')")
    page = await context.new_page()
    logs: list[str] = []
    errors: list[str] = []
    page.on("console", lambda m: logs.append(f"{m.type}:{m.text}"))
    page.on("pageerror", lambda e: errors.append(str(e)))
    for script in init_scripts or []:
        await page.add_init_script(script)
    return context, page, logs, errors


def link_for(fixture: FixtureServer, tr: Transfer, secret: bytes | None = None, fragment: str | None = None) -> str:
    key = secret if secret is not None else tr.secret
    frag = fragment if fragment is not None else "#v1." + base64url(key)
    return f"{fixture.base}/d/{tr.id}{frag}"


def download_api_count(fixture: FixtureServer) -> int:
    with fixture.lock:
        return sum(1 for r in fixture.requests if r["path"].startswith("/api/downloads/"))


def stream_logs(fixture: FixtureServer, transfer_id: str) -> list[dict]:
    with fixture.lock:
        return [e for e in fixture.stream_log if e.get("id") == transfer_id]


async def wait_ready_or_error(page) -> bool:
    await page.wait_for_function(
        "() => !!document.querySelector('#dlBtn') || !!document.querySelector('.err-page')",
        timeout=20000,
    )
    return await page.locator("#dlBtn").count() > 0


async def wait_button_enabled(page, timeout: int = 30000):
    await page.wait_for_function(
        "() => { const b = document.querySelector('#dlBtn'); return !!b && !b.disabled; }",
        timeout=timeout,
    )


async def collect_page_state(page) -> dict:
    return await page.evaluate("""() => {
        const dump = (s) => {
            try {
                const out = {};
                for (let i = 0; i < s.length; i++) { const k = s.key(i); out[k] = s.getItem(k); }
                return out;
            } catch (e) { return {}; }
        };
        return {
            href: location.href,
            hash: location.hash,
            html: document.documentElement ? document.documentElement.outerHTML : "",
            localStorage: dump(localStorage),
            sessionStorage: dump(sessionStorage),
            cookie: document.cookie,
            text: document.body ? document.body.innerText : "",
        };
    }""")


def assert_no_secret_leak(fixture: FixtureServer, secret: bytes, logs: list[str], errors: list[str], state: dict):
    forms = secret_forms(secret)
    http_blob = "\n".join(
        f"{r['method']} {r['raw_path']} {json.dumps(r['headers'], sort_keys=True)}"
        for r in fixture.requests
    )
    page_blob = "\n".join([
        "\n".join(logs),
        "\n".join(errors),
        json.dumps(state, ensure_ascii=False),
    ])
    for blob_name, blob in (("page", page_blob), ("http", http_blob)):
        for form in forms:
            assert form not in blob, f"secret leaked into {blob_name}"


async def opfs_write(page, data: bytes, name: str = "out"):
    await page.evaluate(
        """async ({name, b64}) => {
            const bin = atob(b64);
            const bytes = new Uint8Array(bin.length);
            for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
            const dir = await navigator.storage.getDirectory();
            const h = await dir.getFileHandle(name, {create: true});
            const w = await h.createWritable();
            await w.write(bytes);
            await w.close();
        }""",
        {"name": name, "b64": base64.b64encode(data).decode("ascii")},
    )


async def opfs_read(page, name: str = "out") -> bytes:
    text = await page.evaluate(
        """async (name) => {
            const dir = await navigator.storage.getDirectory();
            const h = await dir.getFileHandle(name);
            const f = await h.getFile();
            const u8 = new Uint8Array(await f.arrayBuffer());
            let s = "";
            for (let i = 0; i < u8.length; i += 0x8000) {
                s += String.fromCharCode.apply(null, u8.subarray(i, i + 0x8000));
            }
            return btoa(s);
        }""",
        name,
    )
    return base64.b64decode(text)


async def open_opfs_page(browser, fixture, tr: Transfer, *, secret: bytes | None = None,
                         fail_write_at: int = 0, fail_close: bool = False,
                         old_content: bytes | None = None):
    ctx, page, logs, errors = await make_page(
        browser, [opfs_init_script(fail_write_at=fail_write_at, fail_close=fail_close)]
    )
    await page.goto(link_for(fixture, tr, secret))
    assert await wait_ready_or_error(page), "expected ready page"
    if old_content is not None:
        await opfs_write(page, old_content)
    return ctx, page, logs, errors


async def run_opfs_download(page):
    await page.click("#dlBtn")
    await wait_button_enabled(page)


# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------
async def test_page_contract(browser, fixture):
    html = D_HTML.read_text(encoding="utf-8")
    scripts = re.findall(r"<script\b[^>]*>", html, flags=re.I)
    assert scripts, "d.html has no scripts"
    assert any(re.search(r'\bsrc="/assets/rc5\.js"', s) for s in scripts), "d.html must load /assets/rc5.js"
    assert all(re.search(r'\bsrc="/assets/[^"]+"', s) for s in scripts), f"inline/missing script: {scripts}"
    assert html.index('src="/assets/rc5.js"') < html.index('src="/assets/app_download.js"')
    assert not re.search(r"<script\b(?![^>]*\bsrc=)[^>]*>", html, re.I), "inline script would violate CSP"
    assert not re.search(r"\son[a-z]+\s*=", html, re.I), "inline event handler would violate CSP"
    assert "{{VERSION}}" in html
    assert APP_DOWNLOAD_JS.is_file()
    src = APP_DOWNLOAD_JS.read_text(encoding="utf-8")
    assert "RC5.supported" in src and "RC5.worker" in src
    print("ok d.html external scripts, CSP-safe, selector source")


async def test_link_ready_selectors_and_no_secret_leak(browser, fixture):
    original = b"hello encrypted download\x00" * 100
    tr = fixture.make_transfer(name="Report 2026.txt", data=original)
    url = link_for(fixture, tr)
    assert re.fullmatch(re.escape(fixture.base) + rf"/d/{tr.id}#v1\.[A-Za-z0-9_-]{{43}}", url)
    assert len(base64url(tr.secret)) == 43

    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(url)
        assert await wait_ready_or_error(page), "download button missing"
        state = await collect_page_state(page)
        assert state["href"] == f"{fixture.base}/d/{tr.id}", state["href"]
        assert state["hash"] == ""
        assert await page.locator("#dlBtn").count() == 1
        assert await page.locator("#dlBtn").inner_text() == "[ DOWNLOAD ]"
        for sel in ("#dlProgress", "#dlProgressBar", "#dlBar", "#dlMeta", "#expLeft",
                    "#queuePanel", "#queueRank", "#queueEta", "#queueMsg", "#queueCancel",
                    "#toast", "#leaveConfirm", "#sendFileBtn", "#statusLine"):
            assert await page.locator(sel).count() == 1, f"missing selector {sel}"
        assert await page.locator(".download-name").text_content() == "Report 2026.txt"
        assert (await page.locator("#statusLine").text_content()) == "Ready to download."
        # The manifest is authenticated before any queue/stream access.
        assert len(fixture.info_requests(tr.id)) == 1
        assert len(fixture.manifest_requests(tr.id)) == 1
        assert len(fixture.queue_acquire_requests(tr.id)) == 0
        assert len(fixture.stream_requests(tr.id)) == 0
        assert not errors, errors
        assert no_csp_console(logs), logs
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok link/fragment, ready selectors, manifest-before-queue, no secret leak")


def no_csp_console(logs: list[str]) -> bool:
    return not any("content security policy" in line.lower() for line in logs)


async def test_missing_invalid_keys_and_unsupported(browser, fixture):
    tr = fixture.make_transfer(name="secret.txt", data=b"payload")
    # Missing key: no API request, fragment-less URL, clear error.
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr, fragment=""))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"missing.*(key|decryption)|decryption key", text, re.I), text
        assert len(fixture.info_requests(tr.id)) == 0
        assert len(fixture.manifest_requests(tr.id)) == 0
        assert len(fixture.queue_acquire_requests(tr.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert state["hash"] == ""
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()

    # Invalid fragment: no API request, URL fragment removed.
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr, fragment="#v1.short"))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"invalid.*(key|link)", text, re.I), text
        state = await collect_page_state(page)
        assert state["hash"] == "" and state["href"].endswith(f"/d/{tr.id}")
        assert len(fixture.info_requests(tr.id)) == 0
        assert not errors, errors
    finally:
        await ctx.close()

    # Valid-shaped but wrong key: manifest authentication fails before queue.
    wrong = bytes([0x42]) * 32
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr, secret=wrong))
        assert not await wait_ready_or_error(page)
        assert len(fixture.info_requests(tr.id)) == 1
        assert len(fixture.manifest_requests(tr.id)) == 1
        assert len(fixture.queue_acquire_requests(tr.id)) == 0
        assert len(fixture.stream_requests(tr.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert state["hash"] == ""
        assert_no_secret_leak(fixture, wrong, logs, errors, state)
    finally:
        await ctx.close()

    # Missing Worker: supported() preflight fails without any download API traffic.
    before = download_api_count(fixture)
    ctx, page, logs, errors = await make_page(browser, [
        "Object.defineProperty(window, 'Worker', {value: undefined, configurable: true});"
    ])
    try:
        await page.goto(link_for(fixture, tr))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"browser|support|Web Crypto|Worker|HTTPS", text, re.I), text
        assert download_api_count(fixture) == before, "unsupported browser made download API requests"
        state = await collect_page_state(page)
        assert state["hash"] == "", "fragment was not stripped on unsupported browser"
        assert not errors, errors
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()

    # Insecure HTTP LAN style context: explicit HTTPS guidance, no API traffic.
    before = download_api_count(fixture)
    ctx, page, logs, errors = await make_page(browser, [
        "Object.defineProperty(window, 'isSecureContext', {value: false, configurable: true});"
    ])
    try:
        await page.goto(link_for(fixture, tr))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"HTTPS|secure context|secure connection", text, re.I), text
        assert download_api_count(fixture) == before, "insecure context made download API requests"
        state = await collect_page_state(page)
        assert state["hash"] == ""
        assert not errors, errors
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok missing/invalid/wrong key, Worker/secure-context preflight, 0 leaks")


async def test_unsafe_names_sanitized_and_xss_safe(browser, fixture):
    cases = [
        ("CON.txt", "CON.txt"),
        ("aux.tar.gz", "aux.tar.gz"),
        ("COM1", "COM1"),
        ("lpt9.log", "lpt9.log"),
        ("report. . ", "report. . "),
        ("  spaced name  ", "  spaced name  "),
        ("trailing...", "trailing..."),
        ("...", "..."),
        ("   ", "   "),
        ("báo cáo (cuối).txt", "báo cáo (cuối).txt"),
        ('<img src=x onerror="window.__xss=1">.txt', '<img src=x onerror="window.__xss=1">.txt'),
        ('a<b>c:d"e|f?g*h.txt', 'a<b>c:d"e|f?g*h.txt'),
    ]
    ctx, page, logs, errors = await make_page(browser, [opfs_init_script()])
    try:
        for raw, _ in cases:
            tr = fixture.make_transfer(name=raw, data=b"X")
            expected = sanitize_name(raw)
            await page.goto(link_for(fixture, tr))
            assert await wait_ready_or_error(page), f"not ready for name {raw!r}"
            shown = await page.locator(".download-name").text_content()
            assert shown == expected, (raw, shown, expected)
            # Displayed via text nodes, never parsed as HTML.
            assert await page.locator("#downloadArea img").count() == 0, raw
            assert '<img src=x' not in await page.locator("#downloadArea").inner_html(), raw
            assert expected not in ("", ".", ".."), raw
            assert not expected.endswith((".", " ")), raw
            if expected.split(".", 1)[0].rstrip(" .").upper() in RESERVED_WINDOWS:
                assert expected.startswith("_"), raw
            await page.evaluate("() => { window.__xss = undefined; }")

        # Real save path uses the sanitized decrypted manifest name, not HTML.
        xss_raw = cases[-2][0]
        xss_tr = fixture.make_transfer(name=xss_raw, data=b"X")
        await page.goto(link_for(fixture, xss_tr))
        assert await wait_ready_or_error(page)
        await run_opfs_download(page)
        assert await page.evaluate("() => window.__xss") is None
        assert await page.locator("#downloadArea img").count() == 0
        harness = await page.evaluate("() => window.__opfs")
        assert harness["pickerCalls"][0]["suggestedName"] == sanitize_name(xss_raw), harness
        assert await opfs_read(page) == b"X"
        assert await page.evaluate("() => window.__xss") is None
        assert "SAVED" in (await page.locator("#toast").text_content()), "save not reported"

        reserved_tr = fixture.make_transfer(name="CON.txt", data=b"Y")
        await page.goto(link_for(fixture, reserved_tr))
        assert await wait_ready_or_error(page)
        await run_opfs_download(page)
        harness = await page.evaluate("() => window.__opfs")
        assert harness["pickerCalls"][-1]["suggestedName"] == "_CON.txt", harness
        assert await opfs_read(page) == b"Y"
        assert not errors, errors
        assert no_csp_console(logs), logs
    finally:
        await ctx.close()
    print("ok unsafe filenames sanitized (reserved/trailing/unsafe/control) and XSS-safe")


async def test_success_file_access_writes_verified_content(browser, fixture):
    original = det(64 * 1024, 101)
    tr = fixture.make_transfer(name="safe report.bin", data=original)
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr, old_content=b"OLD CONTENT")
    try:
        assert await page.is_visible("#digestValue")
        assert await page.inner_text("#digestValue") == hashlib.sha256(original).hexdigest()
        assert await page.inner_text("#digestStatus") == "EXPECTED SHA-256"
        await page.evaluate("() => { navigator.clipboard.writeText = async text => { window.copied = text; }; }")
        await page.click("#copyDigest")
        assert await page.evaluate("window.copied") == tr.manifest["sha256"]
        await run_opfs_download(page)
        assert await page.inner_text("#digestStatus") == "SHA-256 MATCHED"
        assert "SAVED" in (await page.locator("#toast").text_content()), await page.locator("#toast").text_content()
        saved = await opfs_read(page)
        assert saved == original, (len(saved), len(original))
        assert hashlib.sha256(saved).hexdigest() == hashlib.sha256(original).hexdigest() == tr.manifest["sha256"]
        harness = await page.evaluate("() => window.__opfs")
        assert harness["pickerCalls"] == [{"suggestedName": "safe report.bin"}], harness
        assert harness["createOpts"] == [{"keepExistingData": False}], harness
        assert harness["closed"] == 1 and harness["aborted"] == 0, harness
        assert harness["events"][-1] == "close" and all(not e.startswith("abort") for e in harness["events"]), harness
        assert harness["writeCalls"] >= 1
        # Picker stays first inside the click handler for transient user
        # activation, before queue/stream awaits.
        order = harness["order"]
        picker_pos = order.index("picker")
        queue_calls = [i for i, e in enumerate(order)
                       if e.startswith("fetch:") and f"/api/downloads/{tr.id}/queue" in e]
        assert queue_calls, order
        assert picker_pos < queue_calls[0], order
        assert harness["pickerActive"] is True, harness["pickerActive"]
        assert await page.locator("#dlBtn").is_enabled()
        assert not await page.locator("#dlProgress").is_visible()
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 1, stream
        assert stream[0]["headers"].get("x-download-resume") == "new"
        assert "range" not in stream[0]["headers"]
        assert len(fixture.queue_acquire_requests(tr.id)) == 1
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        assert no_csp_console(logs), logs
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
        await page.evaluate("""() => {
            window.showSaveFilePicker = async () => { throw new DOMException("cancel", "AbortError"); };
        }""")
        await run_opfs_download(page)
        assert await page.inner_text("#digestStatus") == "EXPECTED SHA-256"
    finally:
        await ctx.close()
    print("ok File System Access stream: full verify before close, old file replaced, no leaks")


async def test_blob_fallback_on_disk_multipart_independent_hash(browser, fixture):
    part1 = det(MAX_PART, 202)
    part2 = compressible(300_000)
    original = part1 + part2
    tr = fixture.make_transfer(name="multi part.got", data=original, flags=["raw", "gzip"])
    assert len(tr.parts) == 2
    assert len(tr.parts[0]) == MAX_PART + 29
    assert len(tr.parts[1]) < len(part2) + 29
    ctx, page, logs, errors = await make_page(browser, [
        opfs_init_script(no_picker=True),
        URL_LOG_SCRIPT,
    ])
    try:
        await page.goto(link_for(fixture, tr))
        assert await wait_ready_or_error(page)
        with tempfile.TemporaryDirectory(prefix="rc5dl-") as tmp:
            out_path = Path(tmp) / "disk-download.bin"
            async with page.expect_download(timeout=45000) as dl_info:
                await page.click("#dlBtn")
            download = await dl_info.value
            assert download.suggested_filename == "multi part.got", download.suggested_filename
            await download.save_as(str(out_path))
            on_disk = out_path.read_bytes()
        await wait_button_enabled(page, timeout=30000)
        assert on_disk == original, (len(on_disk), len(original))
        independent = hashlib.sha256(on_disk).hexdigest()
        assert independent == hashlib.sha256(original).hexdigest()
        assert independent == tr.manifest["sha256"]
        assert "DOWNLOAD STARTED" in (await page.locator("#toast").text_content())
        urls = await page.evaluate("() => window.__urls")
        assert urls["created"] == 1, urls
        await page.wait_for_function("() => window.__urls.revoked === 1", timeout=5000)
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 1
        assert stream[0]["headers"].get("x-download-resume") == "new"
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        assert no_csp_console(logs), logs
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok Blob fallback <=64 MiB: multipart RAW+GZIP verified on real disk, URL after verify+revoked")


async def test_resume_same_offset_zero(browser, fixture):
    original = det(200_000, 303)
    tr = fixture.make_transfer(name="resume-zero.bin", data=original)
    tr.stream_actions = [{"drop": 1}, {}]
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr)
    try:
        await run_opfs_download(page)
        assert await opfs_read(page) == original
        assert hashlib.sha256(await opfs_read(page)).hexdigest() == tr.manifest["sha256"]
        assert "SAVED" in (await page.locator("#toast").text_content())
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 2, stream
        first, second = stream
        assert first["headers"].get("x-download-resume") == "new"
        assert "range" not in first["headers"]
        assert second["headers"].get("range") == "bytes=0-", second["headers"]
        assert second["headers"].get("if-range") == tr.etag, second["headers"]
        assert second["headers"].get("x-transfer-retry") == "1", second["headers"]
        token1 = stream_logs(fixture, tr.id)[0]["next_token"]
        assert token1 and second["headers"].get("x-download-resume") == token1, (token1, second["headers"])
        assert stream_logs(fixture, tr.id)[1]["status"] == 206
        assert stream_logs(fixture, tr.id)[1]["start"] == 0
        assert fixture.transfers[tr.id].downloads == 1, "resume counted as a new download"
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok network drop at first byte resumes at same offset 0 with token+Range+If-Range, one quota")


async def test_resume_middle_from_verified_part_boundary(browser, fixture):
    part1 = det(MAX_PART, 404)
    part2 = compressible(350_000)
    original = part1 + part2
    tr = fixture.make_transfer(name="resume-mid.bin", data=original, flags=["raw", "gzip"])
    part1_stored = len(tr.parts[0])
    tr.stream_actions = [{"drop": part1_stored + 37}, {"drop": 1}, {}]
    ctx, page, logs, errors = await make_page(browser, [
        opfs_init_script(no_picker=True),
        URL_LOG_SCRIPT,
    ])
    try:
        await page.goto(link_for(fixture, tr))
        assert await wait_ready_or_error(page)
        with tempfile.TemporaryDirectory(prefix="rc5dl-") as tmp:
            out_path = Path(tmp) / "resume-mid.got"
            async with page.expect_download(timeout=45000) as dl_info:
                await page.click("#dlBtn")
            download = await dl_info.value
            await download.save_as(str(out_path))
            on_disk = out_path.read_bytes()
        await wait_button_enabled(page, timeout=30000)
        assert on_disk == original
        assert hashlib.sha256(on_disk).hexdigest() == tr.manifest["sha256"]
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 3, stream
        first, second, third = stream
        assert first["headers"].get("x-download-resume") == "new" and "range" not in first["headers"]
        assert second["headers"].get("range") == f"bytes={part1_stored}-", second["headers"]
        assert second["headers"].get("if-range") == tr.etag
        token1 = stream_logs(fixture, tr.id)[0]["next_token"]
        assert second["headers"].get("x-download-resume") == token1
        assert stream_logs(fixture, tr.id)[1]["status"] == 206
        assert stream_logs(fixture, tr.id)[1]["start"] == part1_stored
        # Failure before any new complete part resumes at the same nonzero,
        # verified part boundary (new token, never moving backwards).
        assert third["headers"].get("range") == f"bytes={part1_stored}-", third["headers"]
        assert third["headers"].get("if-range") == tr.etag
        token2 = stream_logs(fixture, tr.id)[1]["next_token"]
        assert token2 and token2 != token1
        assert third["headers"].get("x-download-resume") == token2
        assert stream_logs(fixture, tr.id)[2]["status"] == 206
        assert stream_logs(fixture, tr.id)[2]["start"] == part1_stored
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok network drops mid-part resume from verified part boundary (incl same nonzero offset); disk matches")


async def test_resume_200_instead_of_206_aborts(browser, fixture):
    tr = fixture.make_transfer(name="bad-200.bin", data=det(50_000, 505))
    tr.stream_actions = [{"drop": 1}, {"force_status": 200}]
    old = b"OLD FILE CONTENT - MUST SURVIVE ABORT"
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr, old_content=old)
    try:
        await run_opfs_download(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast and "DOWNLOAD STARTED" not in toast
        harness = await page.evaluate("() => window.__opfs")
        assert harness["closed"] == 0 and harness["aborted"] == 1, harness
        assert await opfs_read(page) == old, "old file changed after abort"
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 2
        assert stream[1]["headers"].get("range") == "bytes=0-"
        assert stream_logs(fixture, tr.id)[1]["status"] == 200
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok 200 instead of 206 on resume aborts, preserves old file, no URL/close")


async def test_resume_etag_change_aborts(browser, fixture):
    tr = fixture.make_transfer(name="bad-etag.bin", data=det(40_000, 606))
    tr.stream_actions = [{"drop": 1}, {"etag": '"' + "f" * 64 + '"'}]
    old = b"OLD ETAG FILE CONTENT"
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr, old_content=old)
    try:
        await run_opfs_download(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast
        harness = await page.evaluate("() => window.__opfs")
        assert harness["closed"] == 0 and harness["aborted"] == 1, harness
        assert await opfs_read(page) == old
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 2
        assert stream_logs(fixture, tr.id)[1]["status"] == 206
        assert stream_logs(fixture, tr.id)[1]["etag"] != tr.etag
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok changed ETag on resume aborts before append/close")


async def test_bad_hash_and_write_error_abort(browser, fixture):
    # 1. Tampered ciphertext: authenticated part hash fails in Worker.
    tr = fixture.make_transfer(name="tampered.bin", data=det(30_000, 707))
    tampered = bytearray(tr.parts[0])
    tampered[20] ^= 0x01
    tr.parts[0] = bytes(tampered)
    fixture.refresh_ciphertext(tr)
    old = b"OLD TAMPER FILE CONTENT"
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr, old_content=old)
    try:
        await run_opfs_download(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast
        harness = await page.evaluate("() => window.__opfs")
        assert harness["closed"] == 0 and harness["aborted"] == 1, harness
        assert await opfs_read(page) == old
        assert not errors, errors
    finally:
        await ctx.close()

    # 2. Full plaintext hash mismatch: all parts decrypt, but hashEnd fails
    #    before writable.close(); old file must survive.
    tr_hash = fixture.make_transfer(name="bad-full-hash.bin", data=det(25_000, 808), sha_override=WRONG_HASH)
    old2 = b"OLD FULL HASH FILE CONTENT"
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr_hash, old_content=old2)
    try:
        await run_opfs_download(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast
        harness = await page.evaluate("() => window.__opfs")
        assert harness["closed"] == 0 and harness["aborted"] == 1, harness
        assert harness["writeCalls"] >= 1, "test did not reach writing before abort"
        assert harness["events"][-1] == "abort", harness
        assert await opfs_read(page) == old2
        assert await page.inner_text("#digestStatus") == "EXPECTED SHA-256"
        assert not errors, errors
    finally:
        await ctx.close()

    # 3. Write failure aborts and preserves old content.
    tr_write = fixture.make_transfer(name="write-fail.bin", data=det(20_000, 909))
    old3 = b"OLD WRITE FAIL FILE CONTENT"
    ctx, page, logs, errors = await open_opfs_page(
        browser, fixture, tr_write, old_content=old3, fail_write_at=1
    )
    try:
        await run_opfs_download(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast
        harness = await page.evaluate("() => window.__opfs")
        assert harness["closed"] == 0 and harness["aborted"] == 1, harness
        assert harness["writeCalls"] == 1
        assert await opfs_read(page) == old3
        assert await page.inner_text("#digestStatus") == "EXPECTED SHA-256"
        assert not errors, errors
    finally:
        await ctx.close()

    # 4. Blob fallback: no object URL before verification succeeds.
    tr_blob = fixture.make_transfer(name="bad-blob-hash.bin", data=det(20_000, 1010), sha_override=WRONG_HASH)
    ctx, page, logs, errors = await make_page(browser, [
        opfs_init_script(no_picker=True), URL_LOG_SCRIPT
    ])
    try:
        await page.goto(link_for(fixture, tr_blob))
        assert await wait_ready_or_error(page)
        await page.click("#dlBtn")
        await wait_button_enabled(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast and "DOWNLOAD STARTED" not in toast
        assert await page.evaluate("() => window.__urls.created") == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_blob.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok bad ciphertext/full hash/write errors abort; Blob URL not created before verify")


async def test_manifest_auth_bounds_and_large_preflight(browser, fixture):
    # Wrong key already covered; tampered manifest and oversized bounded read.
    tr = fixture.make_transfer(name="manifest.bin", data=det(4096, 1111))
    orig_manifest = tr.manifest_body
    tr.manifest_body = orig_manifest[:-1] + bytes([orig_manifest[-1] ^ 0x01])
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr))
        assert not await wait_ready_or_error(page)
        assert len(fixture.info_requests(tr.id)) == 1
        assert len(fixture.manifest_requests(tr.id)) == 1
        assert len(fixture.queue_acquire_requests(tr.id)) == 0
        assert len(fixture.stream_requests(tr.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()

    tr_over = fixture.make_transfer(name="oversized-manifest.bin", data=det(4096, 1212))
    tr_over.manifest_override = b"\x00" * (MAX_MANIFEST + 1)
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_over))
        assert not await wait_ready_or_error(page)
        assert len(fixture.manifest_requests(tr_over.id)) == 1
        assert len(fixture.queue_acquire_requests(tr_over.id)) == 0
        assert len(fixture.stream_requests(tr_over.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_over.secret, logs, errors, state)
    finally:
        await ctx.close()

    # Manifest authenticates, but its part sizes do not match info.size.
    tr_mismatch = fixture.make_transfer(name="mismatch.bin", data=det(4096, 1313))
    info = fixture.info_json(tr_mismatch)
    info["size"] = info["size"] + 1
    tr_mismatch.info_override = info
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_mismatch))
        assert not await wait_ready_or_error(page)
        assert len(fixture.manifest_requests(tr_mismatch.id)) == 1
        assert len(fixture.queue_acquire_requests(tr_mismatch.id)) == 0
        assert len(fixture.stream_requests(tr_mismatch.id)) == 0
        assert not errors, errors
    finally:
        await ctx.close()

    # >64 MiB without showSaveFilePicker must warn before taking a queue slot.
    large = fixture.make_large_preflight_transfer()
    ctx, page, logs, errors = await make_page(browser, [opfs_init_script(no_picker=True)])
    try:
        await page.goto(link_for(fixture, large))
        assert await wait_ready_or_error(page), "large preflight should authenticate metadata first"
        await page.click("#dlBtn")
        await page.wait_for_function(
            "() => { const t = document.querySelector('#toast').textContent + ' ' + document.querySelector('#statusLine').textContent; return /File System Access|64 MiB|browser/i.test(t); }",
            timeout=10000,
        )
        await wait_button_enabled(page)
        text = (await page.locator("#toast").text_content()) + " " + (await page.locator("#statusLine").text_content())
        assert re.search(r"File System Access|64 MiB|browser", text, re.I), text
        assert len(fixture.queue_acquire_requests(large.id)) == 0, "queue taken despite missing save API"
        assert len(fixture.stream_requests(large.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, large.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok tampered/oversized/mismatched manifest and >64 MiB missing-API preflight before queue")


async def test_missing_or_downgraded_api(browser, fixture):
    # Unknown id / missing download API.
    tr = fixture.make_transfer(name="gone.bin", data=b"gone")
    unknown = base64url(bytes(range(100, 116)))
    known_secret = tr.secret
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(f"{fixture.base}/d/{unknown}#v1.{base64url(known_secret)}")
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"not found|404|no longer", text, re.I), text
        assert len(fixture.info_requests(unknown)) == 1
        assert len(fixture.manifest_requests(unknown)) == 0
        assert len(fixture.queue_acquire_requests(unknown)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert state["hash"] == ""
        assert_no_secret_leak(fixture, known_secret, logs, errors, state)
    finally:
        await ctx.close()

    # Expired API.
    tr_exp = fixture.make_transfer(name="expired.bin", data=b"exp")
    tr_exp.info_status = 410
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_exp))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"expired", text, re.I), text
        assert len(fixture.manifest_requests(tr_exp.id)) == 0
        assert len(fixture.queue_acquire_requests(tr_exp.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_exp.secret, logs, errors, state)
    finally:
        await ctx.close()

    # Legacy/rc.4 info shape without e2ee-v1 must be rejected (no downgrade).
    tr_old = fixture.make_transfer(name="legacy.bin", data=b"legacy")
    tr_old.info_override = {
        "id": tr_old.id,
        "name": "legacy.bin",
        "size": len(b"legacy"),
        "partHashes": [hashlib.sha256(b"legacy").hexdigest()],
    }
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_old))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"format|version|unsupported|invalid", text, re.I), text
        assert len(fixture.manifest_requests(tr_old.id)) == 0
        assert len(fixture.queue_acquire_requests(tr_old.id)) == 0
        assert len(fixture.stream_requests(tr_old.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_old.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok missing API/404, expired, and legacy info downgrade refused before manifest")


async def test_queue_wait_ui_compatibility(browser, fixture):
    original = det(10_000, 1414)
    tr = fixture.make_transfer(name="queued.bin", data=original)
    tr.queue_wait_polls = 1
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr)
    try:
        await page.click("#dlBtn")
        await page.wait_for_function(
            "() => document.title.startsWith('[#1]') && getComputedStyle(document.querySelector('#queuePanel')).display !== 'none'",
            timeout=10000,
        )
        assert await page.locator("#dlBtn").is_disabled(), "button should stay disabled while waiting"
        assert re.search(r"Waiting for your turn", await page.locator("#queueRank").text_content())
        await wait_button_enabled(page, timeout=20000)
        assert "SAVED" in (await page.locator("#toast").text_content())
        assert await opfs_read(page) == original
        assert not await page.locator("#queuePanel").is_visible()
        assert not (await page.title()).startswith("[#")
        assert len(fixture.queue_acquire_requests(tr.id)) == 1
        polls = [r for r in fixture.queue_poll_requests() if r["path"] == f"/api/queue/q-{tr.id}"]
        assert len(polls) >= 2, polls
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 1
        assert stream[0]["query"].get("ticket") == [f"q-{tr.id}"] or stream[0]["headers"].get("x-download-resume") == "new"
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok existing queue UI/title/selectors work with encrypted download")


async def test_proxy_without_length(browser, fixture):
    data = det(32000, 101)
    tr = fixture.make_transfer(name="proxy.bin", data=data)
    tr.stream_actions = [{"omit_length": True, "drop": 10}, {"omit_length": True}]
    ctx, page, _, errors = await open_opfs_page(browser, fixture, tr)
    try:
        await run_opfs_download(page)
        assert [r["status"] for r in stream_logs(fixture, tr.id)] == [200, 206]
        assert await opfs_read(page) == data
        assert not errors, errors
    finally:
        await ctx.close()
    print("ok proxy omitted Content-Length, truncated 200 resumed with 206")


async def test_retry_header_marked_on_first_retry(browser, fixture):
    original = det(30_000, 1717)
    tr = fixture.make_transfer(name="retry-marked.bin", data=original)
    tr.stream_actions = [{"status_503": True}, {}]
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr)
    try:
        await run_opfs_download(page)
        assert await opfs_read(page) == original
        assert "SAVED" in (await page.locator("#toast").text_content())
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 2, stream
        first, second = stream
        assert "x-transfer-retry" not in first["headers"], first["headers"]
        assert second["headers"].get("x-transfer-retry") == "1", second["headers"]
        assert second["headers"].get("x-download-resume") == "new", second["headers"]
        assert stream_logs(fixture, tr.id)[0]["status"] == 503
        assert stream_logs(fixture, tr.id)[1]["status"] == 200
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok first retry before any stream response is marked X-Transfer-Retry: 1")


async def test_proxy_gzip_json_and_strict_ciphertext_encoding(browser, fixture):
    # 1. Browser auto-decodes proxy-gzipped info, queue acquire, stream 202
    #    queue JSON, and queue poll JSON; the download still succeeds.
    original = det(32_000, 1818)
    tr = fixture.make_transfer(name="gzip-json.bin", data=original)
    tr.gzip_info = True
    tr.gzip_queue = True
    tr.stream_actions = [{"status_202": True, "gzip": True}]
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr)
    try:
        await run_opfs_download(page)
        assert await opfs_read(page) == original
        assert "SAVED" in (await page.locator("#toast").text_content())
        stream = fixture.stream_requests(tr.id)
        assert len(stream) == 2, stream
        slog = stream_logs(fixture, tr.id)
        assert slog[0]["status"] == 202 and slog[0]["gzip"] is True, slog[0]
        assert slog[1]["status"] == 200 and slog[1]["content_encoding"] is None, slog[1]
        assert fixture.transfers[tr.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr.secret, logs, errors, state)
    finally:
        await ctx.close()

    # 2. Compressed JSON is still limited by decoded size, even when the
    #    compressed Content-Length is tiny.
    tr_big = fixture.make_transfer(name="gzip-big-json.bin", data=b"x")
    raw_info = fixture.info_json(tr_big)
    raw_info["pad"] = "p" * 70000
    raw_body = json_bytes(raw_info)
    compressed = gzip.compress(raw_body, mtime=0)
    assert len(raw_body) > MAX_INFO_BODY
    assert len(compressed) < MAX_INFO_BODY
    tr_big.info_raw_bytes = raw_body
    tr_big.gzip_info = True
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_big))
        assert not await wait_ready_or_error(page)
        assert len(fixture.info_requests(tr_big.id)) == 1
        assert len(fixture.manifest_requests(tr_big.id)) == 0
        assert len(fixture.queue_acquire_requests(tr_big.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_big.secret, logs, errors, state)
    finally:
        await ctx.close()

    # 3. Ciphertext manifest must still reject Content-Encoding strictly.
    tr_man = fixture.make_transfer(name="gzip-manifest.bin", data=det(4096, 1919))
    tr_man.manifest_gzip = True
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_man))
        assert not await wait_ready_or_error(page)
        assert len(fixture.manifest_requests(tr_man.id)) == 1
        assert len(fixture.queue_acquire_requests(tr_man.id)) == 0
        assert len(fixture.stream_requests(tr_man.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_man.secret, logs, errors, state)
    finally:
        await ctx.close()

    # 4. Encrypted stream must still reject Content-Encoding strictly,
    #    aborting without touching the old file.
    tr_stream = fixture.make_transfer(name="gzip-stream.bin", data=det(25_000, 2020))
    tr_stream.stream_actions = [{"gzip": True}]
    old = b"OLD STREAM GZIP CONTENT"
    ctx, page, logs, errors = await open_opfs_page(browser, fixture, tr_stream, old_content=old)
    try:
        await run_opfs_download(page)
        toast = await page.locator("#toast").text_content()
        assert re.search(r"FAILED|ABORTED|ERROR", toast, re.I), toast
        assert "SAVED" not in toast and "DOWNLOAD STARTED" not in toast
        harness = await page.evaluate("() => window.__opfs")
        assert harness["closed"] == 0 and harness["aborted"] == 1, harness
        assert await opfs_read(page) == old
        assert stream_logs(fixture, tr_stream.id)[0]["content_encoding"] == "gzip"
        assert fixture.transfers[tr_stream.id].downloads == 1
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_stream.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok proxy-gzip JSON accepted with decoded limit; manifest/stream Content-Encoding still rejected")


async def test_metadata_transport_errors_distinct_from_damage(browser, fixture):
    # Offline / connection dropped while fetching info.
    tr_off = fixture.make_transfer(name="offline-info.bin", data=b"offline")
    tr_off.info_network_error = True
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_off))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"connection|network|reach|offline", text, re.I), text
        assert not re.search(r"damaged|verify this transfer", text, re.I), text
        assert len(fixture.info_requests(tr_off.id)) >= 1
        assert len(fixture.manifest_requests(tr_off.id)) == 0
        assert len(fixture.queue_acquire_requests(tr_off.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert state["hash"] == ""
        assert_no_secret_leak(fixture, tr_off.secret, logs, errors, state)
    finally:
        await ctx.close()

    # Offline while fetching manifest: still transport, not damaged data.
    tr_moff = fixture.make_transfer(name="offline-manifest.bin", data=b"offline-manifest")
    tr_moff.manifest_network_error = True
    ctx, page, logs, errors = await make_page(browser)
    try:
        await page.goto(link_for(fixture, tr_moff))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"connection|network|reach|offline", text, re.I), text
        assert not re.search(r"damaged|verify this transfer", text, re.I), text
        assert len(fixture.info_requests(tr_moff.id)) >= 1
        assert len(fixture.manifest_requests(tr_moff.id)) >= 1
        assert len(fixture.queue_acquire_requests(tr_moff.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_moff.secret, logs, errors, state)
    finally:
        await ctx.close()

    # Metadata timeout (fetchBounded 20s timer shortened in this page).
    tr_timeout = fixture.make_transfer(name="timeout-info.bin", data=b"timeout")
    tr_timeout.info_delay = 0.45
    ctx, page, logs, errors = await make_page(browser, [SHORT_META_TIMEOUT_SCRIPT])
    try:
        await page.goto(link_for(fixture, tr_timeout))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"timed out|timeout", text, re.I), text
        assert not re.search(r"damaged|verify this transfer", text, re.I), text
        assert len(fixture.info_requests(tr_timeout.id)) >= 1
        assert len(fixture.manifest_requests(tr_timeout.id)) == 0
        assert len(fixture.queue_acquire_requests(tr_timeout.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_timeout.secret, logs, errors, state)
    finally:
        await ctx.close()

    tr_mtimeout = fixture.make_transfer(name="timeout-manifest.bin", data=b"timeout-manifest")
    tr_mtimeout.manifest_delay = 0.45
    ctx, page, logs, errors = await make_page(browser, [SHORT_META_TIMEOUT_SCRIPT])
    try:
        await page.goto(link_for(fixture, tr_mtimeout))
        assert not await wait_ready_or_error(page)
        text = await page.locator("body").inner_text()
        assert re.search(r"timed out|timeout", text, re.I), text
        assert not re.search(r"damaged|verify this transfer", text, re.I), text
        assert len(fixture.info_requests(tr_mtimeout.id)) >= 1
        assert len(fixture.manifest_requests(tr_mtimeout.id)) >= 1
        assert len(fixture.queue_acquire_requests(tr_mtimeout.id)) == 0
        assert not errors, errors
        state = await collect_page_state(page)
        assert_no_secret_leak(fixture, tr_mtimeout.secret, logs, errors, state)
    finally:
        await ctx.close()
    print("ok metadata offline/timeout shows transport failure distinct from damaged data")


async def main() -> None:
    if not D_HTML.is_file() or not APP_DOWNLOAD_JS.is_file():
        print("FAIL: missing web/d.html or web/app_download.js")
        raise SystemExit(1)
    try:
        from playwright.async_api import async_playwright
    except Exception as exc:  # pragma: no cover
        print(f"FAIL: missing browser test dependency playwright: {exc}")
        raise SystemExit(1)

    selected = [a for a in sys.argv[1:] if a and not a.startswith("-")]
    fixture = FixtureServer()
    try:
        async with async_playwright() as pw:
            browser = await pw.chromium.launch(headless=True)
            try:
                tests = [
                    test_page_contract,
                    test_link_ready_selectors_and_no_secret_leak,
                    test_missing_invalid_keys_and_unsupported,
                    test_unsafe_names_sanitized_and_xss_safe,
                    test_success_file_access_writes_verified_content,
                    test_blob_fallback_on_disk_multipart_independent_hash,
                    test_resume_same_offset_zero,
                    test_resume_middle_from_verified_part_boundary,
                    test_resume_200_instead_of_206_aborts,
                    test_resume_etag_change_aborts,
                    test_bad_hash_and_write_error_abort,
                    test_manifest_auth_bounds_and_large_preflight,
                    test_missing_or_downgraded_api,
                    test_queue_wait_ui_compatibility,
                    test_retry_header_marked_on_first_retry,
                    test_proxy_without_length,
                    test_proxy_gzip_json_and_strict_ciphertext_encoding,
                    test_metadata_transport_errors_distinct_from_damage,
                ]
                for fn in tests:
                    if not selected or any(s in fn.__name__ for s in selected):
                        await fn(browser, fixture)
            finally:
                await browser.close()
    finally:
        fixture.close()
    print("RC5 DOWNLOAD TESTS OK")


if __name__ == "__main__":
    asyncio.run(main())
