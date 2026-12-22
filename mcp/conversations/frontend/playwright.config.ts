import { defineConfig } from "@playwright/test";
const port=process.env.HOST_PORT||"5292";
export default defineConfig({testDir:"tests",testMatch:"*.browser.ts",workers:1,timeout:30_000,use:{baseURL:`http://127.0.0.1:${port}`,headless:true,
// PLAYWRIGHT_CHANNEL=chrome runs the suite in an installed Chrome instead of Playwright's download.
...(process.env.PLAYWRIGHT_CHANNEL?{channel:process.env.PLAYWRIGHT_CHANNEL}:{})},webServer:{command:"bun tests/host-server.ts",url:`http://127.0.0.1:${port}/health`,reuseExistingServer:false},outputDir:port==="5292"?".test-results":`.test-results/${port}`});
