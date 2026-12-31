import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Job } from "./model";
import { isRecordOf, replyLost, saveOnce, startedAs, type Lost } from "./sent";

type Item = { id: string; words: string; time: string; days?: number[] };
const body = { words: "Scan", time: "06:30", days: [] as number[], key: "secret" };
const old: Item = { id: "old", words: "Scan", time: "06:30" };
const saved: Item = { id: "new", words: "Scan", time: "06:30" };

function setup(send: () => Promise<unknown>) {
  const lost: Lost = new Map();
  const run = (items: Item[] | Error, sent: object = body) => saveOnce({
    lost, key: "k", body: sent, held: [old], send, where: "Schedules",
    read: async () => { if (items instanceof Error) throw items; return items; },
  });
  return { lost, run };
}
const lose = () => Promise.reject(new TypeError("Failed to fetch"));

describe("is this record the thing I'm sending", () => {
  it("compares everything sent that the server hands back", () => {
    expect(isRecordOf(saved, body)).toBe(true);
    expect(isRecordOf({ ...saved, time: "07:00" }, body)).toBe(false);
    expect(isRecordOf(saved, { ...body, days: [1] })).toBe(false);
  });

  it("knows a job by its request ID", () => {
    const jobs = [{ id: "j", request: "r1" }] as Job[];
    expect(startedAs(jobs, "r1")?.id).toBe("j");
    expect(startedAs(jobs, "r2")).toBeUndefined();
    expect(startedAs(jobs, undefined)).toBeUndefined();
  });

  it("counts only a missing or failing server as a lost reply", () => {
    expect([new TypeError("Failed to fetch"), new ApiError(502, "bad gateway")].map(replyLost)).toEqual([true, true]);
    expect([new ApiError(400, "no"), new ApiError(409, "changed")].map(replyLost)).toEqual([false, false]);
  });
});

describe("saving where the server takes no request ID", () => {
  it("says so when the lost try had saved it", async () => {
    const { lost, run } = setup(lose);
    expect(await run([old, saved])).toBe("saved");
    expect(lost.size).toBe(0);
  });

  it("never takes an older record, or one with other settings, for the new one", async () => {
    await expect(setup(lose).run([old])).rejects.toThrow("isn't in Schedules yet");
    await expect(setup(lose).run([old, { ...saved, time: "09:00" }])).rejects.toThrow("isn't in Schedules yet");
  });

  it("looks before sending again, and sends nothing while it can't tell", async () => {
    const send = vi.fn(lose);
    const { run } = setup(send);
    await expect(run(new Error("offline"))).rejects.toThrow("Check Schedules before trying again");
    await expect(run(new Error("offline"))).rejects.toThrow("Check Schedules before trying again");
    expect(await run([old, saved])).toBe("saved");
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("says when the first try saved other settings, then lets the new ones go", async () => {
    const send = vi.fn(lose);
    const { lost, run } = setup(send);
    await expect(run(new Error("offline"))).rejects.toThrow();
    expect(await run([old, saved], { ...body, time: "08:00" })).toBe("changed");
    expect(send).toHaveBeenCalledTimes(1);
    expect(lost.size).toBe(0);
  });

  it("leaves a refusal as it is", async () => {
    const { lost, run } = setup(() => Promise.reject(new ApiError(400, "schedule limit reached")));
    await expect(run([])).rejects.toThrow("schedule limit reached");
    expect(lost.size).toBe(0);
  });
});
