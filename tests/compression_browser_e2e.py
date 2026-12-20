"""Run once per MODE on a fresh, isolated rc.4 server (BASE)."""
import asyncio
import hashlib
import os
from pathlib import Path
import tempfile

from playwright.async_api import async_playwright

BASE = os.environ.get('BASE', 'http://127.0.0.1:18991')
MODE = os.environ.get('MODE', 'auto')
CHUNK = 4 * 1024 * 1024


async def check(browser, name, mime, data, auto, failure=None, native=False):
    page = await browser.new_page(accept_downloads=True)
    if failure:
        await page.add_init_script('Object.defineProperty(window, "CompressionStream", {value: ' + failure + ', configurable: true})')
    errors, puts, probes = [], [], []
    page.on('request', lambda r: probes.append(r) if '?peek=1' in r.url else None)
    page.on('pageerror', lambda e: errors.append(str(e)))
    page.on('request', lambda r: puts.append(r) if r.method == 'PUT' else None)
    await page.goto(BASE)
    await page.set_input_files('#fileInput', {'name': name, 'mimeType': mime, 'buffer': data})
    await page.click('#uploadBtn')
    if failure and MODE == 'force':
        await page.locator('#toast').filter(has_text='GZIP').wait_for(timeout=5000)
        await page.locator('#uploadBtn:enabled').wait_for()
        lanes = await (await page.request.get(BASE+'/api/queue/status')).json()
        assert lanes['upload']['active'] == 0 and not puts and not errors, (lanes, puts, errors)
        await page.close()
        return
    await page.locator('#shareCard').wait_for(timeout=20000)
    assert not errors, errors
    assert len(probes) == 1, f'normal upload needed {len(probes)} status requests'
    uid = (await page.locator('#shareUrl').inner_text()).rsplit('/', 1)[1]
    status = await (await page.request.get(f'{BASE}/api/uploads/{uid}?peek=1')).json()
    expected = {'auto': auto, 'off': ['raw']*len(auto), 'force': ['gzip']*len(auto)}[MODE]
    assert status['compressionMode'] == MODE
    assert status['partEncodings'] == {str(i+1): enc for i, enc in enumerate(expected)}, status['partEncodings']
    stored = sum(len(r.post_data_buffer) for r in puts)
    raw, gz = expected.count('raw'), expected.count('gzip')
    assert status['compressionStats'] == dict(rawParts=raw, gzipParts=gz, originalBytes=len(data), storedBytes=stored)
    line = await page.locator('#compressionLine').inner_text()
    for text in (MODE.upper(), f'RAW {raw}', f'GZIP {gz}', f'{len(data)} B', f'{stored} B', f'SAVED {len(data)-stored} B'):
        assert text in line, (text, line)
    got = await (await page.request.get(f'{BASE}/api/downloads/{uid}')).body()
    assert hashlib.sha256(got).digest() == hashlib.sha256(data).digest()
    if native:
        await page.add_init_script('window.showSaveFilePicker = undefined')
        await page.goto(f'{BASE}/d/{uid}')
        async with page.expect_download(timeout=20000) as event:
            await page.click('#dlBtn')
        with tempfile.TemporaryDirectory() as tmp:
            saved = Path(tmp) / name
            await (await event.value).save_as(saved)
            assert saved.read_bytes() == data
    print(name, line.encode('ascii', 'replace').decode())
    await page.close()


async def main():
    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=False)
        try:
            mixed = os.urandom(CHUNK) + bytes(CHUNK) + os.urandom(32)
            await check(browser, 'mixed.bin', 'application/octet-stream', mixed, ['raw','gzip','raw'], native=True)
            for mime in ['text/plain','image/jpeg','audio/mpeg','video/mp4','application/octet-stream']:
                await check(browser, 'noextension', mime, bytes(4096), ['gzip'])
            await check(browser, 'tiny.zip', 'application/zip', b'abc', ['raw'])
            for failure in ['undefined', 'class {constructor(){throw Error("broken")}}']:
                await check(browser, 'fallback.txt', 'text/plain', bytes(1024), ['raw'], failure)
        finally:
            await browser.close()
    print('COMPRESSION BROWSER E2E OK', MODE)


if __name__ == '__main__':
    asyncio.run(main())
