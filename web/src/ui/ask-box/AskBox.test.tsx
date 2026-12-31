import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { AskBox } from "./AskBox";

it("names the box and its button", () => {
  const html = renderToStaticMarkup(<AskBox label="Message Bracken" placeholder="Ask for anything" send="Open in chat" onSend={() => {}} />);
  expect(html).toContain('aria-label="Message Bracken"');
  expect(html).toContain('<button type="submit" aria-label="Open in chat"');
});
