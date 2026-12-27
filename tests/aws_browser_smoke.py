"""Opt-in small browser round trip. No benchmark, trace, screenshot or link output."""
import hashlib
import os
import sys
import time
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib.parse import urlsplit

from playwright.sync_api import sync_playwright


def run(base):
    with sync_playwright() as pw, TemporaryDirectory() as tmp:
        browser = pw.chromium.launch()
        try:
            sender = browser.new_page(locale="en-US")
            sender.goto(base)
            sender.click("#infoAgree")
            sender.wait_for_selector('#expiryRow [data-hours="5"][aria-pressed="true"]')
            assert sender.locator("#expiryRow [data-hours]").count() == 8
            data = os.urandom(131072)
            sender.set_input_files("#fileInput", {
                "name": "smoke.bin", "mimeType": "application/octet-stream", "buffer": data})
            with sender.expect_response(lambda r: r.url.endswith("/complete") and r.status == 200) as res:
                sender.click("#uploadBtn")
            expiry = res.value.json()["expiresAt"]
            assert abs(expiry - time.time() - 18000) < 60
            sender.wait_for_selector("#shareCard")
            link = sender.inner_text("#shareUrl")
            assert link.startswith(base + "/d/") and urlsplit(link).fragment
            receiver = browser.new_page(locale="en-US")
            receiver.add_init_script("window.showSaveFilePicker = undefined")
            receiver.goto(link)
            receiver.click("#infoAgree")
            with receiver.expect_download() as event:
                receiver.click("#dlBtn")
            out = Path(tmp) / "received.bin"
            event.value.save_as(out)
            sha = hashlib.sha256(out.read_bytes()).hexdigest()
            assert sha == hashlib.sha256(data).hexdigest()
            assert receiver.inner_text("#digestStatus") == "SHA-256 MATCHED"
            assert not urlsplit(receiver.url).fragment
            print("Chromium: 8 options, 5h, fragment cleared, E2EE SHA-256 matched", sha)
        finally:
            browser.close()


if __name__ == "__main__":
    if not __debug__ or len(sys.argv) != 2:
        raise SystemExit("Specify --aws, --local or a loopback HTTP base URL, without -O")
    base = sys.argv[1]
    if base == "--local":
        from rc5_upload import build_binary, server
        env = dict(MAX_FILE_BYTES="6442450944", EXPIRY_HOURS="1,3,5,6,9,12,24,48",
                   DEFAULT_EXPIRY_HOURS="5", LAN_HTTPS_URL="")
        with TemporaryDirectory() as directory:
            with server(build_binary(Path(directory)), env_extra=env) as url:
                raise SystemExit(os.spawnv(os.P_WAIT, sys.executable, [sys.executable, "-B", __file__, url]))
    if base == "--aws":
        base = "https://transfer-aws.mrhattheit.org"
    elif not base.startswith("http://127.0.0.1:") or not base.split(":")[-1].isdigit():
        raise SystemExit("Unsupported target")
    try:
        run(base)
    except Exception as exc:
        # Playwright errors can include the full URL including its secret.
        import traceback
        print("Smoke failed:", type(exc).__name__, "at lines",
              [f.lineno for f in traceback.extract_tb(exc.__traceback__) if f.filename == __file__])
        raise SystemExit(1) from None
