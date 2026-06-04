import { expect, test } from "@playwright/test";

/**
 * Visual-editor smoke (S09B). Logs in, creates a workflow via the BFF, opens the
 * canvas, and verifies the registry-driven palette + the seeded node render, the
 * config panel opens on select, Save persists, and a reload re-renders the graph.
 */

async function login(page: import("@playwright/test").Page) {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);
}

test("editor: palette + canvas render, select, save, reload persists", async ({
  page,
}) => {
  await login(page);

  // Create a fresh workflow via the BFF (shares the browser's auth cookie).
  const created = await page.request.post("/api/workflows", {
    data: {
      name: "E2E Editor Flow",
      dag: {
        nodes: [
          { id: "n_start", type: "trigger.manual", position: { x: 80, y: 80 }, config: {} },
          {
            id: "n_http",
            type: "action.http",
            position: { x: 360, y: 80 },
            config: { method: "GET", url: "https://example.com", headers: {}, timeoutMs: 15000 },
          },
        ],
        edges: [{ source: "n_start", target: "n_http" }],
      },
    },
  });
  expect(created.ok()).toBeTruthy();
  const { workflow } = await created.json();

  await page.goto(`/workflows/${workflow.id}/edit`);

  // Registry-driven palette is present.
  await expect(page.getByText("Drag a node onto the canvas")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Triggers" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "AI" })).toBeVisible();

  // The two saved nodes render on the canvas.
  const nodes = page.locator(".react-flow__node");
  await expect(nodes).toHaveCount(2);

  // A real screenshot for visual verification.
  await page.screenshot({ path: "test-results/editor.png" });

  // Selecting a node opens the config side-panel.
  await nodes.first().click();
  await expect(page.getByRole("button", { name: /delete node/i })).toBeVisible();

  // Save.
  await page.getByRole("button", { name: /^save$/i }).click();
  await expect(page.getByText("Workflow saved")).toBeVisible();

  // Reload → the graph re-renders identically (2 nodes).
  await page.reload();
  await expect(page.locator(".react-flow__node")).toHaveCount(2);
});
