import { expect, it } from "vitest";
import { groupDeliveries } from "./presentation";
import { recentInbox } from "./DailyBrief";
import type { Delivery, Snapshot } from "./model";

const delivery = (id: string, date: string, changes: Partial<Delivery> = {}): Delivery => ({
  id, date, title: "Workshop brief", bot: "pip", team: "ours", kind: "result", text: id, read: false, archived: false, ...changes,
});

it("groups repeated deliveries by title and hob, keeps the latest and retains earlier versions", () => {
  const older = delivery("older", "2026-12-05T10:00:00Z");
  const latest = delivery("latest", "2026-12-06T10:00:00Z");
  const middle = delivery("middle", "2026-12-06T09:00:00Z");
  const input = Object.freeze([older, latest, middle]);
  expect(groupDeliveries(input)).toEqual([{ latest, versions: [latest, middle, older], label: "Workshop brief · 3 versions" }]);
  expect(input).toEqual([older, latest, middle]);
});

it("keeps different hobs, workshops and titles separate and orders groups by newest delivery", () => {
  const first = delivery("first", "2026-12-06T12:00:00Z", { bot: "fern" });
  const second = delivery("second", "2026-12-06T11:00:00Z", { team: "theirs" });
  const third = delivery("third", "2026-12-06T10:00:00Z", { title: "Source notes" });
  const fourth = delivery("fourth", "2026-12-06T09:00:00Z");
  expect(groupDeliveries([fourth, second, third, first]).map(group => [group.latest.id, group.label, group.versions.length]))
    .toEqual([["first", "Workshop brief", 1], ["second", "Workshop brief", 1], ["third", "Source notes", 1], ["fourth", "Workshop brief", 1]]);
  expect(groupDeliveries([])).toEqual([]);
});

it("uses the same groups in the brief, with older versions retained and archived and foreign deliveries excluded", () => {
  const now = Date.parse("2026-12-06T12:00:00Z");
  const latest = delivery("latest", "2026-12-06T10:00:00Z");
  const older = delivery("older", "2026-12-04T10:00:00Z");
  const state = { jobs: [], deliveries: [
    older, latest,
    delivery("archive", "2026-12-06T11:00:00Z", { archived: true }),
    delivery("foreign", "2026-12-06T11:00:00Z", { team: "theirs" }),
    delivery("future", "2026-12-07T11:00:00Z", { title: "Tomorrow" }),
    delivery("past", "2026-12-04T11:00:00Z", { title: "Last week" }),
  ] } as unknown as Snapshot;
  expect(recentInbox(state, "ours", now).deliveries)
    .toEqual([{ latest, versions: [latest, older], label: "Workshop brief · 2 versions" }]);
});
