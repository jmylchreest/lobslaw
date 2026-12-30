import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { TaskApproval } from "../api";
import { approvalReader, PAGE } from "./approvalReader";

const id = (n: number) => `task-${String(n).padStart(5, "0")}`;
const task = (n: number, state = "COMPLETED", expiresAt = "2026-12-09T00:00:00Z") => ({ id: id(n), actor: "bot:fern", revision: "1", state: `TASK_APPROVAL_STATE_${state}`, expiresAt }) as TaskApproval;

let stored: TaskApproval[], asked: string[], fail: (after: string) => boolean;
beforeEach(() => {
  vi.useFakeTimers({ now: new Date("2026-12-10T12:00:00Z") });
  asked = [];
  fail = () => false;
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    const query = new URL(path, "http://hob").searchParams, after = query.get("after")!, limit = Number(query.get("limit"));
    asked.push(after);
    if (fail(after)) return new Response("unavailable", { status: 503 });
    const rest = stored.filter(record => record.id > after), records = rest.slice(0, limit);
    return Response.json({ records, nextAfterId: rest.length > limit ? records.at(-1)!.id : undefined });
  }));
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

it("finds the newest request however many tasks came before", async () => {
  stored = [...Array.from({ length: 2500 }, (_, n) => task(n)), task(2500, "WAITING")];
  const { records, partial } = await approvalReader()();
  expect(partial).toBe(false);
  expect(records.at(-1)?.id).toBe(id(2500));
  expect(records).toHaveLength(2501);
});

it("then reads only from the oldest task that can still change", async () => {
  stored = Array.from({ length: 1000 }, (_, n) => task(n));
  stored[995] = task(995, "WAITING");
  const read = approvalReader();
  await read();
  asked = [];
  stored[995] = task(995, "DENIED");
  stored.push(task(1000, "WAITING"));
  const { records } = await read();
  expect(asked).toEqual([id(994)]);
  expect(records.map(record => record.id)).toEqual(stored.map(record => record.id));
  expect(records[995].state).toBe("TASK_APPROVAL_STATE_DENIED");
  // A lost task may be picked up again, but only until it expires.
  stored.push(task(1001, "OUTCOME_UNKNOWN", "2026-12-11T00:00:00Z"), task(1002, "OUTCOME_UNKNOWN"));
  stored[1000] = task(1000);
  await read();
  asked = [];
  await read();
  expect(asked).toEqual([id(1000)]);
});

it("reads everything again when asked, and now and then", async () => {
  stored = Array.from({ length: 250 }, (_, n) => task(n));
  const read = approvalReader();
  await read();
  asked = [];
  await read();
  expect(asked).toEqual([id(249)]);
  asked = [];
  await read(true);
  expect(asked).toHaveLength(3);
  vi.advanceTimersByTime(11 * 60_000);
  asked = [];
  await read();
  expect(asked[0]).toBe("");
});

it("keeps what was known when a read is cut short, and says so", async () => {
  stored = Array.from({ length: PAGE + 5 }, (_, n) => task(n, "WAITING"));
  const read = approvalReader();
  await read();
  fail = after => after !== "";
  const { records, partial } = await read();
  expect(partial).toBe(true);
  expect(records).toHaveLength(PAGE + 5);
  fail = () => true;
  await expect(read()).rejects.toThrow();
});
