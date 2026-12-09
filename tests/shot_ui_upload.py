import asyncio, os
from playwright.async_api import async_playwright

async def main():
    # create small file
    with open("ui_test.bin","wb") as f: f.write(os.urandom(100000))
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        page = await browser.new_page(viewport={"width":1280,"height":800})
        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(1000)
        # set file via input
        await page.set_input_files("#fileInput", "ui_test.bin")
        await page.wait_for_timeout(500)
        await page.screenshot(path="shot_desktop_queued.png", full_page=True)
        await page.click("#uploadBtn")
        # wait for done
        for i in range(60):
            await page.wait_for_timeout(500)
            if await page.is_visible("#shareCard"):
                break
        await page.screenshot(path="shot_desktop_done.png", full_page=True)
        url = await page.text_content("#shareUrl")
        print("share url:", url)
        await browser.close()
asyncio.run(main())
