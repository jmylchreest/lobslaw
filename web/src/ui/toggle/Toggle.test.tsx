import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Toggle } from "./Toggle";

it("is a named switch that says whether it is on", () => {
  const html = renderToStaticMarkup(<Toggle label="Quiet hours" hint="Hold alerts" checked={false} onChange={() => {}} />);
  expect(html).toMatch(/<button aria-labelledby="[^"]+" aria-describedby="[^"]+" class="switch" type="button" role="switch" aria-checked="false">/);
});
