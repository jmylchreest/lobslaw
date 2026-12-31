import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api, ApiError, type LearnedReview } from "../api";
import { REPLY_MS } from "./decisions";
import { kept } from "./kept";
import { answer, noAnswers, readList, see, versionOf, waiting, type LearnedState } from "./learnedAnswers";

const idea = { id: "skill:first", name: "first", revision: "7", digest: "shown" } as LearnedReview;
const newer = { ...idea, revision: "8", digest: "newer" };
const unsure = "We could not confirm your answer on “first”. It may still go through.";
const ACTIVE = "The reviewed skill is installed and active on this node.";
const said = vi.fn();
const ask = () => vi.spyOn(api, "decideLearnedReview");
const listed = (rows: LearnedReview[]) => vi.spyOn(api, "learnedReviews").mockResolvedValue(rows);
let store = kept<LearnedState>(noAnswers);
const phase = (version = idea) => store.get().answers[versionOf(version)]?.phase;

beforeEach(() => { store = kept<LearnedState>(noAnswers); });
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); said.mockReset(); });

it.each([500, 502, 503, 408])("does not guess after a %i, even while the idea is still listed", async status => {
  ask().mockRejectedValue(new ApiError(status, "disk full"));
  listed([idea]);
  await answer(store, idea, true, said);
  expect(phase()).toBe("lost");
  expect(said.mock.calls).toEqual([[`${unsure} The server said: disk full. Open Learned to check.`]]);
});

it("does not guess after a dropped connection with the list down", async () => {
  ask().mockRejectedValue(new TypeError("Failed to fetch"));
  vi.spyOn(api, "learnedReviews").mockRejectedValue(new ApiError(503, "down"));
  await answer(store, idea, false, said);
  expect(phase()).toBe("lost");
  expect(said.mock.calls).toEqual([[`${unsure} Open Learned to check.`]]);
});

it("never sends the opposite answer until the first is known", async () => {
  const send = ask().mockRejectedValueOnce(new TypeError("lost")).mockResolvedValue({ message: "Approval recorded." });
  listed([idea]);
  const first = answer(store, idea, true, said);
  void answer(store, idea, false, said);
  await first;
  await answer(store, idea, false, said);
  expect(send).toHaveBeenCalledOnce();
  await answer(store, idea, true, said);
  expect(send.mock.calls.map(([review, approve]) => [review.digest, approve])).toEqual([["shown", true], ["shown", true]]);
  expect(phase()).toBe("accepted");
  await answer(store, idea, false, said);
  expect(send).toHaveBeenCalledTimes(2);
});

it("never settles a lost answer by a refused repeat", async () => {
  ask().mockRejectedValueOnce(new TypeError("lost")).mockRejectedValue(new ApiError(409, "already decided"));
  const list = listed([idea]);
  await answer(store, idea, true, said);
  await answer(store, idea, true, said);
  expect(phase()).toBe("lost");
  expect(said).toHaveBeenLastCalledWith(`${unsure} The server said: already decided. Open Learned to check.`);
  list.mockResolvedValue([]);
  await answer(store, idea, true, said);
  expect(phase()).toBe("past");
  expect(said).toHaveBeenLastCalledWith("“first” is no longer waiting. We cannot tell whether your answer settled it.");
  // Should that list have been wrong, a refusal still proves nothing.
  list.mockResolvedValue([idea]);
  await answer(store, idea, false, said);
  expect(phase()).toBe("lost");
  expect(said).not.toHaveBeenCalledWith(expect.stringMatching(/not taken|already decided\.$/));
});

it("frees an idea that changed after a lost answer", async () => {
  ask().mockRejectedValue(new TypeError("lost"));
  const list = listed([idea]);
  await answer(store, idea, true, said);
  see(store, { rows: [newer], since: 0 }, said);
  expect(phase()).toBe("lost");
  list.mockResolvedValue([newer]);
  see(store, await readList(store), said);
  expect(phase()).toBe("past");
  expect(said).toHaveBeenLastCalledWith("“first” has changed since you answered. We cannot tell whether that answer counted. Read it again before choosing.");
});

it("says why a first answer was refused", async () => {
  ask().mockRejectedValueOnce(new ApiError(409, "changed")).mockRejectedValue(new ApiError(403, "not authorised"));
  await answer(store, idea, true, said);
  await answer(store, idea, true, said);
  expect(said.mock.calls).toEqual([["“first” has changed or was already decided."], ["Your answer on “first” was not taken. The server said: not authorised."]]);
  expect(store.get().answers).toEqual({});
});

