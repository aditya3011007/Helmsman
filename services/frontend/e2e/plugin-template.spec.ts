import { expect, test } from "@playwright/test";

/**
 * S11-02 — the `action.template` plugin proof. The node was added by touching
 * only the shared-types registry + a Go executor (+ the dag allow-list); the
 * palette, validator, and run drawer pick it up with no per-type UI code. This
 * spec confirms it shows in the palette and renders real output at run time.
 */

async function login(page: import("@playwright/test").Page) {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);
}

test("action.template appears in the palette and renders at run time", async ({ page }) => {
  test.setTimeout(45000);
  await login(page);

  const created = await page.request.post("/api/workflows", {
    data: {
      name: "E2E Template Plugin",
      dag: {
        nodes: [
          { id: "n1", type: "trigger.manual", position: { x: 80, y: 120 }, config: {} },
          {
            id: "n2",
            type: "action.template",
            position: { x: 360, y: 120 },
            config: { template: "src={{n1.payload.source}}" },
          },
        ],
        edges: [{ source: "n1", target: "n2" }],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const { workflow } = await created.json();

  // Palette (registry-driven) shows the new node with no per-type UI code
  // (it also renders on the canvas — both pick it up from the registry).
  await page.goto(`/workflows/${workflow.id}/edit`);
  await expect(page.getByText("Template", { exact: true }).first()).toBeVisible();
  await page.screenshot({ path: "test-results/plugin-template-palette.png" });

  // Run it; the drawer shows the rendered output.
  const run = await page.request.post(`/api/workflows/${workflow.id}/run`);
  const { run_id } = await run.json();
  await page.goto(`/runs/${run_id}`);
  await expect(page.getByText("Success")).toHaveCount(3, { timeout: 20000 });

  await page.getByRole("button", { name: /n2/ }).click();
  const drawer = page.getByRole("dialog", { name: /Node n2/ });
  await expect(drawer).toBeVisible();
  await expect(drawer.getByText(/rendered/).first()).toBeVisible({ timeout: 10000 });
  await expect(drawer.getByText(/src=manual/).first()).toBeVisible({ timeout: 10000 });
  await page.screenshot({ path: "test-results/plugin-template-drawer.png" });
});
