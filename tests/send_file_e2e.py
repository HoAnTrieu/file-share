import asyncio
import hashlib
import json
import os
import random
import shutil
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

from playwright.async_api import async_playwright

BASE = os.environ.get("BASE", "http://127.0.0.1:18080")
OUT = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(OUT)
EXE = os.path.join(REPO, "transfer.exe")
UA = "sendfile-holder"


def api(method, path, data=None, headers=None, base=None):
    base = base or BASE
    h = dict(headers or {})
    body = data
    if isinstance(data, dict):
        body = json.dumps(data).encode()
        h.setdefault("Content-Type", "application/json")
    r = urllib.request.Request(base + path, data=body, method=method, headers=h)
    try:
        with urllib.request.urlopen(r, timeout=60) as resp:
            raw = resp.read()
            return resp.status, raw
    except urllib.error.HTTPError as e:
        return e.code, e.read()


def upload(base, name="sendfile.bin", size=1024 * 1024):
    data = os.urandom(size)
    code, raw = api("POST", "/api/uploads", {
        "name": name, "size": size, "mime": "application/octet-stream",
        "expiryDays": 7}, base=base)
    assert code in (201, 202), (code, raw)
    uid = json.loads(raw)["uploadId"]
    code, raw = api("PUT", f"/api/uploads/{uid}/parts/1", data, {
        "Content-Type": "application/octet-stream",
        "X-Checksum": "sha256:" + hashlib.sha256(data).hexdigest()}, base=base)
    assert code == 204, (code, raw)
    code, raw = api("POST", f"/api/uploads/{uid}/complete", b"", base=base)
    assert code == 200, (code, raw)
    return uid


def queue_status(base=None):
    code, raw = api("GET", "/api/queue/status", base=base)
    assert code == 200, (code, raw)
    return json.loads(raw)


def wait_lane_free(base=None, timeout=35):
    end = time.time() + timeout
    while time.time() < end:
        st = queue_status(base)
        if st["download"]["active"] == 0 and st["download"]["waiting"] == 0:
            return st
        time.sleep(0.5)
    return queue_status(base)


def wait_health(base):
    for _ in range(40):
        try:
            code, raw = api("GET", "/api/healthz", base=base)
            if code == 200:
                return json.loads(raw)
        except Exception:
            pass
        time.sleep(0.25)
    raise RuntimeError("health timeout " + base)


def attach_errors(page, label):
    errs = []
    page.on("console", lambda m: errs.append(f"{label} console: {m.text}") if m.type == "error" else None)
    page.on("pageerror", lambda e: errs.append(f"{label} pageerror: {e}"))
    return errs


async def shot(page, name):
    await page.screenshot(path=os.path.join(OUT, name), full_page=True)
    print("shot", name)


async def assert_no_overflow(page, label):
    overflow = await page.evaluate("document.documentElement.scrollWidth - window.innerWidth")
    print(label, "overflow", overflow)
    assert overflow <= 0, f"{label} overflow {overflow}"


