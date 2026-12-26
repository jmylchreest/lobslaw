import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pollSerially } from "./ui";

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

// Each read takes longer than the interval, yet every one is applied and none overlap.
it("applies every slow read and never overlaps them", async () => {
  const applied: number[] = [];
  let active = 0;
  let maxActive = 0;
  let reads = 0;
  const stop = pollSerially(async () => {
    const read = ++reads;
    active++;
    maxActive = Math.max(maxActive, active);
    await new Promise(resolve => setTimeout(resolve, 31_000));
    active--;
    applied.push(read);
  }, 30_000);
  await vi.advanceTimersByTimeAsync(4 * 61_000);
  stop();
  expect(applied).toEqual([1, 2, 3, 4]);
  expect(maxActive).toBe(1);
});

it("stops scheduling once stopped, including after an in-flight read", async () => {
  let reads = 0;
  let finish!: () => void;
  const stop = pollSerially(() => { reads++; return new Promise<void>(resolve => { finish = resolve; }); }, 30_000);
  stop();
  finish();
  await vi.advanceTimersByTimeAsync(120_000);
  expect(reads).toBe(1);
});

it("keeps polling after a failed read", async () => {
  let reads = 0;
  const stop = pollSerially(async () => { reads++; if (reads === 1) throw new Error("down"); }, 30_000);
  await vi.advanceTimersByTimeAsync(30_000);
  stop();
  expect(reads).toBe(2);
});
