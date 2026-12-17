import { defineConfig } from "@playwright/test";
export default defineConfig({testDir:"tests",testMatch:"*.browser.ts",workers:1,timeout:30_000,use:{baseURL:"http://127.0.0.1:5292",headless:true,
// PLAYWRIGHT_CHANNEL=chrome runs the suite in an installed Chrome instead of Playwright's download.
...(process.env.PLAYWRIGHT_CHANNEL?{channel:process.env.PLAYWRIGHT_CHANNEL}:{})},webServer:{command:"bun tests/host-server.ts",url:"http://127.0.0.1:5292/health",reuseExistingServer:false},outputDir:".test-results"});
