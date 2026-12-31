import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Blank, Sentence } from "./Sentence";

it("names each blank", () => {
  const html = renderToStaticMarkup(<Sentence>Every <Blank label="Minutes" chars={3}>{props => <input {...props} />}</Blank></Sentence>);
  const id = html.match(/for="([^"]+)"/)![1];
  expect(html).toContain(`<input id="${id}" size="3"/>`);
  expect(html).toContain(">Minutes</label>");
});