it("gives up waiting, and still takes a reply that comes late", async () => {
  vi.useFakeTimers();
  let reply!: (value: { message: string }) => void;
  ask().mockReturnValue(new Promise(resolve => { reply = resolve; }));
  listed([idea]);
  const sent = answer(store, idea, false, said);
  await vi.advanceTimersByTimeAsync(REPLY_MS);
  expect(phase()).toBe("lost");
  reply({ message: "Proposal denied and archived." });
  await sent;
  expect(phase()).toBe("accepted");
  expect(said).toHaveBeenLastCalledWith("“first”: Proposal denied and archived.");
});

it("lets a newer try speak for an older one that fails late", async () => {
  vi.useFakeTimers();
  let fail!: (error: Error) => void;
  ask().mockReturnValueOnce(new Promise((_, reject) => { fail = reject; })).mockReturnValue(new Promise(() => {}));
  listed([idea]);
  const first = answer(store, idea, true, said);
  await vi.advanceTimersByTimeAsync(REPLY_MS);
  void answer(store, idea, true, said);
  fail(new ApiError(409, "changed"));
  await first;
  expect(phase()).toBe("sending");
});

it("tells its news on the page when that is open", async () => {
  ask().mockResolvedValue({ message: `Approval recorded. ${ACTIVE}` });
  store.set(state => ({ ...state, here: () => true }));
  await answer(store, idea, true, said);
  expect(said).not.toHaveBeenCalled();
  expect(store.get().news).toEqual({ failed: false, text: "“first”: Approval recorded. The reviewed skill is installed and active on this node. A hob with a set list of tools can only use a skill its list names." });
});

it("leaves the tool list out when the skill is not in use", async () => {
  ask().mockResolvedValue({ message: "Approval recorded, but local skill activation failed: disk full" });
  await answer(store, idea, true, said);
  expect(said.mock.calls).toEqual([["“first”: Approval recorded, but local skill activation failed: disk full"]]);
});

it("treats a name used again as another idea", async () => {
  const reused = { ...idea, digest: "second" };
  const send = ask().mockResolvedValueOnce({ message: "Proposal denied." }).mockRejectedValue(new TypeError("lost"));
  const list = listed([idea]);
  const old = await readList(store);
  await answer(store, idea, false, said);
  expect(waiting(store.get().answers, await readList(store))).toEqual([]);
  // An older list may still show an earlier version.
  expect(waiting(store.get().answers, { ...old, rows: [reused] })).toEqual([]);
  list.mockResolvedValue([reused]);
  expect(waiting(store.get().answers, await readList(store))).toEqual([reused]);
  await answer(store, reused, true, said);
  expect(send.mock.calls.map(([review]) => review.digest)).toEqual(["shown", "second"]);
  expect(phase(reused)).toBe("lost");
});

it("never doubts an answer once it is confirmed", async () => {
  vi.useFakeTimers();
  const go: ((value: { message: string }) => void)[] = [];
  ask().mockImplementation(() => new Promise(resolve => { go.push(resolve); }));
  listed([idea]);
  void answer(store, idea, true, said);
  await vi.advanceTimersByTimeAsync(REPLY_MS);
  void answer(store, idea, true, said);
  go[0]({ message: "Approval recorded." });
  await vi.advanceTimersByTimeAsync(REPLY_MS);
  expect(phase()).toBe("accepted");
  expect(said).toHaveBeenLastCalledWith("“first”: Approval recorded.");
});

it("offers both choices once a lost answer is checked and still waiting", async () => {
  const send = ask().mockRejectedValue(new TypeError("lost"));
  listed([idea]);
  const old = await readList(store);
  await answer(store, idea, true, said);
  see(store, old, said, idea.id);
  await answer(store, idea, false, said);
  expect(send).toHaveBeenCalledOnce();
  see(store, await readList(store), said, idea.id);
  expect(said).toHaveBeenLastCalledWith("“first” is still waiting, so you can choose again.");
  await answer(store, idea, false, said);
  expect(send).toHaveBeenCalledTimes(2);
  // The new answer is unknown too, so it holds in turn.
  await answer(store, idea, true, said);
  expect(send).toHaveBeenCalledTimes(2);
});
