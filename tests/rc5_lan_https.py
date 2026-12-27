"""LAN origin through loopback-only Docker ports; no OS trust store changes."""
import argparse
import base64
import hashlib
import http.client
from pathlib import Path
import socket
import ssl
import subprocess
import tempfile

from cryptography import x509
from cryptography.hazmat.primitives import serialization
from playwright.sync_api import sync_playwright

from rc5_release import VERSION, wait_health, http_request
from rc5_soak import DOCKER, docker

IP = "10.88.77.66"
HOST = IP + ":18443"
ORIGIN = "https://" + HOST


def probe(port, ca, path="/api/healthz", origin=ORIGIN, status=200):
    # Trust only the exported public CA and require the exact IP SAN.
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    ctx.load_verify_locations(cadata=ca)
    with socket.create_connection(("127.0.0.1", port), timeout=10) as sock:
        with ctx.wrap_socket(sock, server_hostname=IP) as tls:
            leaf = x509.load_der_x509_certificate(tls.getpeercert(True))
            tls.sendall((f"GET {path} HTTP/1.1\r\nHost: {HOST}\r\nOrigin: {origin}\r\n"
                         "Connection: close\r\n\r\n").encode())
            with http.client.HTTPResponse(tls) as response:
                response.begin()
                assert response.status == status, (path, response.status)
                assert b"PRIVATE KEY" not in response.read()
            return leaf


def round_trip(port, leaf, base):
    spki = leaf.public_key().public_bytes(serialization.Encoding.DER,
                                          serialization.PublicFormat.SubjectPublicKeyInfo)
    pin = base64.b64encode(hashlib.sha256(spki).digest()).decode()
    data = b"LAN transfer with Web Crypto\n" * 160000
    digest = hashlib.sha256(data).hexdigest()
    with sync_playwright() as pw, tempfile.TemporaryDirectory() as tmp:
        # Pin only the ephemeral leaf verified above, in a disposable browser.
        browser = pw.chromium.launch(args=[
            "--no-proxy-server",
            f"--host-resolver-rules=MAP {IP} 127.0.0.1:{port}, MAP * ~NOTFOUND",
            "--ignore-certificate-errors-spki-list=" + pin,
        ])
        try:
            page = browser.new_page()
            page.goto(ORIGIN)
            page.click("#infoAgree", timeout=5000)
            assert page.evaluate("window.isSecureContext && !!crypto.subtle")
            page.set_input_files("#fileInput", {"name": "lan.bin", "mimeType": "application/octet-stream",
                                                "buffer": data})
            page.click("#uploadBtn")
            page.locator("#shareCard").wait_for(timeout=60000)
            link = page.inner_text("#shareUrl")
            assert link.startswith(ORIGIN + "/d/") and "#v1." in link
            assert page.inner_text("#digestValue") == digest
            page.locator("#qrWrap img").wait_for()
            uid = link.split("/d/")[1].split("#")[0]
            assert http_request(base, "GET", f"/api/downloads/{uid}?info=1")[0] == 200
            receiver = browser.new_page()
            receiver.add_init_script("window.showSaveFilePicker = undefined")
            receiver.goto(link)
            if receiver.is_visible("#infoAgree"):
                receiver.click("#infoAgree")
            receiver.wait_for_selector("#dlBtn:enabled")
            with receiver.expect_download() as event:
                receiver.click("#dlBtn")
            out = Path(tmp) / "received.bin"
            event.value.save_as(out)
            assert out.read_bytes() == data
            assert receiver.inner_text("#digestStatus") == "SHA-256 MATCHED"
            print("ok HTTPS LAN link, QR image, shared HTTP storage and decrypted bytes:", len(data), digest)
        finally:
            browser.close()


def endpoints(cid):
    base = "http://" + docker("port", cid, "18080/tcp")
    port = int(docker("port", cid, "18443/tcp").split(":")[-1])
    assert wait_health(base)["version"] == VERSION
    return base, port


def run(image):
    cid = docker("run", "-d", "--pull=never", "--read-only", "--cap-drop=ALL",
                 "--security-opt=no-new-privileges:true", "--memory=256m", "--memory-swap=256m",
                 "-v", "/data", "-p", "127.0.0.1::18080", "-p", "127.0.0.1::18443",
                 "-e", "LAN_HTTPS_URL=" + ORIGIN, "-e", "PUBLIC_URL=https://public.example",
                 "-e", "TRUST_PROXY=1", image)
    try:
        base, port = endpoints(cid)
        logs = subprocess.check_output([*DOCKER, "logs", cid], stderr=subprocess.STDOUT, text=True)
        assert ORIGIN in logs and "/data/lan-tls/ca.crt" in logs
        ca = docker("exec", cid, "cat", "/data/lan-tls/ca.crt")
        probe(port, ca)
        probe(port, ca, origin="https://public.example", status=403)
        assert http_request(base, "GET", "/api/healthz", headers={"Origin": "https://public.example"})[0] == 200
        for path in ("/lan-tls/ca.key", "/assets/lan-tls/ca.key"):
            probe(port, ca, path=path, status=404)
        docker("restart", cid)
        # Docker may reassign both ephemeral host ports on restart.
        base, port = endpoints(cid)
        assert docker("exec", cid, "cat", "/data/lan-tls/ca.crt") == ca
        leaf = probe(port, ca)
        print("ok TLS chain + IP SAN, origin isolation, CA persistence, HTTP tunnel and key isolation")
        round_trip(port, leaf, base)
    finally:
        docker("rm", "-fv", cid)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("image")
    run(parser.parse_args().image)
