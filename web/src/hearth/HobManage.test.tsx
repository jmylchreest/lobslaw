import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import type { Bot } from "../api";
import type { Job } from "./model";
import { HobManage, openJobCount, removeHob, setWorking } from "./HobManage";

const fern = { id: "fern", display_name: "Fern", enabled: true, revision: 3 } as Bot;
const job = (id: string, bot: string, state: string) => ({ id, bot, state }) as Job;

describe("openJobCount", () => {
  it("counts only this hob's unfinished jobs", () => {
    const jobs = [
      job("j1", "fern", "queued"), job("j2", "fern", "admitted"), job("j3", "fern", "working"), job("j4", "fern", "waiting"),
      job("j5", "fern", "delivered"), job("j6", "fern", "failed"), job("j7", "fern", "cancelled"), job("j8", "fern", "denied"),
      job("j9", "oak", "queued"),
    ];
    expect(openJobCount(jobs, "fern")).toBe(4);
    expect(openJobCount([], "fern")).toBe(0);
  });
});

describe("setWorking", () => {
  it("updates the bot with its revision, then reloads and reports being switched off", async () => {
    const order: string[] = [];
    const updateBot = vi.fn(async () => { order.push("updateBot"); });
    const reload = vi.fn(async () => { order.push("reload"); });
    const setMessage = vi.fn((message: string) => { order.push(`message:${message}`); });
    await setWorking(fern, false, { updateBot, reload, setMessage });
    expect(updateBot).toHaveBeenCalledWith("fern", { revision: 3, enabled: false });
    expect(order).toEqual(["updateBot", "reload", "message:Fern is switched off"]);
  });

  it("reports being back at work when enabled", async () => {
    const setMessage = vi.fn();
    await setWorking(fern, true, { updateBot: vi.fn(async () => {}), reload: vi.fn(async () => {}), setMessage });
    expect(setMessage).toHaveBeenCalledWith("Fern is back at work");
  });

  it("reports an updateBot rejection through setMessage and does not reload", async () => {
    const updateBot = vi.fn(async () => { throw new Error("revision clash"); });
    const reload = vi.fn(async () => {});
    const setMessage = vi.fn();
    await setWorking(fern, false, { updateBot, reload, setMessage });
    expect(setMessage).toHaveBeenCalledWith("revision clash");
    expect(reload).not.toHaveBeenCalled();
  });
});

describe("removeHob", () => {
  it("deletes the hob, reloads and navigates home in order", async () => {
    const order: string[] = [];
    const deleteBot = vi.fn(async () => { order.push("deleteBot"); });
    const reload = vi.fn(async () => { order.push("reload"); });
    const navigate = vi.fn((to: string) => { order.push(`navigate:${to}`); });
    const setMessage = vi.fn((message: string) => { order.push(`message:${message}`); });
    await removeHob(fern, { deleteBot, reload, navigate, setMessage });
    expect(order).toEqual(["deleteBot", "reload", "navigate:/hobs", "message:Fern deleted"]);
  });
});

describe("HobManage", () => {
  const noop = async () => {};

  it("hides delete for the hob that leads the team", () => {
    const html = renderToStaticMarkup(<HobManage bot={fern} leadsTeam="Garden" openJobs={3} schedules={1} onWorking={noop} onDelete={noop} />);
    expect(html).toContain("Fern leads Garden; give that team another lead");
    expect(html).not.toContain("Delete hob");
  });

  it("offers delete behind a confirmation for everyone else", () => {
    const html = renderToStaticMarkup(<HobManage bot={fern} openJobs={3} schedules={1} onWorking={noop} onDelete={noop} />);
    expect(html).toContain("Delete hob…");
    expect(html).not.toContain("leads");
  });
});