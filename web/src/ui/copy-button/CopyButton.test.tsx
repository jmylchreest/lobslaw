import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { CopyButton } from "./CopyButton";

it("names what it copies", () => {
  const html = renderToStaticMarkup(<CopyButton text="port = 1" label="Copy TOML for port" name="port" />);
  expect(html).toContain('aria-label="Copy TOML for port"');
  expect(html).toContain(">Copy</button>");
});
