import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { CatchUp } from "./CatchUp";

it("announces when it last checked beside its button", () => {
  const html = renderToStaticMarkup(<CatchUp said="Checked at 14:53" onCheck={() => {}} />);
  expect(html).toContain('<span role="status">Checked at 14:53</span>');
  expect(html).toContain(">Catch me up</button>");
  expect(html).not.toContain("disabled");
});
