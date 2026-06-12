import { expect, test } from "@playwright/test";

/**
 * S10-06 (history replay) + S10-07 (WS reconnect).
 */

async function login(page: import("@playwright/test").Page) {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);
}

async function createAndRun(
  page: import("@playwright/test").Page,
  name: string,
  delayMs: number,
): Promise<string> {
  const created = await page.request.post("/api/workflows", {
    data: {
      name,
      dag: {
        nodes: [
          { id: "n1", type: "trigger.manual", position: { x: 80, y: 120 }, config: {} },
          { id: "n2", type: "action.delay", position: { x: 340, y: 120 }, config: { delayMs } },
          { id: "n3", type: "action.transform", position: { x: 600, y: 120 }, config: { mapping: { ok: true } } },
        ],
        edges: [
          { source: "n1", target: "n2" },
          { source: "n2", target: "n3" },
        ],
      },
    },
  });
  const { workflow } = await created.json();
  const run = await page.request.post(`/api/workflows/${workflow.id}/run`);
  return (await run.json()).run_id;
}

test("history replay re-animates a finished run", async ({ page }) => {
  await login(page);
  const runId = await createAndRun(page, "E2E Replay", 300);

  // Open the finished run fresh (terminal → no socket, Replay offered).
  await page.goto(`/runs/${runId}`);
  await expect(page.getByText("Success")).toHaveCount(4, { timeout: 15000 });

  const replay = page.getByRole("button", { name: /^replay$/i });
  await expect(replay).toBeVisible();
  await replay.click();

  // Replay is running (presentation-only; it re-animates the canvas nodes).
  await expect(page.getByRole("button", { name: /replaying/i })).toBeVisible({
    timeout: 5000,
  });
  await page.screenshot({ path: "test-results/run-replay.png" });
});

test("ws reconnects after a network drop and reconciles", async ({ page, context }) => {
  test.setTimeout(60000);
  await login(page);
  // A long-running workflow so it stays in flight across the drop + recovery
  // (the gateway's 5s ping settings detect the drop in ~10s).
  const runId = await createAndRun(page, "E2E Reconnect", 25000);
  await page.goto(`/runs/${runId}`);

  // Live connection established.
  await expect(page.getByText("Live")).toBeVisible({ timeout: 10000 });

  // Drop the network → the indicator leaves the connected state.
  await context.setOffline(true);
  await expect(page.getByText(/Reconnecting|Disconnected/)).toBeVisible({
    timeout: 15000,
  });
  await page.screenshot({ path: "test-results/run-reconnecting.png" });

  // Restore → it reconnects (fresh ticket via the function-auth) + re-snapshots.
  await context.setOffline(false);
  await expect(page.getByText("Live")).toBeVisible({ timeout: 15000 });
});
