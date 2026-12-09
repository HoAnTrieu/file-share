import asyncio
import os
import re
import tempfile
from playwright.async_api import async_playwright

BASE = os.environ.get("BASE", "http://127.0.0.1:18080")
OUT = os.path.join(os.path.dirname(__file__))
EXPECT = {
    1: re.compile(r"expires in 23h"),
    3: re.compile(r"expires in 2d 23h"),
    7: re.compile(r"expires in 6d 23h"),
}


async def run_choice(browser, days, viewport, shot):
    ctx = await browser.new_context(viewport=viewport)
    page = await ctx.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(f"d{days} pageerror: {e}"))
    page.on("console", lambda m: errors.append(f"d{days} console: {m.text}") if m.type == "error" else None)

    path = os.path.join(tempfile.gettempdir(), f"expiry-{days}.bin")
    with open(path, "wb") as f:
        f.write(os.urandom(64 * 1024))

    await page.goto(BASE, wait_until="load")
    await page.wait_for_timeout(400)
    await page.click(f'.seg[data-days="{days}"]')
    pressed = await page.get_attribute(f'.seg[data-days="{days}"]', "aria-pressed")
    assert pressed == "true", f"day {days}: aria-pressed={pressed}"

    await page.set_input_files("#fileInput", path)
    await page.wait_for_timeout(200)
    async with page.expect_request(
        lambda r: r.url.endswith("/api/uploads") and r.method == "POST"
    ) as req_info:
        await page.click("#uploadBtn")
    sent = (await req_info.value).post_data_json
    print(f"day {days}: request expiryDays={sent.get('expiryDays')}")
    assert sent.get("expiryDays") == days, sent

    await page.locator("#shareCard").wait_for(state="visible", timeout=30000)
    meta = await page.text_content("#shareMeta")
    print(f"day {days}: {meta}")
    assert EXPECT[days].search(meta), meta

    if shot:
        await page.screenshot(path=os.path.join(OUT, shot), full_page=True)

    url = await page.text_content("#shareUrl")
    ctx2 = await browser.new_context(viewport={"width": 800, "height": 600})
    dl = await ctx2.new_page()
    dl.on("pageerror", lambda e: errors.append(f"d{days} download pageerror: {e}"))
    await dl.goto(url, wait_until="load")
    await dl.wait_for_timeout(600)
    left = await dl.text_content("#expLeft")
    print(f"day {days}: fresh context {left}")
    assert EXPECT[days].search(left), left

    if viewport["width"] <= 480:
        overflow = await page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
        print(f"day {days}: horizontal overflow={overflow}px")
        assert overflow <= 0, f"mobile overflow {overflow}px"

    await ctx2.close()
    await ctx.close()
    assert not errors, errors


async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        await run_choice(browser, 1, {"width": 390, "height": 844}, "audit_expiry_mobile.png")
        await run_choice(browser, 3, {"width": 1280, "height": 800}, None)
        await run_choice(browser, 7, {"width": 1440, "height": 900}, "audit_expiry_desktop.png")
        await browser.close()
    print("EXPIRY MATRIX OK")


if __name__ == "__main__":
    asyncio.run(main())
