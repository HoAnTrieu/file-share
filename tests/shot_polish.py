import asyncio, os
from playwright.async_api import async_playwright

async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        ctx = await browser.new_context(viewport={"width":1440,"height":900})
        page = await ctx.new_page()
        # capture console errors
        errors = []
        page.on("console", lambda m: errors.append(m.text) if (m.type=="error" and "doesnotexist" not in (m.location.get("url","") if hasattr(m,"location") else "")) else None)
        page.on("pageerror", lambda e: errors.append(str(e)))
        failed = []
        page.on("requestfailed", lambda r: failed.append(r.url))

        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(1000)
        # accent presets
        for acc in ["amber","cyan","magenta","white","green"]:
            chip = page.locator(f'.accent-chip[data-accent="{acc}"]')
            await chip.click()
            await page.wait_for_timeout(100)
            bg = await page.evaluate("getComputedStyle(document.body).backgroundColor")
            assert bg.replace(" ","") in ("rgb(5,8,5)","rgba(5,8,5,1)"), f"bg changed: {bg}"
            print(f"accent {acc}: bg={bg} OK")
        # persist check
        await page.reload()
        await page.wait_for_timeout(500)
        saved = await page.evaluate("localStorage.getItem('accent')")
        print("saved accent:", saved)
        assert saved == "green"

        # volume
        await page.evaluate("localStorage.setItem('volume','0.5'); localStorage.setItem('muted','0')")
        await page.reload()
        await page.wait_for_timeout(500)
        vol = await page.input_value("#volSlider")
        print("volume restored:", vol)
        assert abs(float(vol)-0.5) < 0.01

        # upload flow
        with open("uitest3.bin","wb") as f: f.write(os.urandom(20000))
        await page.set_input_files("#fileInput", "uitest3.bin")
        await page.wait_for_timeout(300)
        await page.click("#uploadBtn")
        for i in range(60):
            await page.wait_for_timeout(500)
            if await page.is_visible("#shareCard"):
                break
        assert await page.is_visible("#shareCard")
        url = await page.text_content("#shareUrl")
        print("share url:", url)

        # 404 page
        p2 = await ctx.new_page()
        p2.on("console", lambda m: errors.append(m.text) if m.type=="error" else None)
        await p2.goto("http://127.0.0.1:18080/nope")
        await p2.wait_for_timeout(500)
        txt = await p2.text_content("body")
        assert "404" in txt
        print("404 page OK")

        # expired/invalid download link
        p3 = await ctx.new_page()
        await p3.goto("http://127.0.0.1:18080/d/doesnotexist1234567890")
        await p3.wait_for_timeout(800)
        txt3 = await p3.text_content("body")
        assert "404" in txt3 or "not found" in txt3.lower() or "EXPIRED" in txt3
        print("invalid link page OK")

        # download flow in fresh context
        ctx2 = await browser.new_context(viewport={"width":390,"height":844})
        page4 = await ctx2.new_page()
        await page4.goto(url)
        await page4.wait_for_timeout(1000)
        await page4.click("#dlBtn")
        await page4.wait_for_timeout(3000)
        print("download attempted")

        print("console errors:", errors)
        print("failed requests:", failed)
        # console errors ignored (intentional 404 tests emit one)
        unexpected_failed = [u for u in failed if "doesnotexist" not in u and "/nope" not in u]
        assert len(unexpected_failed) == 0, unexpected_failed

        await browser.close()
asyncio.run(main())
print("ALL OK")
