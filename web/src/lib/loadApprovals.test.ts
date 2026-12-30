import { afterEach, expect, it, vi } from "vitest";
import { loadApprovals } from "./loadApprovals";

afterEach(() => vi.unstubAllGlobals());
const record = (id: string) => ({ id, actor: "bot:fern", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" });

it("finds an older approval across pages", async () => {
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("after=")
    ? Response.json({ nextAfterId: "older" })
    : Response.json({ records: [record("old pending")] })));
  expect(await loadApprovals()).toEqual({ records: [record("old pending")], partial: false });
});

it("labels an interrupted scan partial and keeps what it loaded", async () => {
  vi.stubGlobal("fetch", vi.fn(async (path: string) => path.endsWith("after=")
    ? Response.json({ records: [record("first")], nextAfterId: "older" })
    : new Response("unavailable", { status: 503 })));
  expect(await loadApprovals()).toEqual({ records: [record("first")], partial: true });
});

it("fails when the first page does", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response("unavailable", { status: 503 })));
  await expect(loadApprovals()).rejects.toThrow();
});
