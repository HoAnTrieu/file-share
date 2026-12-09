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
        # try load audio.js manually
        try:
            await page.add_script_tag(url="http://127.0.0.1:18080/assets/audio.js")
            print("loaded manually, AudioEngine:", await page.evaluate("typeof window.AudioEngine"))
        except Exception as e:
            print("manual load error:", e)
        await browser.close()
asyncio.run(main())
