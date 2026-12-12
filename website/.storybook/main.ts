import type { StorybookConfig } from "@storybook/react-vite";
const config: StorybookConfig = {
  framework: "@storybook/react-vite",
  stories: ["../orchard/**/*.stories.tsx"],
  staticDirs: ["../.generated/assets"],
  addons: ["@storybook/addon-docs"],
};
export default config;
