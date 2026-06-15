import { expect, test } from "@playwright/test";

/**
 * S11-04 — Settings → Credentials UI. Create (encrypted at rest, value
 * write-only), list (metadata only), delete.
 */

test("credentials: create → list → delete in Settings", async ({ page }) => {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);

  await page.goto("/settings");
  await expect(page.getByText("Credentials", { exact: true })).toBeVisible();

  const name = `e2e-cred-${Date.now()}`;
  await page.getByRole("button", { name: /^add$/i }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.getByLabel("Name").fill(name);
  await page.getByLabel("Value").fill("e2e-secret-value");
  await page.getByRole("button", { name: /^save$/i }).click();

  // It shows in the list (metadata only — the value is never rendered).
  await expect(page.getByText(name)).toBeVisible({ timeout: 10000 });
  await expect(page.getByText("e2e-secret-value")).toHaveCount(0);
  await page.screenshot({ path: "test-results/credentials-settings.png" });

  // Delete it.
  await page.getByRole("button", { name: `Delete ${name}` }).click();
  await expect(page.getByText(name)).toHaveCount(0, { timeout: 10000 });
});
