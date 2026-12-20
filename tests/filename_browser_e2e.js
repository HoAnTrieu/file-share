// Run against an isolated server: this creates a transfer and downloads it.
const { chromium } = require("playwright");
const base = process.env.BASE || "http://127.0.0.1:18991";
const widths = [320, 360, 390, 768];
const name = "Dữ-liệu-" + "A".repeat(200) + ".psp";

(async () => {
  const browser = await chromium.launch({ headless: false });
  try {
    const page = await browser.newPage({ viewport: { width: 320, height: 800 } });
    const errors = [];
    page.on("pageerror", e => errors.push(e.message));
    async function check(stage, selector) {
      await page.locator(selector).waitFor();
      await page.evaluate(() => document.fonts.ready);
      for (const width of widths) {
        await page.setViewportSize({ width, height: 800 });
        const overflow = await page.locator(selector).evaluate(panel => {
          const bounds = panel.getBoundingClientRect();
          return Math.max(panel.scrollWidth - panel.clientWidth,
            bounds.right - innerWidth, -bounds.left);
        });
        if (overflow > 1) errors.push(`${stage} at ${width}px: overflow ${overflow}px`);
      }
    }

    await page.goto(base);
    const buffer = Buffer.alloc(1024 * 1024, 65);
    await page.locator("#fileInput").setInputFiles({ name, buffer, mimeType: "application/octet-stream" });
    await check("selection", "#filePanel");
    await page.locator("#uploadBtn").click();
    await page.locator("#shareCard").waitFor();
    await check("progress", "#filePanel");
    await check("compression", "#compressionLine");
    if (await page.locator("#filePct").textContent() !== "100%") errors.push("missing completion");
    const url = await page.locator("#shareUrl").textContent();
    const id = url.split("/").pop();
    await page.goto(`${base}/d/${id}`);
    await page.locator("#downloadArea").getByText(name, { exact: true }).waitFor();
    await check("download", "#downloadArea .panel:first-child");
    const response = await page.request.get(`${base}/api/downloads/${id}`);
    if (!response.ok() || !(await response.body()).equals(buffer)) errors.push("round-trip mismatch");
    if (errors.length) throw new Error(errors.join("\n"));
    console.log("Long filename round trip passed:", widths);
  } finally {
    await browser.close();
  }
})().catch(e => { console.error(e); process.exitCode = 1; });
