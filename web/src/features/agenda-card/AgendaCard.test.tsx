import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { DailyAgenda } from "../../hearth/model";
import { CALENDAR_GUIDE } from "../../lib/today";
import { AgendaCard, type AgendaCardProps } from "./AgendaCard";

const empty: DailyAgenda = { events: [], complete: true, timezone: "UTC" };
const card = (props: Partial<AgendaCardProps> = {}) => renderToStaticMarkup(<MemoryRouter><AgendaCard title="Later today" rows={[]} agenda={empty} onRetry={() => {}} {...props} /></MemoryRouter>);

it("offers the guide when no calendar is connected", () => {
  const html = card({ agenda: { ...empty, reason: "not_configured" } });
  expect(html).toContain(`href="${CALENDAR_GUIDE}"`);
  expect(html).toContain("How to connect");
});

it("offers another try when it cannot load, and says while it is loading", () => {
  expect(card({ agenda: undefined, failed: true })).toContain(">Try again</button>");
  expect(card({ agenda: undefined, loading: true })).toContain("Loading the calendar…");
});

it("warns when only some of the calendar loaded", () => {
  expect(card({ agenda: { ...empty, complete: false, warning: "One calendar failed." } })).toContain("One calendar failed.");
});

it("links runs to Schedules and events to where they came from", () => {
  const html = card({ noSchedules: false, rows: [{ key: "r", at: "x", time: "17:00", label: "GitHub summary", to: "/schedules" }, { key: "e", at: "y", time: "18:15", label: "Dentist", href: "https://example.com/e" }] });
  expect(html).toMatch(/href="\/schedules"[^>]*>GitHub summary<\/a>/);
  expect(html).toMatch(/href="https:\/\/example\.com\/e" target="_blank"/);
  expect(card({ noSchedules: true })).toMatch(/href="\/schedules\/new"[^>]*>New schedule<\/a>/);
});
