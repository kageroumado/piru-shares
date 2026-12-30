// Browser tests for the share page. Each worker starts its own copy of server.mjs, which
// serves web/static with the binary's response headers. Run: npx playwright test
import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./e2e",
  testMatch: "**/*.spec.mjs",
  outputDir: "./shots/test-results",
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  reporter: "list",
  use: { locale: "en-US", timezoneId: "UTC", colorScheme: "dark" },
  projects: [
    { name: "chromium", use: { browserName: "chromium" } },
    { name: "webkit", use: { browserName: "webkit" } },
  ],
});
