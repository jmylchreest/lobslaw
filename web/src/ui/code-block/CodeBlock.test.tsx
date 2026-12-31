import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { CodeBlock, oneLine, reveal } from "./CodeBlock";

it("shows characters that would hide or reorder text", () => {
  expect(reveal("pay\u202eeno\u200b now\r\n\tok")).toBe("pay\\u{202e}eno\\u{200b} now\\u{d}\n\tok");
  expect(reveal("Zoë, 東京, مرحبا")).toBe("Zoë, 東京, مرحبا");
});

it("keeps a one-line value on one line", () => {
  expect(oneLine("a.txt\nfile:write b.txt")).toBe("a.txt\\nfile:write b.txt");
});

it("prints its text as text", () => {
  expect(renderToStaticMarkup(<CodeBlock>{"<b>x</b>"}</CodeBlock>)).toBe('<pre class="hb-code-block" dir="ltr">&lt;b&gt;x&lt;/b&gt;</pre>');
});