async def main():
    uid = upload(BASE)
    print("upload", uid)

    async with async_playwright() as p:
        browser = await p.chromium.launch()

        # ---- ready / idle ----
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900}, accept_downloads=True)
        await ctx.add_init_script("window.showSaveFilePicker = undefined;")
        page = await ctx.new_page()
        errs = attach_errors(page, "ready")
        await page.goto(f"{BASE}/d/{uid}", wait_until="networkidle")
        btn = page.locator("#sendFileBtn")
        assert await btn.is_visible()
        assert (await btn.text_content()).strip() == "[ SEND A FILE ]"
        assert "secondary" in (await btn.get_attribute("class"))
        await shot(page, "audit_sendfile_ready_desktop.png")
        await btn.click()
        await page.wait_for_url(BASE + "/")
        print("ready idle click -> /")
        assert not errs, errs
        await ctx.close()

        # mobile ready
        ctx = await browser.new_context(viewport={"width": 390, "height": 844})
        page = await ctx.new_page()
        await page.goto(f"{BASE}/d/{uid}", wait_until="networkidle")
        assert await page.locator("#sendFileBtn").is_visible()
        await shot(page, "audit_sendfile_ready_mobile.png")
        await assert_no_overflow(page, "ready mobile")
        await ctx.close()

        # ---- waiting ----
        wait_lane_free(timeout=35)
        code, raw = api("POST", f"/api/downloads/{uid}/queue", headers={"User-Agent": UA})
        print("holder queue", code, raw[:180])
        assert code == 200
        holder = json.loads(raw)
        assert holder["state"] == "active"
        assert queue_status()["download"]["active"] == 1

        ctx = await browser.new_context(viewport={"width": 1440, "height": 900}, accept_downloads=True)
        await ctx.add_init_script("window.showSaveFilePicker = undefined;")
        page = await ctx.new_page()
        errs = attach_errors(page, "waiting")
        await page.goto(f"{BASE}/d/{uid}", wait_until="networkidle")
        await page.locator("#dlBtn").click()
        await page.locator("#queuePanel").wait_for(state="visible", timeout=10000)
        assert (await page.locator("#sendFileBtn").text_content()).strip() == "[ BACK TO UPLOAD ]"
        st = queue_status()
        print("queue while waiting", st)
        assert st["download"]["waiting"] >= 1
        await shot(page, "audit_sendfile_waiting_desktop.png")

        await page.locator("#sendFileBtn").click()
        await page.locator("#leaveConfirm").wait_for(state="visible", timeout=5000)
        detail = (await page.locator("#leaveDetail").text_content()).strip()
        print("waiting confirm detail:", detail)
        assert "queue" in detail.lower()
        await shot(page, "audit_sendfile_confirm_desktop.png")
        await page.locator("#leaveBtn").click()
        await page.wait_for_url(BASE + "/")
        end = time.time() + 5
        while time.time() < end and queue_status()["download"]["waiting"] != 0:
            time.sleep(0.2)
        st = queue_status()
        print("queue after LEAVE", st)
        assert st["download"]["waiting"] == 0
        assert not errs, errs
        await ctx.close()

        # mobile waiting
        ctx = await browser.new_context(viewport={"width": 390, "height": 844}, accept_downloads=True)
        await ctx.add_init_script("window.showSaveFilePicker = undefined;")
        page = await ctx.new_page()
        await page.goto(f"{BASE}/d/{uid}", wait_until="networkidle")
        await page.locator("#dlBtn").click()
        await page.locator("#queuePanel").wait_for(state="visible", timeout=10000)
        assert (await page.locator("#sendFileBtn").text_content()).strip() == "[ BACK TO UPLOAD ]"
        await shot(page, "audit_sendfile_waiting_mobile.png")
        await page.locator("#sendFileBtn").click()
        await page.locator("#leaveConfirm").wait_for(state="visible", timeout=5000)
        await assert_no_overflow(page, "confirm mobile")
        await shot(page, "audit_sendfile_confirm_mobile.png")
        await page.locator("#stayBtn").click()
        await page.wait_for_timeout(300)
        assert page.url.startswith(BASE + "/d/")
        await page.locator("#queueCancel").click()
        await page.wait_for_timeout(300)
        await ctx.close()

        code, raw = api("DELETE", f"/api/queue/{holder['ticketId']}")
        print("holder cancel", code)
        wait_lane_free()

        # ---- downloading: STAY, then done ----
        wait_lane_free()
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900}, accept_downloads=True)
        await ctx.add_init_script("window.showSaveFilePicker = undefined;")
        page = await ctx.new_page()
        errs = attach_errors(page, "downloading")
        await page.goto(f"{BASE}/d/{uid}", wait_until="networkidle")
        await page.locator("#dlBtn").click()
        await page.wait_for_timeout(150)
        await page.locator("#sendFileBtn").click()
        await page.locator("#leaveConfirm").wait_for(state="visible", timeout=5000)
        focused = await page.evaluate("document.activeElement && document.activeElement.id")
        print("dialog focus:", focused)
        assert focused == "stayBtn"
        detail = (await page.locator("#leaveDetail").text_content()).strip()
        print("downloading confirm detail:", detail)
        assert "download" in detail.lower()
        await page.keyboard.press("Escape")
        await page.wait_for_timeout(150)
        assert not await page.locator("#leaveConfirm").is_visible()
        assert page.url.startswith(BASE + "/d/")
        print("Escape dismissed confirm")
        await page.locator("#sendFileBtn").click()
        await page.locator("#leaveConfirm").wait_for(state="visible", timeout=5000)
        await page.locator("#stayBtn").click()
        await page.wait_for_timeout(300)
        assert page.url.startswith(BASE + "/d/")
        print("STAY kept page")
        await page.wait_for_timeout(3300)
        assert not await page.locator("#dlBtn").is_disabled()
        await page.locator("#sendFileBtn").click()
        await page.wait_for_url(BASE + "/")
        print("done click -> /")
        assert not errs, errs
        await ctx.close()

        # ---- downloading: LEAVE (last, because an aborted stream keeps grace) ----
        wait_lane_free(timeout=35)
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900}, accept_downloads=True)
        await ctx.add_init_script("window.showSaveFilePicker = undefined;")
        page = await ctx.new_page()
        errs = attach_errors(page, "leave-download")
        await page.goto(f"{BASE}/d/{uid}", wait_until="networkidle")
        await page.locator("#dlBtn").click()
        await page.wait_for_timeout(150)
        await page.locator("#sendFileBtn").click()
        await page.locator("#leaveConfirm").wait_for(state="visible", timeout=5000)
        await page.locator("#leaveBtn").click()
        await page.wait_for_url(BASE + "/")
        print("LEAVE during download -> /")
        assert not errs, errs
        await ctx.close()

        # ---- expired (separate short-expiry instance) ----
        tmp = tempfile.mkdtemp(prefix="sendfile-expired-")
        proc = subprocess.Popen([EXE, "--port", "18096", "--data", tmp, "--short-expiry-seconds", "2"],
                                cwd=REPO, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            print("short server", wait_health("http://127.0.0.1:18096"))
            short_base = "http://127.0.0.1:18096"
            expired_uid = upload(short_base, "expired.bin", 64 * 1024)
            time.sleep(3)
            ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
            page = await ctx.new_page()
            errs = attach_errors(page, "expired")
            await page.goto(f"{short_base}/d/{expired_uid}", wait_until="networkidle")
            assert (await page.locator("#sendFileBtn").text_content()).strip() == "[ BACK TO UPLOAD ]"
            assert await page.locator("#sendFileBtn").is_visible()
            await shot(page, "audit_sendfile_expired_desktop.png")
            await page.locator("#sendFileBtn").click()
            await page.wait_for_url(short_base + "/")
            app_errs = [e for e in errs if "pageerror" in e]
            assert not app_errs, app_errs
            print("expired console", errs)
            await ctx.close()

            ctx = await browser.new_context(viewport={"width": 390, "height": 844})
            page = await ctx.new_page()
            await page.goto(f"{short_base}/d/{expired_uid}", wait_until="networkidle")
            assert (await page.locator("#sendFileBtn").text_content()).strip() == "[ BACK TO UPLOAD ]"
            await shot(page, "audit_sendfile_expired_mobile.png")
            await assert_no_overflow(page, "expired mobile")
            await ctx.close()
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except Exception:
                proc.kill()
            shutil.rmtree(tmp, ignore_errors=True)

        # ---- 404 route ----
        miss = f"/sendfile-missing-{random.randint(1000,9999)}"
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await ctx.new_page()
        errs = attach_errors(page, "404-route")
        await page.goto(BASE + miss, wait_until="load")
        await page.wait_for_timeout(900)
        link = page.locator("a.btn", has_text="[ BACK TO UPLOAD ]")
        assert await link.is_visible()
        await shot(page, "audit_sendfile_404_desktop.png")
        await link.click()
        await page.wait_for_url(BASE + "/")
        app_errs = [e for e in errs if "pageerror" in e]
        assert not app_errs, app_errs
        print("404 route console", errs)
        await ctx.close()

        # mobile 404
        ctx = await browser.new_context(viewport={"width": 390, "height": 844})
        page = await ctx.new_page()
        await page.goto(BASE + f"/sendfile-missing-{random.randint(1000,9999)}", wait_until="load")
        await page.wait_for_timeout(900)
        assert await page.locator("a.btn", has_text="[ BACK TO UPLOAD ]").is_visible()
        await shot(page, "audit_sendfile_404_mobile.png")
        await assert_no_overflow(page, "404 mobile")
        await ctx.close()

        # ---- download page missing-file state ----
        ctx = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await ctx.new_page()
        errs = attach_errors(page, "missing-file")
        await page.goto(BASE + "/d/sendfile-does-not-exist", wait_until="networkidle")
        assert (await page.locator("#sendFileBtn").text_content()).strip() == "[ BACK TO UPLOAD ]"
        await page.locator("#sendFileBtn").click()
        await page.wait_for_url(BASE + "/")
        app_errs = [e for e in errs if "pageerror" in e]
        assert not app_errs, app_errs
        print("missing-file console", errs)
        await ctx.close()

        await browser.close()

    print("SEND FILE E2E OK")


if __name__ == "__main__":
    asyncio.run(main())
