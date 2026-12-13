import { defineConfig, devices } from "@playwright/test";

export default defineConfig({
  testDir: "./tests",
  timeout: 60_000,
  workers: 1,
  outputDir: process.env.AGENTTETHER_UI_OUTPUT_DIR ?? "test-results",
  reporter: [["list"], ["json", { outputFile: `${process.env.AGENTTETHER_UI_OUTPUT_DIR ?? "test-results"}/results.json` }]],
  use: {
    ...devices["Desktop Chrome"],
    locale: "zh-CN",
    viewport: { width: 1240, height: 820 },
    baseURL: process.env.AGENTTETHER_UI_ORIGIN,
    ignoreHTTPSErrors: true, // test-only transient TLS endpoint
    launchOptions: { args: process.env.AGENTTETHER_UI_TLS_SPKI ? [`--ignore-certificate-errors-spki-list=${process.env.AGENTTETHER_UI_TLS_SPKI}`] : [] },
    trace: "retain-on-failure",
  },
});
