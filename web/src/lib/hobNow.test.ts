import { expect, it } from "vitest";
import type { Bot } from "../api";
import { byStatus, hobNow, hobsTitle } from "./hobNow";

const bot = (id: string, enabled = true) => ({ id, display_name: id, enabled }) as Bot;
const desk = (jobs: unknown[] = []) => ({ state: { jobs, prefs: {} }, approvals: [], inbox: { entries: [], otherApprovals: [], waiting: [] }, work: [], threads: [], taskRecords: [], read: { workspace: true, hobs: true, approvals: true, activity: true } }) as unknown as Parameters<typeof hobNow>[1];

it("puts whoever needs you first, then the busy, then the resting", () => {
  const state = desk([{ id: "a", bot: "asks", state: "waiting" }, { id: "b", bot: "busy", state: "working" }]);
  const people = ["free", "off", "busy", "asks"].map(id => hobNow(bot(id, id !== "off"), state, {})).sort(byStatus);
  expect(people.map(p => p.name)).toEqual(["asks", "busy", "free", "off"]);
});

it("counts the hobs in words", () => {
  expect([0, 1, 3, 10, 11].map(hobsTitle)).toEqual(["No hobs live here yet", "One hob lives here", "Three hobs live here", "Ten hobs live here", "11 hobs live here"]);
});

it("claims a hob is free only when every read is in", () => {
  const free = hobNow(bot("fern"), desk(), {});
  expect(free.unsure).toBeUndefined();
  const part = { ...desk(), read: { workspace: true, hobs: true, approvals: false, activity: true } };
  expect(hobNow(bot("fern"), part, {}).unsure).toBe("Couldn’t check if they’re free");
  expect(hobNow(bot("fern"), { ...desk(), read: {} }, {}).unsure).toBe("Checking…");
});

it("passes a chat question through", () => {
  expect(hobNow(bot("fern"), desk(), { fern: { ask: { reason: "Read it?" } } } as never).question).toBe("Read it?");
  expect(hobNow(bot("fern"), desk(), {}).question).toBeUndefined();
});
