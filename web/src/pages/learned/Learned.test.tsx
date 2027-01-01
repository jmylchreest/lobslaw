import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import type { LearnedReview } from "../../api";
import { kept } from "../../lib/kept";
import { noAnswers } from "../../lib/learnedAnswers";
import { Learned } from "./Learned";

const fixture = vi.hoisted(() => ({ review: {} as LearnedReview }));
vi.mock("../../frame/DeskProvider", () => ({ useDesk: () => ({
  bots: [{ id: "chief", display_name: "Bracken" }], user: "user:8805536611", userName: "Stephen", keptLearned: kept(noAnswers), setMessage: vi.fn(),
}) }));
vi.mock("../../components/ui", async original => ({
  ...await original<typeof import("../../components/ui")>(),
  useLoad: () => ({ data: { ...fixture.review, rows: [fixture.review], since: 0 }, loading: false, reload: vi.fn() }),
}));

it.each(["bot:chief", "user:8805536611", "user:unknown"])("N3 describes proposal schedules and names author %s", author => {
  fixture.review = {
    id: "recurring-reminders", name: "Recurring reminders", revision: "1", digest: "digest", author, origin: "review",
    description: "A reminder at CRON_TZ=UTC 0 9 * * 1", body: "Use `CRON_TZ=Europe/London 0 9 * * 1` for the bins.\nKeep this instruction.",
    files: { "reminder.txt": "0 9 * * *" },
    pending: { body: "0 10 * * 1", description: "*/5 * * * *", rationale: "Run at 0 11 * * *" },
  };
  const html = renderToStaticMarkup(<MemoryRouter><Learned /></MemoryRouter>);
  for (const words of ["Mondays at 09:00 (UTC)", "Mondays at 09:00 (Europe/London)", "Daily at 09:00", "Mondays at 10:00", "Every 5 minutes", "Daily at 11:00", "Keep this instruction."]) expect(html).toContain(words);
  expect(html).toContain(`<dt>Belongs to</dt><dd>${author === "bot:chief" ? "Bracken" : author === "user:8805536611" ? "Stephen" : "Unknown"}</dd>`);
  expect(html).not.toMatch(/CRON_TZ=|0 9 \*|user:|bot:chief|8805536611/);
});

it.each(["bot:chief", "user:8805536611", "user:unknown", ""])("names proposal author %s independently of its text", author => {
  fixture.review = { id: "idea", name: "Idea", revision: "1", digest: "digest", author, body: "Keep this." };
  const html = renderToStaticMarkup(<MemoryRouter><Learned /></MemoryRouter>);
  const name = author === "bot:chief" ? "Bracken" : author === "user:8805536611" ? "Stephen" : author ? "Unknown" : "not recorded";
  expect(html).toContain(`<dt>Belongs to</dt><dd>${name}</dd>`);
  expect(html).not.toMatch(/user:|bot:chief|8805536611/);
});

it("describes custom schedules without falling back to raw cron", () => {
  fixture.review = { id: "idea", name: "Idea", revision: "1", digest: "digest", body: "0  9  1  *  *", description: "0 9 * * MON" };
  const html = renderToStaticMarkup(<MemoryRouter><Learned /></MemoryRouter>);
  expect(html).toContain("Custom schedule");
  expect(html).toContain("Mondays at 09:00");
  expect(html).not.toMatch(/0  +9|0 9 \*/);
});
