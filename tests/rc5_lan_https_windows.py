"""End-to-end self-signed LAN HTTPS test for the Windows GUI executable."""
from __future__ import annotations

import argparse
import base64
import hashlib
import http.client
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

from cryptography import x509
from cryptography.hazmat.primitives import serialization
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parent.parent
VERSION = "2.0.0-rc.5.3"
OPEN = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def private_ip() -> str:
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        sock.connect(("192.168.1.1", 9))
        return sock.getsockname()[0]
    finally:
        sock.close()


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def free_port_on(ip: str) -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind((ip, 0))
        return sock.getsockname()[1]


def http_health(port: int) -> dict:
    req = urllib.request.Request(f"http://127.0.0.1:{port}/api/healthz")
    with OPEN.open(req, timeout=2) as res:
        return json.loads(res.read())


def wait_health(proc: subprocess.Popen, port: int) -> dict:
    last = None
    for _ in range(100):
        if proc.poll() is not None:
            raise AssertionError(f"EXE exited with {proc.returncode}")
        try:
            return http_health(port)
        except Exception as exc:
            last = exc
            time.sleep(0.15)
    raise AssertionError(f"HTTP health timeout: {last}")


def tls_get(ip: str, port: int, ca: str, path: str = "/api/healthz",
            host: str | None = None, origin: str | None = None, want: int = 200):
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    ctx.load_verify_locations(cadata=ca)
    with socket.create_connection((ip, port), timeout=4) as sock:
        with ctx.wrap_socket(sock, server_hostname=ip) as tls:
            leaf = x509.load_der_x509_certificate(tls.getpeercert(True))
            lines = [f"GET {path} HTTP/1.1", f"Host: {host or f'{ip}:{port}'}", "Connection: close"]
            if origin is not None:
                lines.append(f"Origin: {origin}")
            tls.sendall(("\r\n".join(lines) + "\r\n\r\n").encode())
            response = http.client.HTTPResponse(tls)
            response.begin()
            body = response.read()
            assert response.status == want, (path, response.status, body[:300])
            assert b"PRIVATE KEY" not in body
            return leaf


def browser_round_trip(ip: str, port: int, leaf: x509.Certificate) -> None:
    spki = leaf.public_key().public_bytes(serialization.Encoding.DER,
                                          serialization.PublicFormat.SubjectPublicKeyInfo)
    pin = base64.b64encode(hashlib.sha256(spki).digest()).decode()
    origin = f"https://{ip}:{port}"
    data = os.urandom(1024 * 1024 + 37)
    expected = hashlib.sha256(data).hexdigest()
    with sync_playwright() as pw:
        browser = pw.chromium.launch(args=["--no-proxy-server",
            "--ignore-certificate-errors-spki-list=" + pin])
        try:
            page = browser.new_page()
            page.goto(origin)
            if page.is_visible("#infoAgree"):
                page.click("#infoAgree")
            assert page.evaluate("window.isSecureContext && !!crypto.subtle")
            page.set_input_files("#fileInput", {"name": "windows-lan.bin",
                "mimeType": "application/octet-stream", "buffer": data})
            page.click("#uploadBtn")
            page.locator("#shareCard").wait_for(timeout=60000)
            link = page.inner_text("#shareUrl")
            assert link.startswith(origin + "/d/") and "#v1." in link, link
            assert page.inner_text("#digestValue") == expected
            page.locator("#qrWrap img").wait_for()
            receiver = browser.new_page()
            receiver.add_init_script("window.showSaveFilePicker = undefined")
            receiver.goto(link)
            if receiver.is_visible("#infoAgree"):
                receiver.click("#infoAgree")
            receiver.wait_for_selector("#dlBtn:enabled")
            with receiver.expect_download(timeout=60000) as download:
                receiver.click("#dlBtn")
            with tempfile.TemporaryDirectory() as tmp:
                output = Path(tmp) / "download.bin"
                download.value.save_as(output)
                got = hashlib.sha256(output.read_bytes()).hexdigest()
                assert got == expected, (got, expected)
            assert receiver.inner_text("#digestStatus") == "SHA-256 MATCHED"
            print(f"ok Chromium Windows LAN HTTPS E2EE upload/download: {len(data)} bytes SHA-256 {expected}")
        finally:
            browser.close()


def run(exe: Path) -> None:
    assert exe.is_file(), exe
    ip = private_ip()
    http_port = free_port()
    tls_port = free_port_on(ip)
    while tls_port == http_port:
        tls_port = free_port()
    origin = f"https://{ip}:{tls_port}"
    with tempfile.TemporaryDirectory(prefix="rc5-win-lan-") as tmp:
        data_dir = Path(tmp) / "data"
        env = dict(os.environ, LAN_HTTPS_URL=origin)
        proc = subprocess.Popen([str(exe), "--data", str(data_dir),
            "--listen", f"127.0.0.1:{http_port}"], cwd=tmp, env=env)
        try:
            assert wait_health(proc, http_port) == {"status": "ok", "version": VERSION}
            ca_path = data_dir / "lan-tls" / "ca.crt"
            for _ in range(100):
                if ca_path.is_file():
                    break
                if proc.poll() is not None:
                    raise AssertionError(f"EXE exited before creating CA: {proc.returncode}")
                time.sleep(.1)
            ca = ca_path.read_text(encoding="ascii")
            cert = tls_get(ip, tls_port, ca)
            assert any(str(item.value) == ip for item in cert.extensions.get_extension_for_class(x509.SubjectAlternativeName).value)
            tls_get(ip, tls_port, ca, host="wrong.example", want=403)
            tls_get(ip, tls_port, ca, origin="https://wrong.example", want=403)
            for path in ("/lan-tls/ca.key", "/assets/lan-tls/ca.key"):
                tls_get(ip, tls_port, ca, path=path, want=404)
            assert http_health(http_port)["version"] == VERSION
            browser_round_trip(ip, tls_port, cert)
            print("ok Windows HTTPS certificate, wrong Host/Origin, HTTP health and key isolation")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("exe", nargs="?", type=Path,
                        default=ROOT / "dist" / f"TRANSFER-EXE-{VERSION}-win64.exe")
    run(parser.parse_args().exe.resolve())
