import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { Bot } from "../../api";
import type { ActivityRow } from "../../hearth/presentation";
import { ActivityCard } from "./ActivityCard";

const bots = [{ id: "fern", display_name: "Fern" }] as Bot[];
const card = (rows: ActivityRow[]) => renderToStaticMarkup(<MemoryRouter><ActivityCard rows={rows} bots={bots} /></MemoryRouter>);
const row = (at: number, fields: Partial<ActivityRow> = {}) => ({ id: "a", at, bot: "fern", kind: "Delivered", text: "delivered", ...fields }) as ActivityRow;

it("says when there is nothing to show", () => {
  expect(card([])).toContain(">Activity</h2>");
  expect(card([])).toContain("Nothing has happened yet today.");
});

it("calls itself Today only when every row is from today", () => {
  expect(card([row(Date.now())])).toContain(">Today</h2>");
  expect(card([row(Date.parse("2026-01-01"))])).toContain(">Activity</h2>");
});

it("names the hob, links the work and tags a delivery", () => {
  const html = card([row(Date.now(), { link: { to: "/inbox/r", label: "What people ask" } })]);
  expect(html).toMatch(/<strong>Fern<\/strong>.*delivered.*<a href="\/inbox\/r"[^>]*>What people ask<\/a>/);
  expect(html).toContain('<span class="hb-activity-tag">Delivered</span>');
});
