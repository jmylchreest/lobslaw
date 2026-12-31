import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, type Bot } from "../api";
import { addHob, hobId, keepSend, type NewHob } from "./newHob";

afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });

const hob: NewHob = { group_id: "crew", id: "sorrel", display_name: "Sorrel", description: "Watches", instructions: "Watch the page" };
const bot = { ...hob } as unknown as Bot;
// The server answers 403 for an ID that does not exist.
const absent = new ApiError(403, "not permitted");

it("makes an id from a name", () => {
  expect(hobId(" Sorrel, the 2nd! ")).toBe("sorrel-the-2nd");
  expect(hobId("x".repeat(80))).toHaveLength(63);
  expect(hobId(`${"x".repeat(62)} y`)).toBe("x".repeat(62));
  expect(hobId("Zoë Ångström")).toBe("zoe-angstrom");
});

it("sends once and reports a refusal in the server's words", async () => {
  const create = vi.spyOn(api, "createBot").mockRejectedValue(new ApiError(400, "instructions are too long"));
  const look = vi.spyOn(api, "getBot").mockRejectedValue(absent);
  expect(await addHob(hob)).toMatchObject({ kind: "refused", message: "instructions are too long" });
  expect(create).toHaveBeenCalledOnce();
  expect(look).toHaveBeenCalledOnce();
});

it("says a taken id is taken, and a full workshop is full", async () => {
  vi.spyOn(api, "createBot").mockRejectedValueOnce(new ApiError(409, 'bot "sorrel" changed; read it again and retry'))
    .mockRejectedValueOnce(new ApiError(409, "this workshop already has 10 hobs"));
  vi.spyOn(api, "getBot").mockResolvedValueOnce(bot).mockRejectedValueOnce(absent);
  expect(await addHob(hob)).toMatchObject({ kind: "refused", message: expect.stringContaining("already taken") });
  expect(await addHob(hob)).toMatchObject({ kind: "refused", message: "this workshop already has 10 hobs" });
});

it("finds a hob whose reply was lost", async () => {
  vi.spyOn(api, "createBot").mockRejectedValue(new TypeError("Failed to fetch"));
  vi.spyOn(api, "getBot").mockResolvedValue(bot);
  expect(await addHob(hob)).toMatchObject({ kind: "made", bot });
});

it("does not take another hob for the one sent", async () => {
  vi.spyOn(api, "createBot").mockRejectedValue(new ApiError(502, "bad gateway"));
  vi.spyOn(api, "getBot").mockResolvedValue({ ...bot, instructions: "Something else" });
  expect(await addHob(hob)).toMatchObject({ kind: "refused" });
});

it("says when it was not there, and sends again only when asked after that", async () => {
  const create = vi.spyOn(api, "createBot").mockRejectedValueOnce(new TypeError("lost")).mockResolvedValueOnce(bot);
  vi.spyOn(api, "getBot").mockRejectedValue(absent);
  const first = await addHob(hob);
  expect(first).toEqual({ kind: "lost", sent: { hob, state: "missing" } });
  expect(create).toHaveBeenCalledOnce();
  expect(await addHob(hob, [(first as { sent: { hob: NewHob; state: "missing" } }).sent])).toMatchObject({ kind: "made" });
  expect(create).toHaveBeenCalledTimes(2);
});

it("sends nothing while it cannot tell", async () => {
  const create = vi.spyOn(api, "createBot");
  const look = vi.spyOn(api, "getBot").mockRejectedValueOnce(new TypeError("offline")).mockRejectedValueOnce(absent);
  const sent = { hob, state: "unsure" as const };
  expect(await addHob(hob, [sent])).toEqual({ kind: "lost", sent });
  expect(await addHob(hob, [sent])).toEqual({ kind: "lost", sent: { hob, state: "missing" } });
  expect(create).not.toHaveBeenCalled();
  look.mockResolvedValueOnce(bot);
  expect(await addHob({ ...hob, id: "other" }, [sent])).toMatchObject({ kind: "made", bot });
  expect(create).not.toHaveBeenCalled();
});

it("finds a hob that landed although the reply was a refusal", async () => {
  vi.spyOn(api, "createBot").mockRejectedValue(new ApiError(400, "timed out"));
  vi.spyOn(api, "getBot").mockResolvedValue(bot);
  expect(await addHob(hob)).toMatchObject({ kind: "made", bot });
});

const timedOut = [new ApiError(503, "bots: couldn't confirm this was saved: timed out"), new ApiError(400, "bots: raft apply: timed out"), new ApiError(408, "too slow")];
it.each(timedOut)("takes a write that timed out as a lost reply, from any node", async error => {
  vi.spyOn(api, "createBot").mockRejectedValue(error);
  vi.spyOn(api, "getBot").mockRejectedValue(absent);
  expect(await addHob(hob)).toEqual({ kind: "lost", sent: { hob, state: "missing" } });
});

