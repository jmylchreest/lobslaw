import { describe, expect, it } from "vitest";
import { ApiError } from "../api";
import type { Job, Snapshot } from "./model";
import { replyLost, saveOnce, startedAs, type Saving } from "./sent";

const lose = () => Promise.reject(new TypeError("Failed to fetch"));

function setup() {
  const memory: Saving = {}, sent: string[] = [];
  const now = (items: { request?: string }[], savesOnce = true) => async () => ({ schedules: items, savesOnce }) as Snapshot;
  const run = (send: () => Promise<unknown>, read = now([])) =>
    saveOnce(memory, { list: "schedules", press: "Save", read, send: request => { sent.push(request); return send(); } });
  const held = () => now([{ request: sent[0] }])();
  return { memory, sent, run, held, now };
}

describe("startedAs", () => {
  it("finds the job a request started, and nothing without one", () => {
    const jobs = [{ id: "j", request: "r1" }, { id: "k" }] as Job[];
    expect(startedAs(jobs, "r1")?.id).toBe("j");
    expect(startedAs([{ id: "copy", request: "r1", origin: "retry:j" }, ...jobs] as Job[], "r1")?.id).toBe("j");
    expect(startedAs(jobs, "r2")).toBeUndefined();
    expect(startedAs(jobs, undefined)).toBeUndefined();
  });
});

it("tells a lost reply from a refusal", () => {
  expect([new TypeError("Failed to fetch"), new ApiError(502, "bad gateway")].map(replyLost)).toEqual([true, true]);
  expect([new ApiError(400, "no"), new ApiError(409, "changed")].map(replyLost)).toEqual([false, false]);
});

describe("saveOnce", () => {
  it("gives each save its own request", async () => {
    const { memory, sent, run } = setup();
    await expect(run(async () => {})).resolves.toBe("saved");
    await run(async () => {});
    expect(new Set(sent).size).toBe(2);
    expect(memory.save).toBeUndefined();
  });

  it("repeats the request until an answer arrives, even if a read finds nothing", async () => {
    const { memory, sent, run } = setup();
    await expect(run(lose)).rejects.toThrow("may have saved. Pressing Save again is safe.");
    await expect(run(lose, () => Promise.reject(new Error("offline")))).rejects.toThrow("may have saved");
    await expect(run(async () => {})).resolves.toBe("saved");
    expect(new Set(sent).size).toBe(1);
    expect(memory.save).toBeUndefined();
  });

  it("sees a save whose reply was lost", async () => {
    const { memory, run, held } = setup();
    await expect(run(lose, held)).resolves.toBe("saved");
    expect(memory.save).toBeUndefined();
  });

  it("does not guess which of two tries was saved", async () => {
    const { run, held } = setup();
    await expect(run(lose)).rejects.toThrow("may have saved");
    await expect(run(lose, held)).rejects.toThrow("may have saved");
  });

  it("says when an earlier try saved other settings, then lets the new ones go", async () => {
    const { sent, run, held } = setup();
    await expect(run(lose)).rejects.toThrow("may have saved");
    await expect(run(() => Promise.reject(new ApiError(409, "already saved")), held)).resolves.toBe("changed");
    await expect(run(async () => {})).resolves.toBe("saved");
    expect(sent[1]).toBe(sent[0]);
    expect(sent[2]).not.toBe(sent[0]);
  });

  it("keeps its request through any refusal, as what was refused may still have been kept", async () => {
    const { memory, sent, run } = setup();
    await expect(run(() => Promise.reject(new ApiError(400, "store gave no answer")))).rejects.toThrow("store gave no answer");
    await expect(run(lose)).rejects.toThrow("may have saved");
    await expect(run(() => Promise.reject(new ApiError(400, "schedule limit reached")), () => Promise.reject(new Error("offline")))).rejects.toThrow("Your earlier try may have saved, so check Schedules first. This one was refused: schedule limit reached.");
    await run(async () => {});
    expect(new Set(sent).size).toBe(1);
    expect(memory.save).toBeUndefined();
  });

  it("says to reload when the node was put back to an older version", async () => {
    const { memory, sent, run, now } = setup();
    await expect(run(() => Promise.reject(new ApiError(400, "invalid or oversized request")), now([], false))).rejects.toThrow("different versions. Reload the page and try again.");
    expect(memory.save).toBe(sent[0]);
  });

  it("keeps a lost first try in doubt when an older node refuses the next", async () => {
    const { memory, sent, run, now } = setup(), refuse = () => Promise.reject(new ApiError(400, "invalid or oversized request"));
    await expect(run(lose, () => Promise.reject(new Error("offline")))).rejects.toThrow("may have saved");
    for (let press = 0; press < 2; press++) {
      const said = await run(refuse, now([], false)).catch((error: Error) => error.message);
      expect(said).toBe("Your earlier try may have saved, so check Schedules first. This one was refused: this page and this node are on different versions, so reload the page.");
    }
    expect(new Set(sent).size).toBe(1);
    await run(async () => {});
    expect(memory).toEqual({});
  });
});
