import asyncio
from playwright.async_api import async_playwright

async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        page = await browser.new_page(viewport={"width":1280,"height":800})
        await page.goto("http://127.0.0.1:18080/d/7m6wJd5v1oNCRY6zuwMqlg")
        await page.wait_for_timeout(1500)
        await page.screenshot(path="shot_desktop_download.png", full_page=True)
        # mobile
        page2 = await browser.new_page(viewport={"width":390,"height":844})
        await page2.goto("http://127.0.0.1:18080/d/7m6wJd5v1oNCRY6zuwMqlg")
        await page2.wait_for_timeout(1500)
        await page2.screenshot(path="shot_mobile_download.png", full_page=True)
        await browser.close()
asyncio.run(main())
print("done")
