import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { FileItem } from "../../hearth/presentation";
import { FileCard } from "./FileCard";

const file: FileItem = { key: "a", to: "/artifacts/a", title: "Brief", bot: "pip", date: "2026-12-30T10:00:00Z", format: "PDF", version: 2, approved: true, archived: false, unread: [] };
const card = (item: FileItem) => renderToStaticMarkup(<MemoryRouter><FileCard file={item} hob="Pip" onOpen={() => {}} /></MemoryRouter>);

it("links the file and says its version, approval and hob", () => {
  const html = card(file);
  expect(html).toContain('href="/artifacts/a"');
  for (const words of ["Brief", "version 2", "Approved", "from Pip"]) expect(html).toContain(words);
  expect(html).not.toContain("unread");
});

it("says unread in words, not only with the dot", () => {
  const delivery = { id: "d", title: "Brief", text: "", kind: "result", bot: "pip", team: "t", date: file.date, read: false, archived: false };
  expect(card({ ...file, unread: [delivery] })).toContain('<span class="sr-only">, unread</span>');
});
