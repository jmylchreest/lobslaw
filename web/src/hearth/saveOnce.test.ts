import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { replyLost, saveOnce } from "./saveOnce";

type Item = { id: string; words: string };
const old = { id: "old", words: "Scan" };
const saved = { id: "new", words: "Scan" };

function setup(send: () => Promise<unknown>, after: Item[] | Error = []) {
  const lost = new Map<string, string[]>();
  const run = (items: Item[] | Error = after) => saveOnce<Item>({
    lost, key: "k", held: [old], send, where: "Schedules", same: item => item.words === "Scan",
    read: async () => { if (items instanceof Error) throw items; return items; },
  });
  return { lost, run };
}

describe("saving where the server takes no request ID", () => {
  it("counts only a missing or failing server as a lost reply", () => {
    expect([new TypeError("Failed to fetch"), new ApiError(502, "bad gateway")].map(replyLost)).toEqual([true, true]);
    expect([new ApiError(400, "no"), new ApiError(409, "changed")].map(replyLost)).toEqual([false, false]);
  });

  it("says so when the lost try had saved it", async () => {
    const { lost, run } = setup(() => Promise.reject(new TypeError("Failed to fetch")), [old, saved]);
    expect(await run()).toBe(saved);
    expect(lost.size).toBe(0);
  });

  it("never takes an older record for the new one", async () => {
    const { run } = setup(() => Promise.reject(new TypeError("Failed to fetch")), [old]);
    await expect(run()).rejects.toThrow("isn't in Schedules yet");
  });

  it("looks before sending again, and sends nothing while it can't tell", async () => {
    const send = vi.fn(() => Promise.reject(new TypeError("Failed to fetch")));
    const { run } = setup(send, new Error("offline"));
    await expect(run()).rejects.toThrow("Check Schedules before trying again");
    await expect(run()).rejects.toThrow("Check Schedules before trying again");
    expect(await run([old, saved])).toBe(saved);
    expect(send).toHaveBeenCalledTimes(1);
  });

  it("leaves a refusal as it is", async () => {
    const { lost, run } = setup(() => Promise.reject(new ApiError(400, "schedule limit reached")));
    await expect(run()).rejects.toThrow("schedule limit reached");
    expect(lost.size).toBe(0);
  });
});
