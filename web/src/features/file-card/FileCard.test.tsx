import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { fileTime, type FileItem } from "../../lib/presentation";
import { Icon } from "../../ui/icon";
import { FileCard } from "./FileCard";

const file: FileItem = { key: "a", to: "/artifacts/a", title: "Brief", bot: "pip", date: "2026-12-30T10:00:00Z", format: "PDF", version: 2, approved: true, archived: false, unread: [] };
const card = (item: FileItem, singleHob = false) => renderToStaticMarkup(<MemoryRouter><FileCard file={item} hob="Pip" singleHob={singleHob} /></MemoryRouter>);

it.each(["Note", "PDF", "CSV", "Markdown", "PDF · Markdown"])("shows a kind icon for %s with one hob and a portrait with several", format => {
  const single = card({ ...file, format }, true);
  expect(single).toContain('class="hb-file-card-icon"');
  expect(single).toContain(renderToStaticMarkup(<Icon name={format === "Note" ? "note" : "document"} size={20} />));
  expect(single).not.toContain('class="hb-portrait');
  const multiple = card({ ...file, format });
  expect(multiple).toContain('class="hb-portrait');
  expect(multiple).not.toContain('class="hb-file-card-icon"');
});

it("joins format and the app's date label with a middle dot, keeping versions separate", () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-12-30T12:00:00Z"));
  try {
    for (const date of [file.date, "2026-12-29T10:00:00Z"]) {
      const html = card({ ...file, date });
      expect(html).toContain(`<span class="hb-file-card-kind">PDF · </span><time dateTime="${date}">${fileTime(date)}</time>`);
      expect(html).toContain('<span class="hb-file-card-version">version 2</span>');
    }
  } finally { vi.useRealTimers(); }
});

it("links the file and says its version, approval and hob", () => {
  const html = card(file);
  expect(html).toContain('href="/artifacts/a"');
  for (const words of ["Brief", "version 2", "Kept", "from Pip"]) expect(html).toContain(words);
  expect(html).not.toContain("unread");
});

it("says unread in words, not only with the dot", () => {
  const delivery = { id: "d", title: "Brief", text: "", kind: "result", bot: "pip", team: "t", date: file.date, read: false, archived: false };
  expect(card({ ...file, unread: [delivery] })).toContain('<span class="sr-only">, unread</span>');
});
