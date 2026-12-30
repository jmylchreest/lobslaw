import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { EmptyNote } from "./EmptyNote";

it("says what is missing in a paragraph", () => {
  expect(renderToStaticMarkup(<EmptyNote>Nothing yet.</EmptyNote>)).toContain(">Nothing yet.</p>");
});
