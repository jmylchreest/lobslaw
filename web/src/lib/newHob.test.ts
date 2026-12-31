import { afterEach, expect, it, vi } from "vitest";
import { api, ApiError, type Bot } from "../api";
import { addHob, hobId, type NewHob } from "./newHob";

afterEach(() => vi.restoreAllMocks());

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
  expect(await addHob(hob)).toEqual({ kind: "refused", message: "instructions are too long" });
  expect(create).toHaveBeenCalledOnce();
  expect(look).toHaveBeenCalledOnce();
});

it("says a taken id is taken, and a full workshop is full", async () => {
  vi.spyOn(api, "createBot").mockRejectedValueOnce(new ApiError(409, 'bot "sorrel" changed; read it again and retry'))
    .mockRejectedValueOnce(new ApiError(409, "this workshop already has 10 hobs"));
  vi.spyOn(api, "getBot").mockResolvedValueOnce(bot).mockRejectedValueOnce(absent);
  expect(await addHob(hob)).toMatchObject({ kind: "refused", message: expect.stringContaining("already taken") });
  expect(await addHob(hob)).toEqual({ kind: "refused", message: "this workshop already has 10 hobs" });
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
  expect(await addHob(hob, (first as { sent: { hob: NewHob; state: "missing" } }).sent)).toMatchObject({ kind: "made" });
  expect(create).toHaveBeenCalledTimes(2);
});

it("sends nothing while it cannot tell", async () => {
  const create = vi.spyOn(api, "createBot");
  const look = vi.spyOn(api, "getBot").mockRejectedValueOnce(new TypeError("offline")).mockRejectedValueOnce(absent);
  const sent = { hob, state: "unsure" as const };
  expect(await addHob(hob, sent)).toEqual({ kind: "lost", sent });
  expect(await addHob(hob, sent)).toEqual({ kind: "lost", sent: { hob, state: "missing" } });
  expect(create).not.toHaveBeenCalled();
  look.mockResolvedValueOnce(bot);
  expect(await addHob({ ...hob, id: "other" }, sent)).toMatchObject({ kind: "made", bot });
  expect(create).not.toHaveBeenCalled();
});

it("finds a hob that landed although the reply was a refusal", async () => {
  vi.spyOn(api, "createBot").mockRejectedValue(new ApiError(400, "timed out"));
  vi.spyOn(api, "getBot").mockResolvedValue(bot);
  expect(await addHob(hob)).toMatchObject({ kind: "made", bot });
});
