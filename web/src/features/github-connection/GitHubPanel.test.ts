import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { GitHubPanel } from "./GitHubPanel";

it("shows availability text without a connection button in the sample workshop", () => {
  const html = renderToStaticMarkup(createElement(GitHubPanel, { demo: true }));
  expect(html).toContain('aria-label="GitHub connection"');
  expect(html).toContain("Not connected");
  expect(html).toContain("Available in a live workshop");
  expect(html).not.toContain("<button");
  expect(html).not.toContain("href=");
});
