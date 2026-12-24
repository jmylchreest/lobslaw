import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import type { Bot } from "../api";
import { HobManage, impactText, latestOnly, removeHob, setWorking } from "./HobManage";

const fern = { id: "fern", display_name: "Fern", enabled: true, revision: 3 } as Bot;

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

describe("setWorking", () => {
  it("updates the bot with its revision, saves the bot the server saved, then reloads and reports being switched off", async () => {
    const order: string[] = [];
    const savedBot = { ...fern, enabled: false, revision: 4 };
    const updateBot = vi.fn(async () => { order.push("updateBot"); return savedBot; });
    const saved = vi.fn((bot: Bot) => { order.push(`saved:${bot.revision}`); });
    const reload = vi.fn(async () => { order.push("reload"); });
    const setMessage = vi.fn((message: string) => { order.push(`message:${message}`); });
    await setWorking(fern, false, { updateBot, reload, saved, setMessage });
    expect(updateBot).toHaveBeenCalledWith("fern", { revision: 3, enabled: false });
    expect(saved).toHaveBeenCalledWith(savedBot);
    expect(order).toEqual(["updateBot", "saved:4", "reload", "message:Fern is switched off"]);
  });

  it("reports being back at work when enabled", async () => {
    const setMessage = vi.fn();
    await setWorking(fern, true, { updateBot: vi.fn(async () => ({ ...fern, enabled: true })), reload: vi.fn(async () => {}), saved: vi.fn(), setMessage });
    expect(setMessage).toHaveBeenCalledWith("Fern is back at work");
  });

  it("reports an updateBot rejection through setMessage and neither saves nor reloads", async () => {
    const updateBot = vi.fn(async () => { throw new Error("revision clash"); });
    const saved = vi.fn();
    const reload = vi.fn(async () => {});
    const setMessage = vi.fn();
    await setWorking(fern, false, { updateBot, reload, saved, setMessage });
    expect(setMessage).toHaveBeenCalledWith("revision clash");
    expect(saved).not.toHaveBeenCalled();
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("removeHob", () => {
  it("deletes the hob, tells the roster it is gone, then reloads and navigates home in order", async () => {
    const order: string[] = [];
    const deleteBot = vi.fn(async () => { order.push("deleteBot"); });
    const removed = vi.fn(() => { order.push("removed"); });
    const reload = vi.fn(async () => { order.push("reload"); });
    const navigate = vi.fn((to: string) => { order.push(`navigate:${to}`); });
    const setMessage = vi.fn((message: string) => { order.push(`message:${message}`); });
    await removeHob(fern, { deleteBot, removed, reload, navigate, setMessage });
    expect(order).toEqual(["deleteBot", "removed", "reload", "navigate:/hobs", "message:Fern deleted"]);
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

describe("HobManage", () => {
  const noop = async () => {};
  const noImpact = async () => ({ queued_jobs: 0, schedules: 0, held_jobs: 0 });

  it("hides delete for the hob that leads the team", () => {
    const html = renderToStaticMarkup(<HobManage bot={fern} leadsTeam="Garden" loadImpact={noImpact} onWorking={noop} onDelete={noop} />);
    expect(html).toContain("Fern leads Garden; give that team another lead");
    expect(html).not.toContain("Delete hob");
  });

  it("offers delete behind a confirmation for everyone else", () => {
    const html = renderToStaticMarkup(<HobManage bot={fern} loadImpact={noImpact} onWorking={noop} onDelete={noop} />);
    expect(html).toContain("Delete hob…");
    expect(html).not.toContain("leads");
  });
});