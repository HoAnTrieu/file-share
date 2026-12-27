"""First visit, manual notices and E2EE on a disposable loopback server."""
import hashlib
from pathlib import Path
import tempfile
import re

from playwright.sync_api import sync_playwright
from rc5_upload import build_binary, server


def test_info(browser, base, tmp):
    context = browser.new_context(locale="vi-VN", viewport={"width": 320, "height": 600})
    sender = context.new_page()
    sender.goto(base)
    assert sender.is_visible("#infoDialog")
    assert sender.inner_text("#infoAgree") == "Đồng ý"
    sender.keyboard.press("Escape")
    assert sender.is_visible("#infoDialog")
    sender.click("#infoDialog [lang=en]")
    assert sender.inner_text("#infoAgree") == "I agree"
    sender.reload()
    assert sender.is_visible("#infoDialog")
    assert sender.evaluate("document.querySelector('#infoDialog').scrollWidth <= 320")
    sender.click("#infoAgree")
    assert sender.evaluate("localStorage.getItem('transfer.terms.v2')") == "accepted"
    sender.reload()
    assert not sender.is_visible("#infoDialog")
    assert sender.locator(".site-foot button").count() == 2
    data = b"notice test" * 100000
    sender.set_input_files("#fileInput", {"name": "notice.bin", "mimeType": "application/octet-stream", "buffer": data})
    sender.click("#uploadBtn")
    sender.click("#infoAbout")
    assert "E2EE" in sender.inner_text("#infoDialog")
    notice = sender.inner_text("#infoDialog")
    for phrase in ("MAX_STORAGE_BYTES", "HTTP 507", "does not evict valid links", "abuse controls are deferred", "no automatic bot detection"):
        assert phrase in notice, notice
    sender.click("#infoDialog [lang=vi]")
    notice_vi = sender.inner_text("#infoDialog")
    for phrase in ("MAX_STORAGE_BYTES", "HTTP 507", "không xóa các liên kết còn hiệu lực", "đang được xem xét", "không có cam kết tự động phát hiện bot"):
        assert phrase in notice_vi, notice_vi
    sender.wait_for_selector("#shareCard")
    sender.keyboard.press("Escape")
    sender.wait_for_selector("#infoDialog", state="hidden")
    assert sender.evaluate("document.activeElement.id") == "infoAbout"
    link = sender.inner_text("#shareUrl")
    other = sender.context.new_page()
    other.goto(link)
    assert not other.is_visible("#infoDialog")
    other.close()
    receiver = browser.new_page(locale="en-US", viewport={"width": 1280, "height": 800})
    receiver.add_init_script("window.showSaveFilePicker = undefined")
    receiver.goto(link)
    assert receiver.inner_text("#infoAgree") == "I agree"
    receiver.click("#infoDialog [lang=vi]")
    assert "Miễn trừ trách nhiệm" in receiver.inner_text("#infoDialog")
    receiver.click("#infoAgree")
    receiver.click("#infoDisclaimer")
    assert "Miễn trừ trách nhiệm" in receiver.inner_text("#infoDialog")
    receiver.click("#infoClose")
    assert receiver.locator("#leaveConfirm").count() == 1
    with receiver.expect_download() as event:
        receiver.click("#dlBtn")
    event.value.save_as(tmp / "received.bin")
    assert hashlib.sha256((tmp / "received.bin").read_bytes()).digest() == hashlib.sha256(data).digest()
    assert receiver.inner_text("#digestStatus") == "SHA-256 MATCHED"
    print("OK: VI/EN, quota notice, terms v2, first visit, shared origin, E2EE")


def test_507_feedback_paths():
    app = (Path(__file__).resolve().parent.parent / "web" / "app.js").read_text(encoding="utf-8")
    messages = re.findall(r'if \((?:status|res\.status) === 507\) throw new UploadError\("transient", "([^"]+)"\);', app)
    assert len(messages) == 2, messages
    assert messages[0] == messages[1], messages
    for phrase in ("HTTP 507", "STORAGE LIMIT", "KEEP THIS TAB OPEN", "RELOAD TO RESUME"):
        assert phrase in messages[0], messages[0]
    print("OK: both HTTP 507 paths provide clear recovery feedback")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as folder, sync_playwright() as pw:
        tmp = Path(folder)
        with server(build_binary(tmp), env_extra={"LAN_HTTPS_URL": ""}) as base:
            with pw.chromium.launch(headless=False) as browser:
                test_info(browser, base, tmp)
                test_507_feedback_paths()
