import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Callout } from "./Callout";

it("gives the fact, the line about it and the action", () => {
  expect(renderToStaticMarkup(<Callout title="Quiet" action="Change">Alerts wait.</Callout>))
    .toBe('<div class="hb-callout"><p><strong>Quiet</strong><span>Alerts wait.</span></p>Change</div>');
});
