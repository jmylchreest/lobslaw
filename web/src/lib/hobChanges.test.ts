import { describe, expect, it, vi } from "vitest";
import type { Bot } from "../api";
import { changeHob, impactText, latestOnly, removeHob } from "./hobChanges";

const fern = { id: "fern", display_name: "Fern", enabled: true, revision: 3, tools: [] as string[] } as Bot;
const roster = () => {
  let bots = [fern];
  return { get: () => bots, set: vi.fn((update: (now: Bot[]) => Bot[]) => { bots = update(bots); }) };
};
const words = { done: "Fern is resting", refused: "Fern is still at work." };

describe("latestOnly", () => {
  it("ignores every read but the newest, and cancels drop the pending one", () => {
    const reads = latestOnly();
    const first = reads.start();
    reads.cancel();
    const second = reads.start();
    expect(first.current()).toBe(false);
    expect(second.current()).toBe(true);
    reads.start();
    expect(second.current()).toBe(false);
  });
});

describe("changeHob", () => {
  it("shows the change at once, sends the revision, then takes the saved hob", async () => {
    const bots = roster(), setMessage = vi.fn();
    let answer!: (bot: Bot) => void;
    const updateBot = vi.fn(() => new Promise<Bot>(resolve => { answer = resolve; }));
    const sent = changeHob(fern, { enabled: false }, { updateBot, setRoster: bots.set, setMessage }, words);
    expect(bots.get()[0].enabled).toBe(false);
    expect(setMessage).not.toHaveBeenCalledWith(words.done);
    // A second press waits for this one's revision.
    await changeHob(fern, { enabled: true }, { updateBot, setRoster: bots.set, setMessage }, words);
    expect(updateBot).toHaveBeenCalledTimes(1);
    expect(updateBot).toHaveBeenCalledWith("fern", { revision: 3, enabled: false });
    answer({ ...fern, enabled: false, revision: 4 });
    await sent;
    expect(bots.get()[0].revision).toBe(4);
    expect(setMessage).toHaveBeenLastCalledWith(words.done);
  });

  it("puts it back and says why when refused", async () => {
    const bots = roster(), setMessage = vi.fn();
    await changeHob(fern, { enabled: false }, { updateBot: vi.fn(async () => { throw new Error("revision clash"); }), setRoster: bots.set, setMessage }, words);
    expect(bots.get()[0]).toMatchObject({ enabled: true, revision: 3 });
    expect(setMessage).toHaveBeenLastCalledWith("Fern is still at work. revision clash");
  });
});

describe("removeHob", () => {
  it("leaves and drops the hob at once, then reports and reloads once accepted", async () => {
    const bots = roster(), order: string[] = [];
    await removeHob(fern, {
      setRoster: update => { bots.set(update); order.push(`roster:${bots.get().length}`); },
      deleteBot: vi.fn(async () => { order.push("delete"); }), reload: vi.fn(async () => { order.push("reload"); }),
      leave: () => order.push("leave"), setMessage: message => { if (message) order.push(message); },
    });
    expect(order).toEqual(["leave", "roster:0", "delete", "Fern deleted", "reload"]);
  });

  it("brings the hob back and says so when refused", async () => {
    const bots = roster(), setMessage = vi.fn(), reload = vi.fn(async () => {});
    await removeHob(fern, { setRoster: bots.set, deleteBot: vi.fn(async () => { throw new Error("still leads"); }), reload, leave: vi.fn(), setMessage });
    expect(bots.get()).toEqual([fern]);
    expect(setMessage).toHaveBeenLastCalledWith("Fern was not deleted. still leads");
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("impactText", () => {
  it("names only what the delete cancels when nothing is held", () => {
    expect(impactText("Fern", { queued_jobs: 2, schedules: 1, held_jobs: 0 }))
      .toEqual(["Delete Fern? 2 queued jobs and 1 schedule will be cancelled."]);
  });

  it("names the held jobs separately when the delete leaves them to finish", () => {
    expect(impactText("Fern", { queued_jobs: 2, schedules: 1, held_jobs: 1 }))
      .toEqual(["Delete Fern? 2 queued jobs and 1 schedule will be cancelled.", "1 job already under way is left to finish."]);
  });

  it("counts singular and plural", () => {
    expect(impactText("Fern", { queued_jobs: 1, schedules: 1, held_jobs: 2 }))
      .toEqual(["Delete Fern? 1 queued job and 1 schedule will be cancelled.", "2 jobs already under way are left to finish."]);
  });
});

