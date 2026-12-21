"""Local-only rc.4 browser experiment. Run from the repo root."""
import csv
import hashlib
import io
import json
import os
import random
import socket
import statistics
import subprocess
import tempfile
import time
import zipfile
from contextlib import contextmanager
from pathlib import Path

from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / 'docs/benchmarks/selective-20261221'
MODES = ['raw', 'auto', 'p1', 'p5', 'p10']
PART = 4 * 1024**2


def cases():
    rng = random.Random(20261221)
    noise = rng.randbytes(3 * PART)
    log = (b'2026-12-21 GET /health 200 5ms\n' * (PART // 10))[:3*PART]
    archive = io.BytesIO()
    with zipfile.ZipFile(archive, 'w') as z:
        z.writestr(zipfile.ZipInfo('noise.bin'), noise, zipfile.ZIP_DEFLATED)
    hidden_log, hidden_noise = bytearray(log[:PART]), bytearray(noise[:PART])
    for start, size in [(0, 16384), (PART//2-16384, 32768), (PART-16384, 16384)]:
        s = slice(start, start+size)
        hidden_log[s], hidden_noise[s] = noise[s], log[s]
    # Vary the compressible fraction in *each* 16 KiB window.
    marginal = b''.join(log[i:i+k] + noise[i+k:i+16384]
                        for k in (512, 1280, 2048) for i in range(0, PART, 16384))
    return {'zip': archive.getvalue(), 'random': noise, 'log': log,
            'mixed': noise[:PART]+log[PART:]+b'end',
            'marginal': marginal, 'hidden-log': bytes(hidden_log),
            'hidden-noise': bytes(hidden_noise)}


def validate(expected, received):
    if hashlib.sha256(expected).digest() != hashlib.sha256(received).digest():
        raise ValueError('SHA-256 mismatch')


@contextmanager
def server(exe):
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
    addr = f'127.0.0.1:{port}'
    base = 'http://' + addr
    with tempfile.TemporaryDirectory(dir=exe.parent) as data:
        proc = subprocess.Popen([exe, '-listen', addr, '-data', data, '-base-url', base],
                                env=dict(os.environ, COMPRESS='auto', ADMIN_TOKEN=''),
                                stderr=subprocess.DEVNULL)
        try:
            deadline = time.monotonic()+10
            while proc.poll() is None and time.monotonic() < deadline:
                with socket.socket() as conn:
                    conn.settimeout(.2)
                    if conn.connect_ex(('127.0.0.1', port)) == 0:
                        yield base
                        return
            raise RuntimeError('temporary server failed to start')
        finally:
            proc.terminate()
            proc.wait(timeout=10)


def run(page, base, path, data, row):
    page.goto(base)
    page.add_script_tag(path=ROOT/'tests/probe_compression.js')
    page.evaluate('mode => installProbe(mode)', row['mode'])
    page.set_input_files('#fileInput', path)
    cdp = page.context.new_cdp_session(page)
    cdp.send('Performance.enable')

    def counters():
        return {m['name']: m['value'] for m in cdp.send('Performance.getMetrics')['metrics']}

    before = counters()
    page.click('#uploadBtn')
    page.locator('#shareCard').wait_for(timeout=20000)
    after = counters()
    m = page.evaluate('metrics')
    complete = page.evaluate("""performance.getEntriesByType('resource')
        .filter(e=>new URL(e.name).pathname.endsWith('/complete')).map(e=>e.duration)""")
    events = m['events']
    puts = [e for e in events if e['kind'] == 'put']
    row.update(ms=round(m['end']-m['start'], 2), complete_ms=round(sum(complete), 2),
               first_put_ms=round(min(e['start'] for e in puts)-m['start'], 2),
               put_bytes=m['put_bytes'], full=m['full'], probes=m['probes'],
               renderer_task_ms=round(1000*(after['TaskDuration']-before['TaskDuration']), 2),
               heap_end=after['JSHeapUsedSize'], events=json.dumps(events, separators=(',', ':')))
    for kind in ('probe', 'gzip', 'put'):
        row[kind+'_ms'] = round(sum(e['ms'] for e in events if e['kind'] == kind), 2)
    uid = page.inner_text('#shareUrl').rsplit('/', 1)[1]
    status = page.request.get(f'{base}/api/uploads/{uid}?peek=1').json()
    stats = status['compressionStats']
    parts = (len(data)+PART-1)//PART
    row.update(stored=stats['storedBytes'], retries=len(puts)-parts,
               encoding=''.join(status['partEncodings'][str(i)][0] for i in range(1, parts+1)))
    response = page.request.get(f'{base}/api/downloads/{uid}')
    validate(data, response.body())
    if not (response.ok and complete and stats['originalBytes'] == len(data)
            and stats['rawParts'] + stats['gzipParts'] == parts
            and status['compressionMode'] == 'auto' and row['retries'] >= 0
            and (row['retries'] or row['put_bytes'] == row['stored'])):
        raise RuntimeError('inconsistent transfer metrics')


def summarize(rows):
    good = [r for r in rows if not r['error']]
    lines = ['# Chromium — nén chọn lọc trên loopback', '',
             f'Đạt SHA-256 và kiểm tra số liệu: {len(good)}/{len(rows)}. Lỗi: {len(rows)-len(good)}.',
             '', 'Trung vị tính bằng ms; khoảng trong ngoặc là min–max. `g` = GZIP, `r` = RAW theo thứ tự part.',
             '', '|Tệp|Chế độ|Lượt đạt|Click → link|PUT đầu|Số lần nén đủ|Byte lưu|Part|',
             '|---|---|---:|---:|---:|---:|---:|---|']
    for case in dict.fromkeys(r['case'] for r in good):
        for mode in MODES:
            group = [r for r in good if r['case'] == case and r['mode'] == mode]
            if not group:
                continue
            def med(key):
                return statistics.median(r[key] for r in group)
            times = [r['ms'] for r in group]
            enc = ','.join(sorted({r['encoding'] for r in group}))
            lines.append(f"|{case}|{mode}|{len(group)}|{med('ms'):.1f} ({min(times):.1f}–{max(times):.1f})|"
                         f"{med('first_put_ms'):.1f}|{med('full')}|{med('stored')}|{enc}|")
    return '\n'.join(lines)+'\n'


def main(out):
    rows = []
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as tmp, sync_playwright() as pw:
        exe = Path(tmp)/'transfer.exe'
        subprocess.run(['go', 'build', '-o', exe, '.'], cwd=ROOT, check=True)
        browser = pw.chromium.launch(headless=False)
        for case, data in cases().items():
            path = Path(tmp)/(case + ('.zip' if case == 'zip' else '.bin'))
            path.write_bytes(data)
            for rep in range(5):
                with server(exe) as base:
                    for mode in MODES[rep:]+MODES[:rep]:
                        row = dict(case=case, mode=mode, rep=rep+1, chromium=browser.version,
                                   size=len(data), sha256=hashlib.sha256(data).hexdigest(), error='')
                        page = browser.new_page()
                        try:
                            run(page, base, path, data, row)
                        except Exception as exc:
                            row['error'] = type(exc).__name__
                            print(case, mode, row['error'], flush=True)
                            if not rows:
                                print(str(exc).splitlines()[0][:150], flush=True)
                        finally:
                            page.close()
                        rows.append(row)
            print(case, len(rows), flush=True)
        browser.close()
    with (out/'runs.csv').open('w', newline='', encoding='utf8') as f:
        writer = csv.DictWriter(f, fieldnames=list(dict.fromkeys(k for row in rows for k in row)),
                                lineterminator='\n')
        writer.writeheader()
        writer.writerows(rows)
    (out/'README.md').write_text(summarize(rows), encoding='utf8')
    if any(r['error'] for r in rows):
        raise SystemExit(1)


if __name__ == '__main__':
    main(Path(os.getenv('BENCH_OUT', OUT.parent/'selective-local')))
