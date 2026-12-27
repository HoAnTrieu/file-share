"""Focused browser tests for Task 3: runtime /api/policy consumption and v1/v2 recovery."""
import functools
import http.server
import json
import os
import socketserver
import threading
from pathlib import Path
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parent.parent
WEB_DIR = ROOT / "web"

AWS_POLICY = {
    "maxFileBytes": 6442450944,
    "expiryHours": [1, 3, 5, 6, 9, 12, 24, 48],
    "defaultExpiryHours": 5,
}

LEGACY_POLICY = {
    "maxFileBytes": 10737418240,
    "expiryDays": [1, 3, 7],
    "defaultExpiryDays": 7,
}


class QuietHandler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, format, *args):
        pass

    def translate_path(self, path):
        # Serve /assets/* from web/* just like the Go server does.
        if path.startswith("/assets/"):
            path = "/" + path[len("/assets/"):]
        return super().translate_path(path)


def start_static_server():
    handler = functools.partial(QuietHandler, directory=str(WEB_DIR))
    httpd = socketserver.TCPServer(("127.0.0.1", 0), handler)
    port = httpd.server_address[1]
    t = threading.Thread(target=httpd.serve_forever, daemon=True)
    t.start()
    return httpd, port


def run_tests():
    httpd, port = start_static_server()
    base_url = f"http://127.0.0.1:{port}"
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            try:
                # 1. AWS policy: choices, default 5h, exact 6 GiB ceiling, create payload
                ctx = browser.new_context()
                page = ctx.new_page()
                create_requests = []

                def handle_aws_policy(route):
                    route.fulfill(
                        status=200,
                        content_type="application/json",
                        body=json.dumps(AWS_POLICY),
                    )

                def handle_create(route):
                    req = route.request
                    if req.method == "POST":
                        create_requests.append(json.loads(req.post_data or "{}"))
                    route.fulfill(
                        status=503,
                        content_type="application/json",
                        body=json.dumps({"error": "queue_full_test"}),
                    )

                page.route("**/api/policy", handle_aws_policy)
                page.route("**/api/uploads", handle_create)
                page.route("**/api/queue/status", lambda r: r.fulfill(status=200, content_type="application/json", body="{}"))

                page.goto(base_url, wait_until="networkidle")
                page.wait_for_selector("#expiryRow .seg[data-hours='5'].active")

                buttons = page.locator("#expiryRow .seg").all()
                hours = [int(b.get_attribute("data-hours")) for b in buttons]
                assert hours == [1, 3, 5, 6, 9, 12, 24, 48], f"Unexpected hours: {hours}"
                assert page.locator("#expiryRow .seg[data-hours='5']").get_attribute("aria-pressed") == "true"
                assert "6 GiB" in page.locator("#dropHint").inner_text()

                # Test exact 6 GiB accepted and 6 GiB + 1 byte rejected
                exact_ok = page.evaluate("""() => {
                    const f1 = { name: "exact6g.bin", size: 6442450944, type: "application/octet-stream", lastModified: 1 };
                    const m1 = validateFileMeta(f1);
                    let overRejected = false;
                    try {
                        validateFileMeta({ name: "over6g.bin", size: 6442450945, type: "application/octet-stream", lastModified: 1 });
                    } catch (e) {
                        overRejected = e instanceof UploadError;
                    }
                    return { count: m1.count, overRejected };
                }""")
                assert exact_ok["count"] == 1536, f"Expected 1536 parts, got {exact_ok}"
                assert exact_ok["overRejected"] is True, "Expected 6 GiB + 1 byte to be rejected"

                # Upload a small file and verify create payload has expiryHours and no size
                page.set_input_files("#fileInput", {
                    "name": "hello.txt",
                    "mimeType": "text/plain",
                    "buffer": b"hello aws policy",
                })
                page.wait_for_function("() => !document.getElementById('uploadBtn').disabled")
                page.evaluate("document.getElementById('infoDialog')?.close()")
                page.click("#uploadBtn")
                page.wait_for_timeout(500)
                assert len(create_requests) >= 1, "Expected POST /api/uploads"
                req0 = create_requests[0]
                assert req0.get("expiryHours") == 5, f"Expected expiryHours=5, got {req0}"
                assert "expiryDays" not in req0, f"Unexpected expiryDays in {req0}"
                assert "size" not in req0, f"Unexpected size in {req0}"
                ctx.close()
                print("PASS: AWS policy, 5h default, 6 GiB exact ceiling, create payload")

                # 2. Unavailable / invalid policy leaves upload disabled with diagnostic
                ctx = browser.new_context()
                page = ctx.new_page()
                page.route("**/api/policy", lambda r: r.fulfill(status=500, body="server error"))
                page.route("**/api/queue/status", lambda r: r.fulfill(status=200, content_type="application/json", body="{}"))
                page.goto(base_url, wait_until="networkidle")
                page.wait_for_timeout(300)
                assert page.locator("#uploadBtn").is_disabled(), "uploadBtn must remain disabled on policy error"
                warn_text = page.locator("#capabilityWarning").inner_text()
                assert "POLICY" in warn_text.upper(), f"Expected policy diagnostic, got: {warn_text!r}"
                assert "10 GB" not in page.locator(".sub").inner_text()
                assert "7 days" not in page.locator(".sub").inner_text()
                assert "10 GB" not in page.locator("#dropHint").inner_text()
                assert page.locator("#expiryRow .seg").count() == 0
                page.set_input_files("#fileInput", {
                    "name": "blocked.txt",
                    "mimeType": "text/plain",
                    "buffer": b"should stay blocked",
                })
                assert page.locator("#uploadBtn").is_disabled(), "uploadBtn must stay disabled even after file selection"
                ctx.close()
                print("PASS: Unavailable policy disables upload with diagnostic")

                # 3. Legacy day policy
                ctx = browser.new_context()
                page = ctx.new_page()
                legacy_reqs = []
                page.route("**/api/policy", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(LEGACY_POLICY)))
                page.route("**/api/uploads", lambda r: (
                    legacy_reqs.append(json.loads(r.request.post_data or "{}")),
                    r.fulfill(status=503, content_type="application/json", body=json.dumps({"error": "queue_full_test"})),
                ))
                page.route("**/api/queue/status", lambda r: r.fulfill(status=200, content_type="application/json", body="{}"))
                page.goto(base_url, wait_until="networkidle")
                page.wait_for_selector("#expiryRow .seg[data-days='7'].active")
                assert "10 GB" in page.locator("#dropHint").inner_text()
                page.set_input_files("#fileInput", {
                    "name": "legacy.txt",
                    "mimeType": "text/plain",
                    "buffer": b"hello legacy",
                })
                page.wait_for_function("() => !document.getElementById('uploadBtn').disabled")
                page.evaluate("document.getElementById('infoDialog')?.close()")
                page.click("#uploadBtn")
                page.wait_for_timeout(500)
                assert len(legacy_reqs) >= 1, "Expected POST /api/uploads in legacy mode"
                assert legacy_reqs[0].get("expiryDays") == 7, f"Expected expiryDays=7, got {legacy_reqs[0]}"
                assert "expiryHours" not in legacy_reqs[0]
                assert "size" not in legacy_reqs[0]
                ctx.close()
                print("PASS: Legacy day policy")

                # 4. v1 day-state vs v2 hour-state recovery
                ctx = browser.new_context()
                page = ctx.new_page()
                page.route("**/api/policy", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(AWS_POLICY)))
                page.route("**/api/queue/status", lambda r: r.fulfill(status=200, content_type="application/json", body="{}"))
                page.goto(base_url, wait_until="networkidle")
                page.wait_for_selector("#expiryRow .seg[data-hours='5'].active")
                res = page.evaluate(r"""() => {
                    const base = {
                        id: bytesToB64url(new Uint8Array(16).fill(1)),
                        secret: bytesToB64url(new Uint8Array(32).fill(2)),
                        writeToken: bytesToB64url(new Uint8Array(32).fill(3)),
                        chunkSize: 4194304,
                        totalParts: 1,
                        compressionMode: "auto",
                        expiresAt: Math.floor(Date.now() / 1000) + 3600,
                        name: "test.bin",
                        mime: "application/octet-stream",
                        size: 1024,
                        lastModified: 1,
                        originalSha256: "0".repeat(64),
                        createdAt: Math.floor(Date.now() / 1000),
                        parts: {},
                        manifest: null,
                        ticket: bytesToB64url(new Uint8Array(16).fill(4)),
                    };
                    const v1 = Object.assign({}, base, { v: 1, expiryDays: 7 });
                    const v2 = Object.assign({}, base, { v: 2, expiryHours: 5 });
                    const loadedV1 = runtimeStateFromLoaded(v1);
                    const loadedV2 = runtimeStateFromLoaded(v2);
                    const v1Compat = isRecoveryPolicyCompatible(loadedV1);
                    const v2Compat = isRecoveryPolicyCompatible(loadedV2);
                    return {
                        v1Version: loadedV1.v,
                        v1Days: loadedV1.expiryDays,
                        v1Compat,
                        v2Version: loadedV2.v,
                        v2Hours: loadedV2.expiryHours,
                        v2Compat,
                    };
                }""")
                assert res["v1Version"] == 1 and res["v1Days"] == 7 and res["v1Compat"] is False, f"v1 check failed: {res}"
                assert res["v2Version"] == 2 and res["v2Hours"] == 5 and res["v2Compat"] is True, f"v2 check failed: {res}"
                ctx.close()
                print("PASS: v1 day-state not converted, v2 hour-state accepted")

                # 5. Dynamic expiresAt in v2 status vs v1 status
                ctx = browser.new_context()
                page = ctx.new_page()
                page.route("**/api/policy", lambda r: r.fulfill(status=200, content_type="application/json", body=json.dumps(AWS_POLICY)))
                page.route("**/api/queue/status", lambda r: r.fulfill(status=200, content_type="application/json", body="{}"))
                page.goto(base_url, wait_until="networkidle")
                page.wait_for_selector("#expiryRow .seg[data-hours='5'].active")
                dyn = page.evaluate("""() => {
                    const now = Math.floor(Date.now() / 1000);
                    const v2Ctx = {
                        state: {
                            v: 2,
                            id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                            totalParts: 1,
                            compressionMode: "auto",
                            expiresAt: now + 86400,
                            expiryHours: 5,
                            parts: {},
                            manifest: null,
                        }
                    };
                    const advanced = now + 90000;
                    validateStatusData(v2Ctx, {
                        uploadId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                        status: "uploading",
                        totalParts: 1,
                        compressionMode: "auto",
                        expiresAt: advanced,
                        parts: [],
                    });
                    const v2Updated = v2Ctx.state.expiresAt === advanced;

                    const v1Ctx = {
                        state: {
                            v: 1,
                            id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                            totalParts: 1,
                            compressionMode: "auto",
                            expiresAt: now + 86400,
                            expiryDays: 7,
                            parts: {},
                            manifest: null,
                        }
                    };
                    let v1Rejected = false;
                    try {
                        validateStatusData(v1Ctx, {
                            uploadId: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
                            status: "uploading",
                            totalParts: 1,
                            compressionMode: "auto",
                            expiresAt: advanced,
                            parts: [],
                        });
                    } catch (e) {
                        v1Rejected = e instanceof UploadError;
                    }
                    return { v2Updated, v1Rejected };
                }""")
                assert dyn["v2Updated"] is True, f"Expected v2 expiresAt to update: {dyn}"
                assert dyn["v1Rejected"] is True, f"Expected v1 changed expiresAt to be rejected: {dyn}"
                ctx.close()
                print("PASS: Dynamic expiresAt accepted/updated for v2, rejected for v1")
            finally:
                browser.close()
    finally:
        httpd.shutdown()


if __name__ == "__main__":
    run_tests()
