import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Job } from "./model";
import { replyLost, saveOnce, startedAs } from "./sent";

const lose = () => Promise.reject(new TypeError("Failed to fetch"));

function setup() {
  const memory: { save?: string } = {}, sent: string[] = [];
  const run = (send: () => Promise<unknown>, items: () => Promise<{ request?: string }[]> = async () => []) =>
    saveOnce(memory, { press: "Save", read: items, send: request => { sent.push(request); return send(); } });
  const held = async () => [{ request: sent[0] }];
  return { memory, sent, run, held };
}

describe("startedAs", () => {
  it("finds the job a request started, and nothing without one", () => {
    const jobs = [{ id: "j", request: "r1" }, { id: "k" }] as Job[];
    expect(startedAs(jobs, "r1")?.id).toBe("j");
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
    const { memory, sent, run } = setup(), read = vi.fn();
    await expect(run(() => Promise.reject(new ApiError(400, "store gave no answer")), read)).rejects.toThrow("store gave no answer");
    expect(read).not.toHaveBeenCalled();
    await expect(run(lose)).rejects.toThrow("may have saved");
    await expect(run(() => Promise.reject(new ApiError(400, "schedule limit reached")))).rejects.toThrow("schedule limit reached");
    await run(async () => {});
    expect(new Set(sent).size).toBe(1);
    expect(memory.save).toBeUndefined();
  });
});
