import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { CodeBlock } from "./CodeBlock";

it("prints its text as text", () => {
  expect(renderToStaticMarkup(<CodeBlock>{"<b>x</b>"}</CodeBlock>)).toBe('<pre class="hb-code-block" dir="ltr">&lt;b&gt;x&lt;/b&gt;</pre>');
});
