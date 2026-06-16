// One-off: capture a Grafana → Explore → Tempo trace screenshot for S11-05
// visual verification (ADR-031). Logs into Grafana, deep-links to the run's
// trace, waits for the span tree, and writes a PNG into test-results/.
//
//   GRAFANA_URL (default http://localhost:3001)
//   TRACE_ID    (required) — the Tempo trace to open
//   OUT         (default test-results/observability-tempo-trace.png)
import { chromium } from 'playwright';

const base = process.env.GRAFANA_URL ?? 'http://localhost:3001';
const traceID = process.env.TRACE_ID;
const out = process.env.OUT ?? 'test-results/observability-tempo-trace.png';
if (!traceID) throw new Error('TRACE_ID env required');

const panes = {
  trc: {
    datasource: 'tempo',
    queries: [
      {
        refId: 'A',
        datasource: { type: 'tempo', uid: 'tempo' },
        queryType: 'traceql',
        query: traceID,
      },
    ],
    range: { from: 'now-1h', to: 'now' },
  },
};
const exploreURL = `${base}/explore?orgId=1&schemaVersion=1&panes=${encodeURIComponent(
  JSON.stringify(panes),
)}`;

const browser = await chromium.launch();
const ctx = await browser.newContext({ viewport: { width: 1600, height: 1000 } });

// Authenticate via the JSON login endpoint — sets the grafana_session cookie in
// the context's cookie jar (the SPA redirects to /login otherwise, and basic
// auth is only sent on a 401 challenge Grafana never issues for browser routes).
const login = await ctx.request.post(`${base}/login`, {
  data: { user: process.env.GF_USER ?? 'admin', password: process.env.GF_PASS ?? 'admin' },
});
if (!login.ok()) throw new Error(`grafana login failed: ${login.status()}`);

const page = await ctx.newPage();

// Deep-link to the trace.
await page.goto(exploreURL, { waitUntil: 'networkidle' });
// Give the trace view time to render the span tree.
await page.waitForTimeout(6000);
// Scroll a downstream service span into view so the multi-service tree (engine
// → worker → ai-service) is visible in one frame, when present.
const scrollTarget = process.env.SCROLL_TO;
if (scrollTarget) {
  try {
    await page
      .getByText(scrollTarget, { exact: false })
      .first()
      .scrollIntoViewIfNeeded({ timeout: 4000 });
    await page.waitForTimeout(1200);
  } catch {
    /* span not in this trace or different layout */
  }
}

await page.screenshot({ path: out, fullPage: false });
console.log('wrote', out);
await browser.close();
