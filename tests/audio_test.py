import asyncio
from playwright.async_api import async_playwright

async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch(args=["--autoplay-policy=no-user-gesture-required"])
        page = await browser.new_page(viewport={"width":1440,"height":900})
        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(3000)
        # find audio element
        has_audio = await page.evaluate("!!document.querySelector('audio')")
        print("audio element exists:", has_audio)
        # AudioEngine state
        state = await page.evaluate("""() => {
            const ae = window.AudioEngine;
            return {audioEl: !!ae.audioEl, timer: !!ae.timer, enabled: ae.enabled};
        }""")
        print("AudioEngine state:", state)
        # try click to start
        await page.click("body")
        await page.wait_for_timeout(1000)
        state2 = await page.evaluate("""() => {
            const ae = window.AudioEngine;
            return {audioEl: !!ae.audioEl, timer: !!ae.timer, enabled: ae.enabled,
                    paused: ae.audioEl ? ae.audioEl.paused : null,
                    volume: ae.audioEl ? ae.audioEl.volume : (ae.musicGain ? ae.musicGain.gain.value : null)};
        }""")
        print("after click:", state2)
        # slider
        await page.set_input_files if False else None
        await page.fill("#volSlider", "0.2") if False else None
        await page.evaluate("document.getElementById('volSlider').value=0.2; document.getElementById('volSlider').dispatchEvent(new Event('input'))")
        await page.wait_for_timeout(200)
        vol = await page.evaluate("window.AudioEngine.audioEl ? window.AudioEngine.audioEl.volume : window.AudioEngine.musicGain.gain.value")
        print("volume after slider:", vol)
        # mute
        await page.click("#muteBtn")
        await page.wait_for_timeout(200)
        muted = await page.evaluate("window.AudioEngine.audioEl ? window.AudioEngine.audioEl.muted : (window.AudioEngine.musicGain.gain.value===0)")
        print("muted:", muted)
        # elementFromPoint check
        center_slider = await page.evaluate("""() => {
            const el = document.getElementById('volSlider');
            const r = el.getBoundingClientRect();
            const x = Math.floor(r.left + r.width/2), y = Math.floor(r.top + r.height/2);
            const top = document.elementFromPoint(x,y);
            return top && top.id === 'volSlider';
        }""")
        print("slider not covered:", center_slider)
        await browser.close()
asyncio.run(main())
