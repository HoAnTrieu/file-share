import asyncio
from playwright.async_api import async_playwright
async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        page = await browser.new_page()
        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(1000)
        with open("uitest3.bin","wb") as f: f.write(b"x"*20000)
        await page.set_input_files("#fileInput", "uitest3.bin")
        await page.wait_for_timeout(500)
        print("visible:", await page.is_visible("#uploadBtn"))
        print("disabled:", await page.get_attribute("#uploadBtn","disabled"))
        print("filePanel display:", await page.evaluate('document.getElementById("filePanel").style.display'))
        await browser.close()
asyncio.run(main())
