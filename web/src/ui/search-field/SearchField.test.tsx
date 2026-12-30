import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { SearchField } from "./SearchField";

it("names the search box for screen readers", () => {
  const html = renderToStaticMarkup(<SearchField label="Search files" placeholder="Search" value="tea" onChange={() => {}} />);
  expect(html).toContain('type="search" aria-label="Search files"');
  expect(html).toContain('value="tea"');
});
