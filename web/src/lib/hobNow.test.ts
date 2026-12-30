import { expect, it } from "vitest";
import type { Bot } from "../api";
import { byStatus, hobNow, hobsTitle } from "./hobNow";

const bot = (id: string, enabled = true) => ({ id, display_name: id, enabled }) as Bot;
const desk = (jobs: unknown[] = []) => ({ state: { jobs, prefs: {} }, approvals: [], inbox: { entries: [], otherApprovals: [], waiting: [] }, work: [], threads: [], taskRecords: [] }) as unknown as Parameters<typeof hobNow>[1];

it("puts whoever needs you first, then the busy, then the resting", () => {
  const state = desk([{ id: "a", bot: "asks", state: "waiting" }, { id: "b", bot: "busy", state: "working" }]);
  const people = ["free", "off", "busy", "asks"].map(id => hobNow(bot(id, id !== "off"), state, {})).sort(byStatus);
  expect(people.map(p => p.name)).toEqual(["asks", "busy", "free", "off"]);
});

it("counts the hobs in words", () => {
  expect([0, 1, 3, 10, 11].map(hobsTitle)).toEqual(["No hobs live here yet", "One hob lives here", "Three hobs live here", "Ten hobs live here", "11 hobs live here"]);
});
