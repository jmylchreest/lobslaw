import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { SelectPill } from "./SelectPill";

it("is a real, named select with the value chosen", () => {
  const html = renderToStaticMarkup(<SelectPill label="Sort files" value="b" onChange={() => {}}
    options={[{ value: "a", label: "First" }, { value: "b", label: "Second" }]} />);
  expect(html).toContain('<select aria-label="Sort files">');
  expect(html).toContain('<option value="b" selected="">Second</option>');
});
