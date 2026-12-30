import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Menu } from "./Menu";

it("starts closed, with a named button", () => {
  const html = renderToStaticMarkup(<Menu label="More" icon="more" iconOnly items={[{ label: "Archive", onSelect: () => {} }]} />);
  expect(html).toContain('aria-expanded="false"');
  expect(html).toContain('<span class="sr-only">More</span>');
  expect(html).not.toContain("Archive");
});
