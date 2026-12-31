import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api, ApiError, type LearnedReview } from "../api";
import { REPLY_MS } from "./decisions";
import { kept } from "./kept";
import { answer, noAnswers, see, type LearnedState } from "./learnedAnswers";

const idea = { id: "skill:first", name: "first", revision: "7", digest: "shown" } as LearnedReview;
const newer = { ...idea, revision: "8", digest: "newer" };
const unsure = "We could not confirm your answer on “first”. It may still go through.";
const said = vi.fn();
const ask = () => vi.spyOn(api, "decideLearnedReview");
const listed = (rows: LearnedReview[]) => vi.spyOn(api, "learnedReviews").mockResolvedValue(rows);
let store = kept<LearnedState>(noAnswers);
const phase = () => store.get().answers[idea.id]?.phase;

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
  void answer(store, newer, false, said);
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
  expect(phase()).toBeUndefined();
  expect(said).toHaveBeenLastCalledWith("“first” is no longer waiting. We cannot tell whether your answer settled it.");
});

it("frees an idea that changed after a lost answer", async () => {
  ask().mockRejectedValue(new TypeError("lost"));
  listed([idea]);
  await answer(store, idea, true, said);
  see(store, [newer], said);
  expect(phase()).toBeUndefined();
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
  ask().mockResolvedValue({ message: "Approval recorded." });
  store.set(state => ({ ...state, here: () => true }));
  await answer(store, idea, true, said);
  expect(said).not.toHaveBeenCalled();
  expect(store.get().news).toEqual({ failed: false, text: "“first”: Approval recorded. A hob with a set list of tools can only use a skill its list names." });
});
