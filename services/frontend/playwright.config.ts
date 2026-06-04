import { defineConfig, devices } from "@playwright/test";

/**
 * Playwright E2E runs against an already-running Helmsman stack (the compose
 * frontend on :3000 by default; override with PLAYWRIGHT_BASE_URL). We do NOT
 * start a webServer here because the flows need the full stack (gateway +
 * postgres), which compose owns.
 */
export default defineConfig({
  testDir: "./e2e",
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  workers: 1,
  reporter: process.env.CI ? "github" : "list",
  use: {
    baseURL: process.env.PLAYWRIGHT_BASE_URL ?? "http://localhost:3000",
    trace: "on-first-retry",
  },
  projects: [
    { name: "chromium", use: { ...devices["Desktop Chrome"] } },
  ],
});
