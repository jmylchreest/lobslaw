import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Notice } from "./Notice";

it("announces the message beside its action", () => {
  expect(renderToStaticMarkup(<Notice action="Retry">Could not load.</Notice>)).toBe('<div class="hb-notice-row" role="alert"><p>Could not load.</p>Retry</div>');
});
