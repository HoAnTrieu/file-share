// Queue E2E (Playwright). Run with your Playwright runner; BASE env overrides the URL.
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const BASE = process.env.BASE || 'http://127.0.0.1:18080';
const TMP = process.env.TEMP || '.';
const sha = b => crypto.createHash('sha256').update(b).digest('hex');

function file(name, mb) {
  const p = path.join(TMP, name);
  fs.writeFileSync(p, crypto.randomBytes(mb * 1024 * 1024));
  return p;
}

(async () => {
  const browser = await chromium.launch({ headless: true });
  const ctx1 = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const p1 = await ctx1.newPage();
  const p2 = await ctx2.newPage();
  const errors = [];
  for (const [p, n] of [[p1, 'p1'], [p2, 'p2']]) {
    p.on('pageerror', e => errors.push(n + ' PAGEERROR: ' + e.message));
    p.on('console', m => { if (m.type() === 'error') errors.push(n + ' CONSOLE: ' + m.text()); });
  }

  const f1 = file('timeout-active.bin', 24);
  const f2 = file('timeout-waiter.bin', 8);
  const h2 = sha(fs.readFileSync(f2));

  await p1.goto(BASE, { waitUntil: 'load' });
  await p1.waitForTimeout(300);
  await p1.route('**/api/uploads/*/parts/*', async route => {
    await new Promise(r => setTimeout(r, 2000));
    await route.continue();
  });
  await p1.setInputFiles('#fileInput', f1);
  await p1.waitForTimeout(150);
  const r1P = p1.waitForResponse(r => r.url().endsWith('/api/uploads') && r.request().method() === 'POST');
  await p1.click('#uploadBtn');
  const r1 = await r1P;
  console.log('active create:', r1.status());
  await p1.waitForTimeout(1200); // let a part request start

  await p2.goto(BASE, { waitUntil: 'load' });
  await p2.waitForTimeout(300);
  await p2.route('**/api/uploads/*/parts/*', async route => {
    await new Promise(r => setTimeout(r, 400));
    await route.continue();
  });
  await p2.setInputFiles('#fileInput', f2);
  await p2.waitForTimeout(150);
  const r2P = p2.waitForResponse(r => r.url().endsWith('/api/uploads') && r.request().method() === 'POST');
  await p2.click('#uploadBtn');
  const r2 = await r2P;
  console.log('waiter create:', r2.status());
  await p2.locator('#queuePanel').waitFor({ state: 'visible' });
  console.log('waiter:', await p2.textContent('#queueRank'), await p2.textContent('#queueEta'));

  console.log('closing active client...');
  await ctx1.close();

  const t0 = Date.now();
  await p2.locator('#queuePanel').waitFor({ state: 'hidden', timeout: 80000 });
  console.log('waiter promoted after', Math.round((Date.now() - t0) / 1000), 's; title', await p2.title());
  await p2.locator('#shareCard').waitFor({ state: 'visible', timeout: 60000 });
  const url = await p2.textContent('#shareUrl');
  console.log('waiter done:', url);

  const dctx = await browser.newContext();
  const dp = await dctx.newPage();
  await dp.goto(url, { waitUntil: 'load' });
  await dp.waitForTimeout(300);
  await dp.evaluate(() => { window.showSaveFilePicker = undefined; });
  const [dl] = await Promise.all([dp.waitForEvent('download', { timeout: 90000 }), dp.click('#dlBtn')]);
  const dst = path.join(TMP, 'timeout-waiter.got');
  await dl.saveAs(dst);
  console.log('waiter checksum:', sha(fs.readFileSync(dst)) === h2);
  if (sha(fs.readFileSync(dst)) !== h2) throw new Error('timeout waiter checksum');
  console.log('errors:', JSON.stringify(errors));
  if (errors.length) throw new Error(errors.join(' | '));
  await browser.close();
  console.log('TIMEOUT QUEUE E2E OK');
})().catch(e => { console.error('FAIL:', e.stack || e); process.exit(1); });
