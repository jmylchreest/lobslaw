import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "tests",
  webServer: [
    {
      command: "npm run preview",
      url: "http://127.0.0.1:18742/",
      reuseExistingServer: !process.env.CI,
    },
    {
      command: "npm run storybook",
      url: "http://127.0.0.1:6006/",
      reuseExistingServer: !process.env.CI,
    },
  ],
});
