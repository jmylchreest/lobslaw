import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Check } from "./Check";

it("puts the box and its words in one label", () => {
  const html = renderToStaticMarkup(<Check checked required onChange={() => {}}>Run it once</Check>);
  expect(html).toContain('<label class="hb-tick"><input type="checkbox" required="" checked=""/><span>Run it once</span></label>');
});
