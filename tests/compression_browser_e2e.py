"""Opt-in gzip upload round trip on an isolated local server (set BASE)."""
import asyncio
import hashlib
import os
import tempfile

from playwright.async_api import async_playwright

BASE = os.environ.get("BASE", "http://127.0.0.1:18991")


async def main():
    data = (b"TRANSFER compression test 0123456789\n" * 160000)
    with tempfile.TemporaryDirectory() as tmp:
        path = os.path.join(tmp, "compressible.txt")
        with open(path, "wb") as f:
            f.write(data)
        async with async_playwright() as p:
            browser = await p.chromium.launch()
            page = await browser.new_page(accept_downloads=True)
            errors = []
            page.on("pageerror", lambda e: errors.append(str(e)))
            await page.goto(BASE)
            await page.set_input_files("#fileInput", path)
            await page.click("#uploadBtn")
            await page.locator("#shareCard").wait_for(state="visible", timeout=90000)
            assert not errors, errors
            link = await page.locator("#shareUrl").inner_text()
            assert "/d/" in link, link
            uid = link.rsplit("/", 1)[1]
            response = await page.request.get(BASE + "/api/uploads/" + uid)
            status = await response.json()
            assert status["partEncoding"] == "gzip", status
            response = await page.request.get(BASE + "/api/downloads/" + uid)
            got = await response.body()  # Playwright transparently decodes gzip
            assert hashlib.sha256(got).digest() == hashlib.sha256(data).digest()
            # The browser-native download is a separate code path from fetch.
            dl = await browser.new_page(accept_downloads=True)
            await dl.add_init_script("window.showSaveFilePicker = undefined")
            await dl.goto(BASE + "/d/" + uid)
            await dl.locator("#dlBtn").wait_for(state="visible")
            async with dl.expect_download(timeout=90000) as event:
                await dl.click("#dlBtn")
            download = await event.value
            saved = os.path.join(tmp, "download.txt")
            await download.save_as(saved)
            with open(saved, "rb") as f:
                assert f.read() == data
            await browser.close()
    print("COMPRESSION BROWSER E2E OK")


if __name__ == "__main__":
    asyncio.run(main())
