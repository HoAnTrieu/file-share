"""Loopback-only Chromium → disposable Docker → Chromium disk round trip."""
import argparse
import hashlib
import random
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from playwright.sync_api import sync_playwright

MIB = 1 << 20
DOCKER = (["wsl", "-d", "Ubuntu-22.04", "--"] if sys.platform == "win32" else []) + ["docker"]


def docker(*args):
    return subprocess.check_output([*DOCKER, *args], text=True).strip()


def source(path, mib, noisy):
    digest = hashlib.sha256()
    rng = random.Random(5)
    with path.open("wb") as stream:
        for index in range(mib):
            data = rng.randbytes(MIB) if noisy else index.to_bytes(4, "little") * (MIB // 4)
            stream.write(data)
            digest.update(data)
    return digest.hexdigest()


def transfer(base, path, profile, interrupt, expected):
    with sync_playwright() as pw, pw.chromium.launch_persistent_context(
        str(profile.parent / "sender"), headless=True
    ) as ctx:
        page = ctx.new_page()
        page.goto(base)
        if page.is_visible("#infoAgree"):
            page.click("#infoAgree")
        page.set_input_files("#fileInput", str(path))
        start = time.monotonic()
        created = []
        page.on("request", lambda r: created.append(time.monotonic())
                if r.method == "POST" and r.url == base + "/api/uploads" else None)
        page.click("#uploadBtn")
        page.wait_for_selector('#shareCard:visible, #speedLine:text-is("UPLOAD STOPPED")', timeout=3600000)
        assert page.is_visible("#shareCard"), "upload stopped before sharing"
        assert page.inner_text("#digestValue") == expected
        url = page.inner_text("#shareUrl")
        assert url.startswith(base + "/d/") and "#v1." in url
        qr = page.locator("#qrWrap img")
        qr.evaluate("img => img.decode()")
        assert qr.evaluate("""img => {
          const css = getComputedStyle(img);
          return img.clientWidth - 2 * parseFloat(css.paddingLeft) === img.naturalWidth;
        }"""), "QR modules rescaled on desktop"
        sent = time.monotonic()
        print("pre-create / remaining upload seconds", created[0]-start, sent-created[0], flush=True)
    # A persistent browser can exit when its last tab closes. Use a new
    # browser and empty profile so the receiver only has the share link.
    with sync_playwright() as pw, pw.chromium.launch_persistent_context(
        str(profile), headless=True
    ) as ctx:
        page = ctx.new_page()
        ranges = []
        if interrupt:
            # Drop just the last byte of a small real response. The browser
            # must use the Go server's resume token at the verified boundary.
            page.add_init_script("""(() => {
              const original = window.fetch;
              window.dropped = false;
              window.fetch = async (...args) => {
                const response = await original(...args);
                if (!dropped && response.status === 200 && response.headers.has("X-Download-Resume")) {
                  window.dropped = true;
                  const body = await response.arrayBuffer();
                  return new Response(body.slice(0, -1), {headers: response.headers});
                }
                return response;
              };
            })();""")
            page.on("response", lambda r: ranges.append(r.request.headers.get("range"))
                    if r.status == 206 and "/api/downloads/" in r.url else None)
        page.add_init_script("""window.showSaveFilePicker = async ({suggestedName}) => {
          window.savedName = suggestedName;
          return (await navigator.storage.getDirectory()).getFileHandle("out", {create:true});
        }""")
        page.add_init_script("localStorage.setItem('transfer.terms.v1', 'accepted')")
        receiving = time.monotonic()
        page.goto(url)
        page.wait_for_selector("#dlBtn:enabled")
        assert page.inner_text("#digestValue") == expected
        page.click("#dlBtn")
        page.locator("#statusLine", has_text="Download complete.").wait_for(
            timeout=60000 if interrupt else 1800000)
        if interrupt:
            assert page.evaluate("window.dropped"), "response was not interrupted"
            assert len(ranges) == 1 and ranges[0].startswith("bytes="), ranges
            assert (ranges[0] == "bytes=0-") == (path.stat().st_size <= 4*MIB)
            print("resume 206", ranges[0])
        assert page.evaluate("savedName") == path.name
        assert page.inner_text("#digestStatus") == "SHA-256 MATCHED"
        print("receive seconds", time.monotonic()-receiving, flush=True)


def run(image, mib, root, interrupt, noisy):
    path = root / "rc5-soak.bin"
    expected = source(path, mib, noisy)
    profile = root / "profile"
    cid = docker("run", "--pull=never", "-d", "--read-only", "--user", "65532:65532",
                 "--security-opt=no-new-privileges:true", "--cap-drop=ALL", "--pids-limit=256",
                 "--memory=256m", "--memory-swap=256m",
                 "-v", "/data", "-p", "127.0.0.1::18080", "-e", "COMPRESS=auto", image)
    try:
        address = docker("port", cid, "18080/tcp")
        assert address.startswith("127.0.0.1:")
        transfer("http://" + address, path, profile, interrupt, expected)
        print("blob KiB on disk", docker("exec", cid, "du", "-sk", "/data/blobs").split()[0])
        # A persistent Chromium profile stores the OPFS payload on disk.
        files = [f for f in profile.rglob("*") if f.is_file() and f.stat().st_size == mib*MIB]
        assert len(files) == 1, "expected a unique saved file of the source size"
        with files[0].open("rb") as saved:
            assert hashlib.file_digest(saved, "sha256").hexdigest() == expected
        print("verified MiB / SHA-256", mib, expected)
    finally:
        try:
            print("peak cgroup bytes", docker("exec", cid, "cat", "/sys/fs/cgroup/memory.peak"))
            print("limit bytes", docker("exec", cid, "cat", "/sys/fs/cgroup/memory.max"))
            for line in docker("exec", cid, "cat", "/sys/fs/cgroup/memory.stat").splitlines():
                if line.split()[0] in ("anon", "file", "kernel"):
                    print("end", line)
            print(docker("exec", cid, "cat", "/sys/fs/cgroup/memory.events"))
        finally:
            docker("rm", "-fv", cid)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("image")
    parser.add_argument("--mib", type=int, default=9)
    parser.add_argument("--interrupt", action="store_true")
    parser.add_argument("--noise", action="store_true", help="use reproducible incompressible input")
    args = parser.parse_args()
    if not 1 <= args.mib <= 10240:
        parser.error("choose 1..10240 MiB")
    if args.interrupt and args.mib > 16:
        parser.error("interruption fixture limited to 16 MiB")
    with tempfile.TemporaryDirectory() as temp:
        run(args.image, args.mib, Path(temp), args.interrupt, args.noise)
