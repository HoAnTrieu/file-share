import asyncio, os
from playwright.async_api import async_playwright

async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        page = await browser.new_page()
        # use a known uploaded file id from earlier? create fresh
        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(1000)
        with open("uitest2.bin","wb") as f: f.write(os.urandom(50000))
        await page.set_input_files("#fileInput", "uitest2.bin")
        await page.wait_for_timeout(500)
        await page.click("#uploadBtn")
        for i in range(60):
            await page.wait_for_timeout(500)
            if await page.is_visible("#shareCard"):
                break
        url = await page.text_content("#shareUrl")
        print("share url:", url)
        # open download page
        page2 = await browser.new_page()
        await page2.goto(url)
        await page2.wait_for_timeout(1500)
        # click download
        await page2.click("#dlBtn")
        await page2.wait_for_timeout(3000)
        print("download page status text:", await page2.text_content("#statusLine"))
        await browser.close()
asyncio.run(main())
