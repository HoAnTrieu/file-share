"""First visit, manual notices and E2EE on a disposable loopback server."""
import hashlib
from pathlib import Path
import tempfile

from playwright.sync_api import sync_playwright
from rc5_upload import build_binary, server


def test_info(browser, base, tmp):
    context = browser.new_context(locale="vi-VN", viewport={"width": 320, "height": 600})
    sender = context.new_page()
    sender.goto(base)
    assert sender.inner_text("#muteBtn") == "MUTED"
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
    assert sender.evaluate("AudioEngine.musicGain.gain.value === 0 && AudioEngine.sfxGain.gain.value === 0")
    sender.evaluate("localStorage.setItem('volume', '0.2')")
    sender.click("#muteBtn")
    sender.reload()
    assert sender.inner_text("#muteBtn") == "MUTE"
    assert sender.evaluate("document.getElementById('volSlider').value") == "0.2"
    assert not sender.is_visible("#infoDialog")
    assert sender.locator(".site-foot button").count() == 2
    data = b"notice test" * 100000
    sender.set_input_files("#fileInput", {"name": "notice.bin", "mimeType": "application/octet-stream", "buffer": data})
    sender.click("#uploadBtn")
    sender.click("#infoAbout")
    assert "E2EE" in sender.inner_text("#infoDialog")
    sender.wait_for_selector("#shareCard")
    sender.keyboard.press("Escape")
    sender.wait_for_selector("#infoDialog", state="hidden")
    assert sender.evaluate("document.activeElement.id") == "infoAbout"
    link = sender.inner_text("#shareUrl")
    other = sender.context.new_page()
    other.goto(link)
    assert other.inner_text("#muteBtn") == "MUTE"
    assert not other.is_visible("#infoDialog")
    other.close()
    receiver = browser.new_page(locale="en-US", viewport={"width": 1280, "height": 800})
    receiver.add_init_script("window.showSaveFilePicker = undefined")
    receiver.goto(link)
    assert receiver.inner_text("#muteBtn") == "MUTED"
    assert receiver.inner_text("#infoAgree") == "I agree"
    receiver.click("#infoDialog [lang=vi]")
    assert "Miễn trừ trách nhiệm" in receiver.inner_text("#infoDialog")
    receiver.click("#infoAgree")
    receiver.click("#infoDisclaimer")
    assert "Miễn trừ trách nhiệm" in receiver.inner_text("#infoDialog")
    receiver.click("#infoClose")
    receiver.click("#muteBtn")
    assert receiver.evaluate("localStorage.getItem('muted')") == "0"
    receiver.click("#muteBtn")
    receiver.goto(link)
    assert receiver.inner_text("#muteBtn") == "MUTED"
    assert receiver.locator("#leaveConfirm").count() == 1
    with receiver.expect_download() as event:
        receiver.click("#dlBtn")
    event.value.save_as(tmp / "received.bin")
    assert hashlib.sha256((tmp / "received.bin").read_bytes()).digest() == hashlib.sha256(data).digest()
    assert receiver.inner_text("#digestStatus") == "SHA-256 MATCHED"
    print("OK: VI/EN, first visit, reload, shared origin, fresh receiver, E2EE")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as folder, sync_playwright() as pw:
        tmp = Path(folder)
        with server(build_binary(tmp), env_extra={"LAN_HTTPS_URL": ""}) as base:
            with pw.chromium.launch(headless=False) as browser:
                test_info(browser, base, tmp)
