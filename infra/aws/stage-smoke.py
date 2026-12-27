"""Run on the EC2 host through SSM before allowing web ingress."""
import hashlib
import http.client
import json
import os
import socket
import ssl
import time

from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.hkdf import HKDF

HOST = "transfer-aws.mrhattheit.org"


def request(method, path, body=None, headers=None):
    conn = http.client.HTTPSConnection(HOST, timeout=15)
    ctx = ssl.create_default_context()
    with socket.create_connection(("127.0.0.1", 443), timeout=15) as sock:
        conn.sock = ctx.wrap_socket(sock, server_hostname=HOST)
        try:
            conn.request(method, "/api/" + path, body, headers or {})
            response = conn.getresponse()
            if not 200 <= response.status < 300:
                raise RuntimeError(f"{method} failed: HTTP {response.status}")
            return response.read()
        finally:
            conn.close()


def encode(value):
    return json.dumps(value, separators=(",", ":")).encode()


def digest(value):
    return hashlib.sha256(value).hexdigest()


def smoke():
    policy = json.loads(request("GET", "policy"))
    assert policy == dict(maxFileBytes=6442450944, expiryHours=[1, 3, 5, 6, 9, 12, 24, 48],
                          defaultExpiryHours=5)
    secret = os.urandom(32)
    data = os.urandom(32768)
    created = json.loads(request("POST", "uploads", encode(dict(version="e2ee-v1",
                                 count=1, expiryHours=5)), {"Content-Type": "application/json"}))
    uid = created["uploadId"]
    up, down = "uploads/" + uid, "downloads/" + uid
    headers = {"X-Write-Token": created["writeToken"], "X-Upload-Ticket": created["queue"]["ticketId"]}

    def record(kind, value, decrypt=False):
        key = HKDF(algorithm=hashes.SHA256(), length=32, salt=uid.encode(),
                   info=("e2ee-v1/" + kind).encode()).derive(secret)
        aad = encode(["e2ee-v1", uid, kind, int(kind == "part"), 1])
        if decrypt:
            return AESGCM(key).decrypt(value[:12], value[12:], aad)
        nonce = os.urandom(12)
        return nonce + AESGCM(key).encrypt(nonce, b"\0" + value, aad)

    try:
        part = record("part", data)
        manifest = encode(dict(version="e2ee-v1", id=uid, name="test.bin",
                               mime="application/octet-stream", size=len(data), sha256=digest(data),
                               count=1, parts=[dict(storedSize=len(part), sha256=digest(part))]))
        encrypted = record("manifest", manifest)
        request("PUT", up + "/parts/1", part, headers)
        done = json.loads(request("POST", up + "/complete", encrypted, headers))
        info = json.loads(request("GET", down + "?info=1"))
        assert info["expiryHours"] == 5 and "expiryDays" not in info
        assert done["expiresAt"] == info["expiresAt"] and abs(done["expiresAt"]-time.time()-18000) < 15
        assert record("manifest", request("GET", down + "?manifest=1"), True) == b"\0" + manifest
        ticket = json.loads(request("POST", down + "/queue"))["ticketId"]
        received = record("part", request("GET", down + "?ticket=" + ticket), True)
        assert received == b"\0" + data
        print("Trusted local HTTPS, 5h, E2EE matched SHA-256", digest(received[1:]))
    finally:
        request("DELETE", up, headers=headers)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("Run without Python optimization")
    smoke()
