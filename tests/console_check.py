import asyncio
from playwright.async_api import async_playwright
async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        page = await browser.new_page()
        msgs=[]
        page.on("console", lambda m: msgs.append(f"{m.type}: {m.text}"))
        page.on("pageerror", lambda e: msgs.append(f"PAGEERROR: {e}"))
        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(2000)
        for m in msgs: print(m)
        print("AudioEngine defined:", await page.evaluate("typeof window.AudioEngine"))
        print("applyAccent defined:", await page.evaluate("typeof window.applyAccent"))
        print("uploadBtn exists:", await page.evaluate("!!document.getElementById('uploadBtn')"))
        await browser.close()
asyncio.run(main())