const newer: NewHob = { ...hob, instructions: "Watch it closely" };
const conflict = new ApiError(409, 'bot "sorrel" changed; read it again and retry');

it("knows its own late hob when a second send is refused", async () => {
  vi.spyOn(api, "createBot").mockRejectedValue(conflict);
  vi.spyOn(api, "getBot").mockRejectedValueOnce(absent).mockResolvedValueOnce(bot);
  expect(await addHob(newer, [{ hob, state: "missing" }])).toEqual({ kind: "made", bot, hob });
});

it("does not settle a lost send when a second is refused", async () => {
  const sent = [{ hob, state: "missing" as const }];
  vi.spyOn(api, "getBot").mockRejectedValue(absent);
  const create = vi.spyOn(api, "createBot").mockRejectedValueOnce(new ApiError(400, "instructions are too long"));
  expect(await addHob(newer, sent)).toEqual({ kind: "refused", message: "This try was refused: instructions are too long." });
  create.mockRejectedValueOnce(conflict);
  const refused = await addHob(newer, sent);
  expect(refused).toMatchObject({ kind: "refused" });
  expect(refused).not.toHaveProperty("settled", "sorrel");
  expect((refused as { message: string }).message).not.toContain("taken");
});

it("remembers every text sent under one ID", async () => {
  const kept = { choice: "own", state: "missing" as const };
  const sent = keepSend(keepSend([], { ...kept, hob }), { ...kept, hob: newer, state: "unsure" });
  expect(sent.map(send => [send.hob, send.state])).toEqual([[hob, "unsure"], [newer, "unsure"]]);
  expect(keepSend(sent, { ...kept, hob })).toHaveLength(2);
  vi.spyOn(api, "getBot").mockResolvedValue(bot);
  expect(await addHob({ ...newer, description: "Another" }, sent)).toEqual({ kind: "made", bot, hob });
});

describe("a hob whose tools changed between sends", () => {
  const wide = { ...hob, tools: ["read_file", "write_file"] }, narrow = { ...hob, tools: ["read_file"] };
  const landed = { ...bot, tools: ["write_file", "read_file"] } as Bot;
  const missing = { choice: "own", state: "missing" as const };

  it("says which send landed after the look", async () => {
    vi.spyOn(api, "createBot").mockRejectedValue(new ApiError(503, "timed out"));
    vi.spyOn(api, "getBot").mockRejectedValueOnce(absent).mockResolvedValue(landed);
    expect(await addHob(narrow, [{ hob: wide, state: "missing" }])).toEqual({ kind: "made", bot: landed, hob: wide });
  });

  it("remembers both, and each only once", () => {
    const both = keepSend(keepSend([], { ...missing, hob: wide }), { ...missing, hob: narrow });
    expect(both.map(send => send.hob)).toEqual([wide, narrow]);
    expect(keepSend(both, { ...missing, hob: { ...wide, tools: landed.tools } })).toHaveLength(2);
  });

  it("claims neither when the tools match no send", async () => {
    vi.spyOn(api, "getBot").mockResolvedValue({ ...landed, tools: [] });
    expect(await addHob(narrow, [{ hob: wide, state: "missing" }])).toMatchObject({ kind: "refused", settled: "sorrel", message: expect.stringContaining("not as you sent it") });
  });
});

it("does not take a hob with another description for the one sent", async () => {
  vi.spyOn(api, "getBot").mockResolvedValue(bot);
  const create = vi.spyOn(api, "createBot").mockRejectedValue(conflict);
  expect(await addHob({ ...hob, description: "Another" }, [{ hob: { ...hob, description: "Another" }, state: "missing" }])).toMatchObject({ kind: "refused", settled: "sorrel" });
  expect(create).not.toHaveBeenCalled();
});

/** A server that never answers, but for the looks given. */
function silent(...answers: (() => Response)[]) {
  vi.spyOn(AbortSignal, "timeout").mockImplementation(() => AbortSignal.abort(new DOMException("timed out", "TimeoutError")));
  const fetch = vi.fn((_path: string, init?: RequestInit) => new Promise<Response>((resolve, reject) => {
    const answer = init?.method === "POST" ? undefined : answers.shift();
    if (answer) resolve(answer()); else if (init?.signal?.aborted) reject(init.signal.reason);
  }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

it("takes a send that is never answered as a lost reply", { timeout: 1000 }, async () => {
  silent(() => new Response('{"error":"not permitted"}', { status: 403 }));
  expect(await addHob(hob)).toEqual({ kind: "lost", sent: { hob, state: "missing" } });
});

it("is unsure when the look is never answered either", { timeout: 1000 }, async () => {
  const fetch = silent();
  const sent = { hob, state: "unsure" };
  expect(await addHob(hob)).toEqual({ kind: "lost", sent });
  expect(await addHob(hob, [{ hob, state: "missing" }])).toEqual({ kind: "lost", sent });
  expect(fetch.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(1);
});
