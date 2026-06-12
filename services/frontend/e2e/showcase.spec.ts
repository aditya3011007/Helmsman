import { expect, test } from "@playwright/test";

/**
 * 10+ node live-execution showcase (S10-08) — also the S10-09 demo-GIF subject.
 * Triggers the seeded 11-node "parallel pipeline" workflow (3-way fan-out +
 * 3-way join, paced by delays) and captures the live canvas mid-flight and at
 * completion.
 */

const SHOWCASE_WF = "00000000-0000-0000-0000-0000000000a1";

test("showcase: 11-node parallel pipeline runs live to all-green", async ({ page }) => {
  test.setTimeout(45000);
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);

  // Trigger via the BFF (shares the browser's auth cookie).
  const run = await page.request.post(`/api/workflows/${SHOWCASE_WF}/run`);
  expect(run.ok()).toBeTruthy();
  const { run_id } = await run.json();

  await page.goto(`/runs/${run_id}`);

  // The canvas renders all 11 nodes.
  await expect(page.locator(".react-flow__node")).toHaveCount(11);

  // Mid-flight: the active front animates at least one edge.
  await expect(page.locator(".react-flow__edge.animated").first()).toBeAttached({
    timeout: 15000,
  });
  await page.screenshot({ path: "test-results/showcase-midflight.png" });

  // Completes all-green (run badge + 11 node rows = 12 "Success" badges).
  await expect(page.getByText("Success")).toHaveCount(12, { timeout: 20000 });
  await page.screenshot({ path: "test-results/showcase-complete.png" });
});
