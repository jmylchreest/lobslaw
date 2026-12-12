import type { Preview } from "@storybook/react-vite";
import { Orchard } from "../orchard/components";
import { enhanceRecipes } from "../orchard/recipes.js";
import { useEffect } from "react";
const preview: Preview = {
  globalTypes: {
    appearance: {
      toolbar: { icon: "moon", items: ["light", "dark"], dynamicTitle: true },
    },
  },
  initialGlobals: { appearance: "light" },
  parameters: { layout: "fullscreen", backgrounds: { disable: true } },
  decorators: [
    (Story, context) => {
      const mode = context.globals.appearance;
      useEffect(() => {
        document.documentElement.dataset.theme = mode;
        document.documentElement.classList.add("js");
        enhanceRecipes(document);
      });
      return (
        <Orchard>
          <div className="wrap" style={{ paddingBlock: "2rem" }}>
            <Story />
          </div>
        </Orchard>
      );
    },
  ],
};
export default preview;
