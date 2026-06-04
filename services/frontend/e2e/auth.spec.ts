import { expect, test } from "@playwright/test";

/**
 * Auth flow E2E (S09A-02/03/04). Runs against the live stack. Registers a fresh
 * user each run (unique email), proving the httpOnly-cookie BFF + middleware
 * guard + app shell end to end. The token must never reach client JS.
 */

const password = "playwright-dev-only-pw";

function uniqueEmail(): string {
  return `pw-${Date.now()}-${Math.floor(Math.random() * 1e6)}@helmsman.local`;
}

test("register → dashboard → reload stays authed → logout → login", async ({
  page,
}) => {
  const email = uniqueEmail();

  // Register.
  await page.goto("/register");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: /create account/i }).click();

  // Lands on the app shell, authenticated.
  await expect(page).toHaveURL(/\/workflows/);
  await expect(page.getByText(email)).toBeVisible();

  // The JWT is in an httpOnly cookie — NOT readable from client JS.
  const tokenInStorage = await page.evaluate(() =>
    JSON.stringify({
      ls: { ...window.localStorage },
      ss: { ...window.sessionStorage },
    }),
  );
  expect(tokenInStorage).not.toContain("eyJ"); // no JWT (base64url header) anywhere

  // Reload keeps the session.
  await page.reload();
  await expect(page).toHaveURL(/\/workflows/);
  await expect(page.getByText(email)).toBeVisible();

  // Nav works.
  await page.getByRole("link", { name: "Settings" }).click();
  await expect(page).toHaveURL(/\/settings/);
  await expect(page.getByRole("heading", { name: "Settings" })).toBeVisible();

  // Logout → login.
  await page.getByRole("button", { name: /sign out/i }).click();
  await expect(page).toHaveURL(/\/login/);

  // Guarded route now redirects to login.
  await page.goto("/workflows");
  await expect(page).toHaveURL(/\/login/);
});

test("login with the seeded demo user", async ({ page }) => {
  await page.goto("/login");
  await page.getByLabel("Email").fill("demo@helmsman.local");
  await page.getByLabel("Password").fill("helmsman-demo-dev-only");
  await page.getByRole("button", { name: /log in/i }).click();
  await expect(page).toHaveURL(/\/workflows/);
  await expect(page.getByText("demo@helmsman.local")).toBeVisible();
});
