import { expect, test } from "@playwright/test";

/**
 * Live-run smoke (S10-02). Logs in, creates a small all-green workflow
 * (manual → delay → transform), clicks Run in the editor, and verifies the
 * run page streams live status to a terminal success over the WebSocket.
 * Captures screenshots for visual verification (mid-flight + completion).
 */

async function login(page: import("@playwright/test").Page) {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);
}

test("live run: click Run → canvas streams to all-green", async ({ page }) => {
  await login(page);

  // A workflow that succeeds end-to-end, paced by a delay so the live
  // transition is observable.
  const created = await page.request.post("/api/workflows", {
    data: {
      name: "E2E Live Run",
      dag: {
        nodes: [
          { id: "n1", type: "trigger.manual", position: { x: 80, y: 120 }, config: {} },
          { id: "n2", type: "action.delay", position: { x: 340, y: 120 }, config: { delayMs: 1500 } },
          {
            id: "n3",
            type: "action.transform",
            position: { x: 600, y: 120 },
            config: { mapping: { ok: true, note: "transformed" } },
          },
        ],
        edges: [
          { source: "n1", target: "n2" },
          { source: "n2", target: "n3" },
        ],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const { workflow } = await created.json();

  await page.goto(`/workflows/${workflow.id}/edit`);
  await expect(page.locator(".react-flow__node")).toHaveCount(3);

  // Click Run → navigates to the live run view.
  await page.getByRole("button", { name: /^run$/i }).click();
  await expect(page).toHaveURL(/\/runs\/[0-9a-f-]+/);

  // The live connection indicator appears (WS connected).
  await expect(page.getByText(/Live|Connecting/)).toBeVisible();

  // The read-only run canvas renders the graph (3 nodes) — S10-03.
  await expect(page.locator(".react-flow__node")).toHaveCount(3);

  // S10-04: while a node has succeeded but its downstream is still running,
  // the connecting edge animates (active front). The delay node keeps this
  // window open long enough to observe + screenshot.
  // toBeAttached (not toBeVisible): the edge is an SVG <g>, whose visibility
  // heuristic is unreliable; presence in the DOM is the real signal.
  await expect(page.locator(".react-flow__edge.animated").first()).toBeAttached({
    timeout: 10000,
  });

  // Mid-flight screenshot (animated active-front edge + mixed node states).
  await page.screenshot({ path: "test-results/live-run-midflight.png" });

  // The run streams to terminal success: the run-level badge + all 3 node
  // rows show "Success" (4 badges total).
  await expect(page.getByText("Success")).toHaveCount(4, { timeout: 15000 });

  // Completion screenshot (all green).
  await page.screenshot({ path: "test-results/live-run-complete.png" });

  // S10-05: click the transform node's list row → drawer opens with real I/O.
  await page.getByRole("button", { name: /n3/ }).click();
  const drawer = page.getByRole("dialog", { name: /Node n3/ });
  await expect(drawer).toBeVisible();
  await expect(drawer.getByText("Input")).toBeVisible();
  await expect(drawer.getByText("Output")).toBeVisible();
  // The transform's static mapping shows up in the input/output JSON once the
  // query backfills the per-node I/O (lean live events don't carry it).
  await expect(drawer.getByText(/transformed/).first()).toBeVisible({ timeout: 10000 });
  await page.screenshot({ path: "test-results/live-run-drawer.png" });
});
