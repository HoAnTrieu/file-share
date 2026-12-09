import asyncio
import json
import os
import time
import urllib.request
import urllib.error

from playwright.async_api import async_playwright

WEB = "http://transfer.test:18080"
API = "http://127.0.0.1:18080"
RAW = os.path.join(os.path.dirname(os.path.abspath(__file__)), "raw_shots")
SAMPLE = os.path.join(RAW, "sample-video.mp4")
os.makedirs(RAW, exist_ok=True)

# 64 MiB neutral sample. Content is irrelevant; the UI shows a normal file.
if not os.path.exists(SAMPLE) or os.path.getsize(SAMPLE) != 64 * 1024 * 1024:
    block = b"TRANSFER.EXE sample payload\n" * 2048
    with open(SAMPLE, "wb") as f:
        left = 64 * 1024 * 1024
        while left > 0:
            n = min(len(block), left)
            f.write(block[:n])
            left -= n


def api(method, path, data=None, headers=None):
    h = dict(headers or {})
    body = data
    if isinstance(data, dict):
        body = json.dumps(data).encode()
        h.setdefault("Content-Type", "application/json")
    r = urllib.request.Request(API + path, data=body, method=method, headers=h)
    try:
        with urllib.request.urlopen(r, timeout=60) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()


async def main():
    errors = []
    async with async_playwright() as p:
        browser = await p.chromium.launch(args=["--host-resolver-rules=MAP transfer.test 127.0.0.1"])

        # home idle
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await ctx.new_page()
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
        await page.goto(WEB + "/", wait_until="networkidle")
        await page.wait_for_timeout(900)
        await page.screenshot(path=os.path.join(RAW, "web-home-desktop.png"))
        print("home desktop")

        # uploading: delay part requests so the progress state is visible
        await page.set_input_files("#fileInput", SAMPLE)
        await page.wait_for_timeout(200)
        async def slow_part(route):
            await asyncio.sleep(0.45)
            await route.continue_()
        await page.route("**/api/uploads/*/parts/*", slow_part)
        await page.click("#uploadBtn")
        await page.locator("#filePanel").wait_for(state="visible", timeout=10000)
        pct = 0
        for _ in range(40):
            txt = (await page.locator("#filePct").text_content()).strip().replace("%", "")
            pct = int(txt) if txt.isdigit() else 0
            if 5 <= pct < 100:
                break
            await page.wait_for_timeout(100)
        print("uploading pct", pct)
        await page.screenshot(path=os.path.join(RAW, "web-uploading.png"))
        await page.locator("#shareCard").wait_for(state="visible", timeout=120000)
        share_url = (await page.locator("#shareUrl").text_content()).strip()
        print("share", share_url)
        await page.locator("#shareCard").scroll_into_view_if_needed()
        await page.wait_for_timeout(400)
        await page.screenshot(path=os.path.join(RAW, "web-done.png"))
        print("done")
        await ctx.close()

        uid = share_url.rsplit("/", 1)[-1]

        # download page
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await ctx.new_page()
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
        await page.goto(share_url, wait_until="networkidle")
        await page.wait_for_timeout(700)
        await page.screenshot(path=os.path.join(RAW, "web-download.png"))
        print("download page")
        await ctx.close()

        # queue: hold the download lane with another client
        code, raw = api("POST", f"/api/downloads/{uid}/queue", headers={"User-Agent": "screenshot-holder"})
        print("holder", code)
        assert code == 200, raw
        holder = json.loads(raw)
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await ctx.new_page()
        page.on("pageerror", lambda e: errors.append(str(e)))
        page.on("console", lambda m: errors.append(m.text) if m.type == "error" else None)
        await page.goto(share_url, wait_until="networkidle")
        await page.locator("#dlBtn").click()
        await page.locator("#queuePanel").wait_for(state="visible", timeout=15000)
        await page.wait_for_timeout(900)
        await page.screenshot(path=os.path.join(RAW, "web-queue.png"))
        print("queue panel")
        await page.locator("#queueCancel").click()
        await page.wait_for_timeout(300)
        await ctx.close()
        api("DELETE", f"/api/queue/{holder['ticketId']}")

        # amber accent
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await ctx.new_page()
        await page.goto(WEB + "/", wait_until="networkidle")
        await page.locator('.accent-chip[data-accent="amber"]').click()
        await page.wait_for_timeout(500)
        await page.screenshot(path=os.path.join(RAW, "web-home-amber.png"))
        print("amber")
        await ctx.close()

        # mobile home
        ctx = await browser.new_context(viewport={"width": 390, "height": 844})
        page = await ctx.new_page()
        await page.goto(WEB + "/", wait_until="networkidle")
        await page.wait_for_timeout(900)
        await page.screenshot(path=os.path.join(RAW, "web-mobile.png"), full_page=True)
        print("mobile")
        await ctx.close()

        await browser.close()

    # remove the sample transfer after screenshots
    code, _ = api("DELETE", "/api/uploads/" + uid)
    print("delete sample", code)
    if errors:
        print("errors", errors)
        raise SystemExit(1)
    print("SCREENSHOTS OK")


if __name__ == "__main__":
    asyncio.run(main())
