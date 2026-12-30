import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { PillChoice } from "./PillChoice";

it("is a described group of radios with one checked", () => {
  const html = renderToStaticMarkup(<PillChoice label="Appearance" hint="Saved in this browser." value="dark" onChange={() => {}}
    options={[{ value: "light", label: "Light" }, { value: "dark", label: "Dark" }]} />);
  const [, hint] = html.match(/<fieldset class="hb-pill-choice" aria-describedby="([^"]+)">/)!;
  expect(html).toContain(`<legend>Appearance</legend><p id="${hint}">Saved in this browser.</p>`);
  expect(html.match(/checked=""/g)).toHaveLength(1);
  expect(html).toMatch(/checked="" value="dark"/);
});
