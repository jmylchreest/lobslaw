import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Notice } from "./Notice";

it("announces the message beside its action", () => {
  expect(renderToStaticMarkup(<Notice action="Retry">Could not load.</Notice>)).toBe('<div class="hb-notice-row" role="alert"><p>Could not load.</p>Retry</div>');
});

it("does not announce a standing notice", () => {
  expect(renderToStaticMarkup(<Notice standing title="Paused." action="Start">Still on time.</Notice>))
    .toBe('<div class="hb-notice-row"><p><strong>Paused.</strong> Still on time.</p>Start</div>');
});
