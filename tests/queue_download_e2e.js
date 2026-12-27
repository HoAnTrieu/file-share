// Queue E2E (Playwright). Run with your Playwright runner; BASE env overrides the URL.
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const BASE = process.env.BASE || 'http://127.0.0.1:18080';
const OUT = __dirname;
const TMP = process.env.TEMP || '.';
const errors = [];
const sha = b => crypto.createHash('sha256').update(b).digest('hex');

async function createTransfer(name, size) {
  const data = crypto.randomBytes(size);
  const cres = await fetch(BASE + '/api/uploads', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, size, mime: 'application/octet-stream', expiryDays: 7 }),
  });
  const info = await cres.json();
  if (cres.status !== 201) throw new Error('create ' + cres.status + ' ' + JSON.stringify(info));
  const cs = info.chunkSize;
  const total = info.totalParts;
  for (let n = 1; n <= total; n++) {
    const chunk = data.subarray((n - 1) * cs, Math.min(n * cs, size));
    const r = await fetch(`${BASE}/api/uploads/${info.uploadId}/parts/${n}`, {
      method: 'PUT', headers: { 'Content-Type': 'application/octet-stream' }, body: chunk,
    });
    if (r.status !== 204) throw new Error('part ' + n + ': ' + r.status);
  }
  const done = await fetch(`${BASE}/api/uploads/${info.uploadId}/complete`, { method: 'POST' });
  const cinfo = await done.json();
  return { url: cinfo.downloadUrl, hash: sha(data), name };
}

function wire(page, label) {
  page.on('pageerror', e => errors.push(`${label} PAGEERROR: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error') errors.push(`${label} CONSOLE: ${m.text()}`); });
}

async function prepare(page) {
  await page.goto('about:blank');
  try {
    const cdp = await page.context().newCDPSession(page);
    await cdp.send('Network.enable');
    await cdp.send('Network.emulateNetworkConditions', {
      offline: false, latency: 10, downloadThroughput: 2 * 1024 * 1024,
      uploadThroughput: 2 * 1024 * 1024, connectionType: 'cellular3g',
    });
  } catch (e) {
    console.log('CDP throttle unavailable:', e.message);
  }
}

(async () => {
  const transfers = [];
  for (let i = 0; i < 3; i++) {
    const t = await createTransfer(`queue-down-${i + 1}.bin`, 8 * 1024 * 1024);
    transfers.push(t);
    console.log('created', t.name, t.url);
  }

  const browser = await chromium.launch({ headless: true });
  const ctx1 = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const ctx2 = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const ctx3 = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const p1 = await ctx1.newPage(); const p2 = await ctx2.newPage(); const p3 = await ctx3.newPage();
  wire(p1, 'd1'); wire(p2, 'd2'); wire(p3, 'd3');
  await prepare(p1); await prepare(p2); await prepare(p3);

  async function openDownload(page, t) {
    await page.goto(t.url, { waitUntil: 'load' });
    await page.waitForTimeout(300);
    await page.evaluate(() => { window.showSaveFilePicker = undefined; });
  }
  await openDownload(p1, transfers[0]);
  await openDownload(p2, transfers[1]);
  await openDownload(p3, transfers[2]);

  // Hold the real reservation until both waiters are visible. Chromium can
  // buffer an entire native download before CDP throttling takes effect.
  let release, reserved;
  const gate = new Promise(resolve => { release = resolve; });
  const ready = new Promise(resolve => { reserved = resolve; });
  await p1.route('**/api/downloads/*/queue', async route => {
    const response = await route.fetch();
    reserved(response.status());
    await gate;
    await route.fulfill({response});
  });
  const d1P = p1.waitForEvent('download', { timeout: 90000 });
  await p1.click('#dlBtn');
  if (await ready !== 200) throw new Error('first reservation failed');
  const d2P = p2.waitForEvent('download', { timeout: 90000 });
  await p2.click('#dlBtn');
  await p2.waitForFunction(() => document.title.startsWith('[#2]'));
  const d3P = p3.waitForEvent('download', { timeout: 90000 });
  await p3.click('#dlBtn');
  await p3.waitForFunction(() => document.title.startsWith('[#3]'));

  await p2.locator('#queuePanel').waitFor({ state: 'visible', timeout: 10000 });
  await p3.locator('#queuePanel').waitFor({ state: 'visible', timeout: 10000 });
  console.log('d2:', await p2.title(), '|', await p2.textContent('#queueRank'), '|', await p2.textContent('#queueEta'));
  console.log('d3:', await p3.title(), '|', await p3.textContent('#queueRank'), '|', await p3.textContent('#queueEta'));
  if (!(await p2.title()).startsWith('[#2]')) throw new Error('d2 title');
  if (!(await p3.title()).startsWith('[#3]')) throw new Error('d3 title');
  await p2.screenshot({ path: path.join(OUT, 'audit_queue_download_desktop.png'), fullPage: true });
  await p3.screenshot({ path: path.join(OUT, 'audit_queue_download_mobile.png'), fullPage: true });

  release();
  const d1 = await d1P;
  const f1 = path.join(TMP, 'queue-down-1.got'); await d1.saveAs(f1);
  console.log('d1 hash:', sha(fs.readFileSync(f1)) === transfers[0].hash);
  await p2.locator('#queuePanel').waitFor({ state: 'hidden', timeout: 45000 });
  const d2 = await d2P;
  const f2 = path.join(TMP, 'queue-down-2.got'); await d2.saveAs(f2);
  console.log('d2 hash:', sha(fs.readFileSync(f2)) === transfers[1].hash);
  await p3.locator('#queuePanel').waitFor({ state: 'hidden', timeout: 45000 });
  const d3 = await d3P;
  const f3 = path.join(TMP, 'queue-down-3.got'); await d3.saveAs(f3);
  console.log('d3 hash:', sha(fs.readFileSync(f3)) === transfers[2].hash);
  if (sha(fs.readFileSync(f1)) !== transfers[0].hash) throw new Error('d1 checksum');
  if (sha(fs.readFileSync(f2)) !== transfers[1].hash) throw new Error('d2 checksum');
  if (sha(fs.readFileSync(f3)) !== transfers[2].hash) throw new Error('d3 checksum');

  console.log('errors:', JSON.stringify(errors));
  if (errors.length) throw new Error(errors.join(' | '));
  await browser.close();
  console.log('DOWNLOAD QUEUE E2E OK');
})().catch(e => { console.error('FAIL:', e.stack || e); process.exit(1); });
