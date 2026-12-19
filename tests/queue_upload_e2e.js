// Queue E2E (Playwright). Run with your Playwright runner; BASE env overrides the URL.
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const BASE = process.env.BASE || 'http://127.0.0.1:18080';
const OUT = __dirname;
const TMP = process.env.TEMP || '.';
const errors = [];

function sha(b) { return crypto.createHash('sha256').update(b).digest('hex'); }

async function makeFile(name) {
  const p = path.join(TMP, name);
  fs.writeFileSync(p, crypto.randomBytes(24 * 1024 * 1024));
  return p;
}

function wire(page, label) {
  page.on('pageerror', e => errors.push(`${label} PAGEERROR: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error') errors.push(`${label} CONSOLE: ${m.text()}`); });
}

async function startUpload(page, file, gate) {
  await page.goto(BASE, { waitUntil: 'load' });
  await page.waitForTimeout(300);
  await page.route('**/api/uploads/*/parts/*', async route => {
    await gate;
    await route.continue();
  });
  await page.setInputFiles('#fileInput', file);
  await page.waitForTimeout(150);
  const respP = page.waitForResponse(r => r.url().endsWith('/api/uploads') && r.request().method() === 'POST');
  await page.click('#uploadBtn');
  const resp = await respP;
  return { status: resp.status(), json: await resp.json() };
}

(async () => {
  const browser = await chromium.launch({ headless: true });
  const ctx1 = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const ctx2 = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const ctx3 = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const p1 = await ctx1.newPage(); const p2 = await ctx2.newPage(); const p3 = await ctx3.newPage();
  wire(p1, 'p1'); wire(p2, 'p2'); wire(p3, 'p3');

  const f1 = await makeFile('queue-up-1.bin');
  const f2 = await makeFile('queue-up-2.bin');
  const f3 = await makeFile('queue-up-3.bin');
  const hashes = {
    [path.basename(f1)]: sha(fs.readFileSync(f1)),
    [path.basename(f2)]: sha(fs.readFileSync(f2)),
    [path.basename(f3)]: sha(fs.readFileSync(f3)),
  };

  let releaseFirst, releaseSecond;
  const first = new Promise(resolve => { releaseFirst = resolve; });
  const second = new Promise(resolve => { releaseSecond = resolve; });
  const r1 = await startUpload(p1, f1, first);
  console.log('p1 create:', r1.status, r1.json.queue.state);
  if (r1.status !== 201 || r1.json.queue.state !== 'active') throw new Error('p1 not active');

  const r2 = await startUpload(p2, f2, second);
  console.log('p2 create:', r2.status, r2.json.queue.state, 'pos', r2.json.queue.position);
  const r3 = await startUpload(p3, f3);
  console.log('p3 create:', r3.status, r3.json.queue.state, 'pos', r3.json.queue.position);
  if (r2.status !== 202 || r3.status !== 202) throw new Error('waiters were not queued');

  await p2.locator('#queuePanel').waitFor({ state: 'visible' });
  await p3.locator('#queuePanel').waitFor({ state: 'visible' });
  console.log('p2 title:', await p2.title(), '|', await p2.textContent('#queueRank'));
  console.log('p3 title:', await p3.title(), '|', await p3.textContent('#queueRank'));
  await p3.waitForFunction(() => document.title.startsWith('[#3]'));
  const t2 = await p2.title(), t3 = await p3.title();
  if (!t2.startsWith('[#2]')) throw new Error('p2 title: ' + t2);
  if (!t3.startsWith('[#3]')) throw new Error('p3 title: ' + t3);
  await p2.waitForFunction(() => document.querySelector('#queueRank')?.textContent.includes('#2 of 3'), null, { timeout: 8000 });
  await p3.waitForFunction(() => document.querySelector('#queueRank')?.textContent.includes('#3 of 3'), null, { timeout: 8000 });
  console.log('p2 eta:', await p2.textContent('#queueEta'));

  await p2.screenshot({ path: path.join(OUT, 'audit_queue_wait_desktop.png'), fullPage: true });
  await p3.screenshot({ path: path.join(OUT, 'audit_queue_wait_mobile.png'), fullPage: true });

  // Simulate one failed poll on p2 and verify reconnecting is shown, then recover.
  let failedOnce = false;
  await p2.route('**/api/queue/*', async route => {
    const u = route.request().url();
    if (!failedOnce && !u.endsWith('/status')) {
      failedOnce = true;
      await route.fulfill({ status: 200, contentType: 'application/json', body: '{"broken":' });
      return;
    }
    await route.continue();
  });
  await p2.waitForFunction(() => document.querySelector('#queueMsg') &&
    document.querySelector('#queueMsg').textContent.includes('reconnecting'), null, { timeout: 8000 });
  console.log('p2 poll failure shown:', await p2.textContent('#queueMsg'));
  await p2.unroute('**/api/queue/*');

  releaseFirst();
  await p1.locator('#shareCard').waitFor({ state: 'visible', timeout: 30000 });
  console.log('p1 done');
  await p2.locator('#queuePanel').waitFor({ state: 'hidden', timeout: 15000 });
  console.log('p2 active title:', await p2.title());
  await p3.waitForFunction(() => document.title.startsWith('[#2]'));
  const p3rank = await p3.textContent('#queueRank');
  releaseSecond();
  console.log('p3 moved to:', p3rank);
  if (!p3rank.includes('you are #2')) throw new Error('p3 did not move up: ' + p3rank);

  await p2.locator('#shareCard').waitFor({ state: 'visible', timeout: 30000 });
  console.log('p2 done');
  await p3.locator('#queuePanel').waitFor({ state: 'hidden', timeout: 15000 });
  await p3.locator('#shareCard').waitFor({ state: 'visible', timeout: 30000 });
  console.log('p3 done');

  const urls = [await p1.textContent('#shareUrl'), await p2.textContent('#shareUrl'), await p3.textContent('#shareUrl')];
  const names = ['queue-up-1.bin', 'queue-up-2.bin', 'queue-up-3.bin'];
  const dctx = await browser.newContext();
  for (let i = 0; i < 3; i++) {
    const page = await dctx.newPage();
    wire(page, 'download-' + (i + 1));
    await page.goto(urls[i], { waitUntil: 'load' });
    await page.waitForTimeout(300);
    await page.evaluate(() => { window.showSaveFilePicker = undefined; });
    const [dl] = await Promise.all([
      page.waitForEvent('download', { timeout: 90000 }),
      page.click('#dlBtn'),
    ]);
    const dst = path.join(TMP, names[i] + '.got');
    await dl.saveAs(dst);
    const got = sha(fs.readFileSync(dst));
    console.log(names[i], 'hash match:', got === hashes[names[i]]);
    if (got !== hashes[names[i]]) throw new Error('checksum mismatch ' + names[i]);
    await page.close();
  }
  await dctx.close();

  console.log('errors:', JSON.stringify(errors));
  if (errors.length) throw new Error(errors.join(' | '));
  await browser.close();
  console.log('UPLOAD QUEUE E2E OK');
})().catch(e => { console.error('FAIL:', e.stack || e); process.exit(1); });
