import asyncio
from playwright.async_api import async_playwright
from PIL import Image
import numpy as np

async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch()
        page = await browser.new_page(viewport={"width":1440,"height":900})
        await page.goto("http://127.0.0.1:18080/")
        await page.wait_for_timeout(2000)
        await page.screenshot(path="bg_test.png")
        html_bg = await page.evaluate("getComputedStyle(document.documentElement).backgroundColor")
        body_bg = await page.evaluate("getComputedStyle(document.body).backgroundColor")
        print("html bg:", html_bg)
        print("body bg:", body_bg)
        await browser.close()
    img = Image.open("bg_test.png").convert("RGB")
    arr = np.array(img)
    # sample 5 points in empty areas (corners-ish, center bottom)
    pts = [(10,10),(1430,10),(10,890),(1430,890),(720,850)]
    for x,y in pts:
        r,g,b = arr[y,x]
        lum = 0.2126*r+0.7152*g+0.0722*b
        print(f"point ({x},{y}): rgb=({r},{g},{b}) lum={lum:.1f}")
asyncio.run(main())
