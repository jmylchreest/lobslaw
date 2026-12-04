import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { GitHubPanel } from "./GitHubPanel";

it("renders a static disabled GitHub panel in the sample workshop", () => {
  const html = renderToStaticMarkup(createElement(GitHubPanel, { demo: true }));
  expect(html).toContain('aria-label="GitHub connection"');
  expect(html).toContain("Not connected");
  expect(html).toMatch(/<button[^>]*disabled[^>]*>Connect GitHub<\/button>/);
  expect(html).not.toContain("href=");
});
