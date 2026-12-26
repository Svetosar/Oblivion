import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./e2e",
  timeout: 30_000,
  retries: 0,
  workers: 1,
  use: {
    headless: true,
    viewport: { width: 1366, height: 850 },
    locale: "ru-RU",
    ignoreHTTPSErrors: true,
  },
  reporter: "list",
});
