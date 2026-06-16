// Generic Grafana screenshot helper (S11-06/07 visual verification). Logs in
// via the JSON endpoint (sets the session cookie), navigates to a Grafana path,
// waits for panels to render, and writes a PNG.
//
//   GRAFANA_URL (default http://localhost:3001)
//   GRAFANA_PATH (required) — e.g. /d/helmsman-tracing/...?from=now-15m&to=now
//   OUT (default test-results/grafana.png)
//   WAIT_MS (default 7000)
import { chromium } from 'playwright';

const base = process.env.GRAFANA_URL ?? 'http://localhost:3001';
const path = process.env.GRAFANA_PATH;
const out = process.env.OUT ?? 'test-results/grafana.png';
const waitMs = Number(process.env.WAIT_MS ?? 7000);
if (!path) throw new Error('GRAFANA_PATH env required');

const browser = await chromium.launch();
const ctx = await browser.newContext({ viewport: { width: 1600, height: 1100 } });
const login = await ctx.request.post(`${base}/login`, {
  data: { user: process.env.GF_USER ?? 'admin', password: process.env.GF_PASS ?? 'admin' },
});
if (!login.ok()) throw new Error(`grafana login failed: ${login.status()}`);

const page = await ctx.newPage();
await page.goto(`${base}${path}`, { waitUntil: 'networkidle' });
await page.waitForTimeout(waitMs);

// Optional: click an element by text first (e.g. to expand a collapsed group).
if (process.env.CLICK_TEXT) {
  try {
    await page.getByText(process.env.CLICK_TEXT, { exact: false }).first().click({ timeout: 4000 });
    await page.waitForTimeout(2000);
  } catch {
    /* not present */
  }
}

await page.screenshot({ path: out, fullPage: false });
console.log('wrote', out);
await browser.close();
