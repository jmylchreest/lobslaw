import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { HobNotes } from "./HobNotes";

it("fills the labelled box with the saved note and offers to save", () => {
  const html = renderToStaticMarkup(<HobNotes name="Fern" draftKey="note:alice/fern" saved="We buy in pounds." onSave={() => {}} />);
  expect(html).toContain("What Fern should always know");
  expect(html).toMatch(/<label for="([^"]+)">Standing notes<\/label><textarea id="\1" rows="4" maxLength="4000">We buy in pounds\.<\/textarea>/);
  expect(html).toContain(">Save notes</button>");
});
