import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { LinkList } from "./LinkList";

it("lists each link", () => {
  const html = renderToStaticMarkup(<MemoryRouter><LinkList items={[{ key: "a", label: "All unread", to: "/artifacts?show=unread" }]} /></MemoryRouter>);
  expect(html).toMatch(/href="\/artifacts\?show=unread"[^>]*>All unread<\/a><\/li>/);
});
