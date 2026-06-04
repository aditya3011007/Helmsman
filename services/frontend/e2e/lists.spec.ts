import { expect, test } from "@playwright/test";

/** Workflows + Runs list smoke (S09C). Captures screenshots for verification. */

test("workflows + runs lists render", async ({ page }) => {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);

  // Workflows list: New-workflow CTA + at least the seeded demo workflow.
  await expect(page.getByRole("button", { name: /new workflow/i })).toBeVisible();
  await expect(page.locator("a[href^='/workflows/']").first()).toBeVisible();
  await page.screenshot({ path: "test-results/workflows-list.png" });

  // Runs list: header + at least one run row with a status badge.
  await page.getByRole("link", { name: "Runs" }).click();
  await expect(page).toHaveURL(/\/runs/);
  await expect(page.getByRole("heading", { name: "Runs" })).toBeVisible();
  const firstRun = page.locator("a[href^='/runs/']").first();
  await expect(firstRun).toBeVisible();
  await page.screenshot({ path: "test-results/runs-list.png" });

  // Run detail opens.
  await firstRun.click();
  await expect(page).toHaveURL(/\/runs\/[0-9a-f-]+/);
  await expect(page.getByRole("link", { name: /back to runs/i })).toBeVisible();
});
