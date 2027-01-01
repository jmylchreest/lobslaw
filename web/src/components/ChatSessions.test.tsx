import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, type ChatTurn } from "../api";
import { CONTINUE_INTERRUPTED, ChatSessionsProvider, acknowledgePrompt, retryableDiscoveryError, sendRefused, contextForMessages, mergeHistory, queuePosition, supersededTurn, classifyResume, useBotChat, type ChatMessage } from "./ChatSessions";

// Static rendering discards state updates, so the provider's single useState is
// captured here: every setSessions updater lands on hooks.sessions for the tests
// to read. The provider renders before Probe, which uses no hooks of its own.
const hooks = vi.hoisted(() => ({ effects: [] as (() => void | (() => void))[], notify: vi.fn(), accept: vi.fn(), sessions: {} as Record<string, { interrupted: boolean }> }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useEffect: (effect: () => void | (() => void)) => { hooks.effects.push(effect); },
  useState: (initial: unknown) => {
    hooks.sessions = initial as Record<string, { interrupted: boolean }>;
    return [hooks.sessions, (update: unknown) => {
      hooks.sessions = typeof update === "function"
        ? (update as (previous: Record<string, { interrupted: boolean }>) => Record<string, { interrupted: boolean }>)(hooks.sessions)
        : update as Record<string, { interrupted: boolean }>;
    }];
  },
}));
vi.mock("./Motion", () => ({ useFeedback: () => hooks.notify }));
vi.mock("./Uploads", () => ({ useUploadAcceptance: () => hooks.accept }));

beforeEach(() => {
  hooks.effects = [];
  hooks.notify.mockReset();
  const events = new EventTarget();
  vi.stubGlobal("window", { location: { pathname: "/" }, dispatchEvent: events.dispatchEvent.bind(events), setTimeout });
  vi.stubGlobal("document", { visibilityState: "visible" });
  vi.spyOn(api, "latestChatTurn").mockResolvedValue({ turn: null });
});
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

function conversation(bot: string) {
  let chat!: ReturnType<typeof useBotChat>;
  function Probe() { chat = useBotChat(bot); return null; }
  renderToStaticMarkup(<ChatSessionsProvider><Probe /></ChatSessionsProvider>);
  const cleanups = hooks.effects.map(effect => effect());
  return { chat, show: () => chat.showsReplies({} as HTMLElement), unmount: () => cleanups.forEach(cleanup => cleanup?.()) };
}

const completed = { id: "turn", bot_id: "bracken", state: "completed", event: "reply", message: "Hello", data: { text: "Done" }, created_at: "2026-12-06T12:00:00Z", updated_at: "2026-12-06T12:00:01Z" } as ChatTurn;

describe("reply notifications", () => {
  it.each(["/", "/bots/bracken", "/bots/bracken?report=report"])("suppresses a reply in the visible conversation at %s", async path => {
    window.location.pathname = path.split("?")[0];
    const { chat, show } = conversation("bracken");
    show();
    vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
    await chat.send("bracken", "Hello", "Bracken");
    expect(hooks.notify).not.toHaveBeenCalled();
  });

  it("notifies while the conversation is still loading and shows no thread", async () => {
    const { chat } = conversation("bracken");
    vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
    await chat.send("bracken", "Hello", "Bracken");
    expect(hooks.notify).toHaveBeenCalledExactlyOnceWith("Bracken replied");
  });

  it("notifies for the open conversation when the tab is hidden", async () => {
    const { chat, show } = conversation("bracken");
    show();
    window.location.pathname = "/bots/bracken";
    vi.stubGlobal("document", { visibilityState: "hidden" });
    vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
    await chat.send("bracken", "Hello", "Bracken");
    expect(hooks.notify).toHaveBeenCalledExactlyOnceWith("Bracken replied");
  });

  it("notifies for another conversation and after leaving the chat", async () => {
    const { chat, show } = conversation("fern");
    const leave = show();
    vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
    await chat.send("bracken", "Hello", "Bracken");
    expect(hooks.notify).toHaveBeenCalledExactlyOnceWith("Bracken replied");
    hooks.notify.mockClear();
    leave?.();
    await chat.send("fern", "Hello", "Fern");
    expect(hooks.notify).toHaveBeenCalledExactlyOnceWith("Fern replied");
  });

  it("keeps recovered completions silent", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: completed });
    await chat.recover("bracken", "Bracken");
    expect(hooks.notify).not.toHaveBeenCalled();
  });
});

// Recovery targets a bot other than the one the probe opens: opening a
// conversation marks it discovered, and recovery skips discovered bots.
describe("interrupted turns", () => {
  const stopped = (state: ChatTurn["state"], id: string) => ({ ...completed, id, state, event: "error" as const });

  it("marks a recovered interrupted turn as continuable", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: stopped("interrupted", "turn-i") });
    await chat.recover("bracken", "Bracken");
    expect(hooks.sessions.bracken?.interrupted).toBe(true);
  });

  it.each(["failed", "cancelled"] as const)("marks a %s turn as an ordinary failure", async state => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: stopped(state, `turn-${state}`) });
    await chat.recover("bracken", "Bracken");
    expect(hooks.sessions.bracken?.interrupted).toBe(false);
  });

  it("clears the flag when a new send begins", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: stopped("interrupted", "turn-i") });
    await chat.recover("bracken", "Bracken");
    expect(hooks.sessions.bracken?.interrupted).toBe(true);
    let admit!: (turn: ChatTurn) => void;
    vi.spyOn(api, "createChatTurn").mockReturnValue(new Promise(resolve => { admit = resolve; }));
    const sending = chat.send("bracken", "carry on", "Bracken");
    expect(hooks.sessions.bracken?.interrupted).toBe(false);
    admit(completed);
    await sending;
  });

  it("keeps unsent composer text when continuing", async () => {
    const { chat } = conversation("fern");
    chat.draft("bracken", "half-written");
    vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
    await chat.send("bracken", CONTINUE_INTERRUPTED, "Bracken", [], [], undefined, undefined, true);
    expect(api.createChatTurn).toHaveBeenCalledOnce();
    expect((hooks.sessions.bracken as unknown as { draft: string }).draft).toBe("half-written");
    chat.draft("bracken", "typed");
    await chat.send("bracken", "typed", "Bracken");
    expect((hooks.sessions.bracken as unknown as { draft: string }).draft).toBe("");
  });
});

describe("resumable turns", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    window.setTimeout = setTimeout;
    window.clearTimeout = clearTimeout;
    // Native timeout signals use real time, so keep their cancellation semantics under the fake clock.
    vi.spyOn(AbortSignal, "timeout").mockImplementation(ms => {
      const controller = new AbortController();
      setTimeout(() => controller.abort(new DOMException("Timed out", "TimeoutError")), ms);
      return controller.signal;
    });
  });
  const finishChecks = async (resuming: Promise<void>) => {
    // Exhaust the five backoffs so an unchanged or missing snapshot cannot end recovery early.
    await vi.advanceTimersByTimeAsync(37_200);
    await resuming;
  };
  const interrupted = (overrides: Partial<ChatTurn> = {}): ChatTurn =>
    ({ ...completed, id: "turn-i", state: "interrupted", event: "error", checkpoint_available: true, ...overrides });
  const session = (bot: string) => hooks.sessions[bot] as unknown as
    { busy: boolean; error: Error | null; resumable: boolean; notice: string; messages: ChatMessage[] };

  it("marks a checkpointed interrupted turn resumable, an uncertain one is not", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    expect(session("bracken").resumable).toBe(true);
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted({ id: "turn-u", checkpoint_uncertain: true }) });
    await chat.recover("bracken-2", "Bracken");
    expect(session("bracken-2").resumable).toBe(false);
  });

  it("resumes an interrupted turn once and follows it to completion", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    expect(session("bracken").resumable).toBe(true);
    const resume = vi.spyOn(api, "resumeChatTurn").mockResolvedValue({ ...interrupted(), state: "running", event: "working", updated_at: "2026-12-06T12:01:00Z" });
    vi.spyOn(api, "chatTurn").mockResolvedValue({ ...completed, id: "turn-i" });
    const resuming = chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(1200);
    await resuming;
    expect(resume).toHaveBeenCalledExactlyOnceWith("turn-i");
    const after = session("bracken");
    expect(after.busy).toBe(false);
    expect(after.error).toBeNull();
    expect(after.resumable).toBe(false);
    expect(after.messages.filter(m => m.from === "me")).toHaveLength(1);
    expect(after.messages.at(-1)).toMatchObject({ id: "reply-turn-i", from: "bot", text: "Done" });
  });

  it("adopts a successful same-id resume even at the cached timestamp", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockResolvedValue({ ...completed, id: "turn-i" });
    await chat.resume("bracken", "Bracken");
    expect(session("bracken").messages.at(-1)?.text).toBe("Done");
  });

  it("stops a resumed turn when Stop was pressed while the resume was pending", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const running = { ...interrupted(), state: "running", event: "working", updated_at: "2026-12-06T12:01:00Z" } as const;
    let answer!: (turn: ChatTurn) => void;
    vi.spyOn(api, "resumeChatTurn").mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    vi.spyOn(api, "chatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    expect(stop).not.toHaveBeenCalled();
    answer(running);
    await vi.advanceTimersByTimeAsync(1200);
    await resuming;
    expect(stop).toHaveBeenCalledExactlyOnceWith("turn-i");
  });

  it.each([false, true])("watches a lost resume response with an in-flight Stop of %s", async shouldStop => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const running = { ...interrupted(), state: "running", event: "working", updated_at: "2026-12-06T12:01:00Z" } as const;
    let lose!: (error: Error) => void;
    vi.spyOn(api, "resumeChatTurn").mockReturnValue(new Promise((_, reject) => { lose = reject; }));
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    vi.spyOn(api, "chatTurn").mockResolvedValueOnce(running).mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    const resuming = chat.resume("bracken", "Bracken");
    if (shouldStop) chat.stop("bracken");
    lose(new TypeError("Failed to fetch"));
    await vi.advanceTimersByTimeAsync(1200);
    await resuming;
    expect(api.chatTurn).toHaveBeenCalledWith("turn-i", expect.any(AbortSignal));
    expect(api.chatTurn).toHaveBeenCalledTimes(shouldStop ? 1 : 2);
    expect(stop).toHaveBeenCalledTimes(shouldStop ? 1 : 0);
  });

  it("reads back a resume answered by a proxy 504 and keeps a pending Stop", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const running = { ...interrupted(), state: "running", event: "working", updated_at: "2026-12-06T12:01:00Z" } as const;
    let lose!: (error: Error) => void;
    const post = vi.spyOn(api, "resumeChatTurn").mockReturnValue(new Promise((_, reject) => { lose = reject; }));
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    vi.spyOn(api, "chatTurn").mockResolvedValueOnce(running).mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    lose(new ApiError(504, "Gateway Timeout"));
    await vi.advanceTimersByTimeAsync(1200);
    await resuming;
    expect(post).toHaveBeenCalledOnce();
    expect(api.chatTurn).toHaveBeenCalledWith("turn-i", expect.any(AbortSignal));
    expect(stop).toHaveBeenCalledExactlyOnceWith("turn-i");
  });

  it("shows a finished resume found by discovery after both responses were lost", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.spyOn(api, "chatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: { ...completed, id: "turn-i", data: { text: "Finished." }, updated_at: "2026-12-06T12:02:00Z" } });
    await finishChecks(chat.resume("bracken", "Bracken"));
    await vi.waitFor(() => expect(session("bracken").messages.some(m => m.from === "bot" && m.text === "Finished.")).toBe(true));
    expect(session("bracken").error).toBeNull();
  });

  it("shows a resume that was interrupted again before it was seen", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted({ updated_at: "2026-12-06T12:03:00Z" }));
    await chat.resume("bracken", "Bracken");
    await vi.waitFor(() => expect(session("bracken").resumable).toBe(true));
  });

  it("does not adopt a stale snapshot of an unconfirmed resume", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.spyOn(api, "chatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    const stale = { ...interrupted(), state: "running", event: "working", updated_at: "2026-12-06T11:59:00Z" } as const;
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: stale });
    const stop = vi.spyOn(api, "stopChatTurn");
    await finishChecks(chat.resume("bracken", "Bracken"));
    chat.stop("bracken");
    await vi.advanceTimersByTimeAsync(5000);
    expect(stop).not.toHaveBeenCalled();
    expect(session("bracken").busy).toBe(false);
  });

  it.each(["running", "completed", "interrupted"] as const)("ignores a stale %s read-back even with an in-flight Stop", async state => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    let lose!: (error: Error) => void;
    vi.spyOn(api, "resumeChatTurn").mockReturnValue(new Promise((_, reject) => { lose = reject; }));
    const stale = interrupted({ state, data: { text: "Stale reply." }, updated_at: "2026-12-06T11:59:00Z" });
    vi.spyOn(api, "chatTurn").mockResolvedValue(stale);
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: stale });
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue(interrupted({ state: "cancelled" }));
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    lose(new ApiError(504, "Gateway Timeout"));
    await finishChecks(resuming);
    expect(session("bracken").busy).toBe(false);
    expect(session("bracken").resumable).toBe(false);
    expect(session("bracken").messages.some(m => m.text === "Stale reply.")).toBe(false);
    expect(stop).not.toHaveBeenCalled();
  });

  it("stops a new message sent while an earlier resume was unconfirmed", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    await finishChecks(chat.resume("bracken", "Bracken"));
    const running = { ...completed, id: "next", state: "running", event: "working", created_at: "2026-12-06T12:05:00Z", updated_at: "2026-12-06T12:05:00Z" } as const;
    let admit!: (turn: ChatTurn) => void;
    vi.spyOn(api, "createChatTurn").mockReturnValue(new Promise(resolve => { admit = resolve; }));
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    vi.mocked(api.chatTurn).mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    const sending = chat.send("bracken", "again", "Bracken");
    admit(running);
    await vi.waitFor(() => expect(session("bracken").busy).toBe(true));
    chat.stop("bracken");
    expect(stop).toHaveBeenCalledExactlyOnceWith("next");
    await sending;
  });

  it("offers Resume after bounded checks keep reading the unchanged checkpoint", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    const resuming = chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    for (let check = 1; check < 6; check++) {
      expect(session("bracken").busy).toBe(true);
      expect(session("bracken").resumable).toBe(false);
      await vi.advanceTimersByTimeAsync(1200 * 2 ** (check - 1) - 1);
      expect(read).toHaveBeenCalledTimes(check);
      await vi.advanceTimersByTimeAsync(1);
    }
    await resuming;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(session("bracken").resumable).toBe(true);
    expect(post).toHaveBeenCalledOnce();
    expect(read).toHaveBeenCalledTimes(6);
    expect(read.mock.calls.every(([id]) => id === "turn-i")).toBe(true);
  });

  it.each(["failed", "stale"])("keeps the last usable checkpoint when later checks are %s", async result => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValueOnce(interrupted());
    if (result === "failed") read.mockRejectedValue(new TypeError("Failed to fetch"));
    else read.mockResolvedValue(interrupted({ state: "completed", data: { text: "Stale reply." }, updated_at: "2026-12-06T11:59:00Z" }));
    await finishChecks(chat.resume("bracken", "Bracken"));
    expect(read).toHaveBeenCalledTimes(6);
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
    expect(session("bracken").busy).toBe(false);
    expect(session("bracken").resumable).toBe(true);
    expect(session("bracken").messages.some(m => m.from === "bot")).toBe(false);
  });

  it.each(["completed", "failed", "interrupted", "unchanged", "stale"] as const)("reconciles %s discovery after a 504 and failed read-back", async state => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    vi.spyOn(api, "chatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.mocked(api.latestChatTurn).mockRejectedValue(new ApiError(503, "Service Unavailable"));
    await finishChecks(chat.resume("bracken", "Bracken"));
    await vi.advanceTimersByTimeAsync(0);
    expect(session("bracken").resumable).toBe(false);
    expect(session("bracken").error?.message).toBe("Couldn't confirm the resume. Check the conversation before trying again.");
    const stop = vi.spyOn(api, "stopChatTurn");
    chat.stop("bracken");
    expect(stop).not.toHaveBeenCalled();
    const turn = state === "unchanged" ? interrupted() : interrupted({
      state: state === "stale" ? "running" : state,
      event: state === "completed" ? "reply" : state === "stale" ? "working" : "error",
      data: { text: "Finished.", message: "Changed after resume." },
      updated_at: state === "stale" ? "2026-12-06T11:59:00Z" : "2026-12-06T12:02:00Z",
    });
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn });
    const recovering = chat.recover("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(session("bracken").busy).toBe(false);
    await recovering;
    expect(session("bracken").resumable).toBe(state === "unchanged" || state === "interrupted");
    expect(session("bracken").messages.some(m => m.from === "bot" && m.text === "Finished.")).toBe(state === "completed");
    if (state === "failed" || state === "interrupted") expect(session("bracken").error?.message).toBe("Changed after resume.");
    chat.stop("bracken");
    expect(stop).not.toHaveBeenCalled();
    expect(post).toHaveBeenCalledOnce();
  });

  it("ignores Stop after reconciliation until a running reply is shown", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    vi.spyOn(api, "chatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.mocked(api.latestChatTurn).mockRejectedValue(new ApiError(503, "Service Unavailable"));
    await finishChecks(chat.resume("bracken", "Bracken"));
    chat.stop("bracken");
    const running = interrupted({ state: "running", event: "working", updated_at: "2026-12-06T12:02:00Z" });
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: running });
    const recovering = chat.recover("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(stop).not.toHaveBeenCalled();
    expect(session("bracken").busy).toBe(true);
    chat.stop("bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(stop).toHaveBeenCalledExactlyOnceWith("turn-i");
    unmount();
    await recovering;
  });

  it("keeps a later definite refusal over an earlier unconfirmed resume", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValueOnce(new ApiError(504, "Gateway Timeout"));
    vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    await finishChecks(chat.resume("bracken", "Bracken"));
    expect(session("bracken").resumable).toBe(true);
    post.mockRejectedValueOnce(new ApiError(409, "The attached files are no longer available. Send the message again."));
    await chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(5000);
    expect(api.chatTurn).toHaveBeenCalledTimes(7);
    expect(post).toHaveBeenCalledTimes(2);
    expect(session("bracken").resumable).toBe(false);
    expect(session("bracken").error?.message).toContain("no longer available");
  });

  it.each(["completed", "unchanged"] as const)("refreshes a second-tab 409 after a 504 with the %s snapshot", async state => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValueOnce(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    await finishChecks(chat.resume("bracken", "Bracken"));
    expect(session("bracken").resumable).toBe(true);
    expect(session("bracken").messages.some(m => m.from === "bot")).toBe(false);
    read.mockClear();
    const done = interrupted({ state: "completed", event: "reply", data: { text: "Finished in another tab." }, updated_at: "2026-12-06T12:02:00Z" });
    read.mockResolvedValue(state === "completed" ? done : interrupted());
    post.mockRejectedValueOnce(new ApiError(409, "This reply is not interrupted."));
    await chat.resume("bracken", "Bracken");
    expect(post).toHaveBeenCalledTimes(2);
    expect(session("bracken").busy).toBe(false);
    expect(session("bracken").resumable).toBe(false);
    if (state === "completed") {
      expect(session("bracken").messages.at(-1)).toMatchObject({ id: "reply-turn-i", from: "bot", text: "Finished in another tab." });
      expect(session("bracken").error).toBeNull();
    } else {
      expect(session("bracken").messages.some(m => m.from === "bot")).toBe(false);
      expect(session("bracken").error?.message).toBe("This reply is not interrupted.");
    }
    expect(read).toHaveBeenCalledExactlyOnceWith("turn-i", expect.any(AbortSignal));
  });

  it("finds a late claim after a 504 and an unchanged first read without re-posting", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValueOnce(interrupted())
      .mockResolvedValue(interrupted({ state: "completed", event: "reply", data: { text: "Late reply." }, updated_at: "2026-12-06T12:02:00Z" }));
    const resuming = chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(read).toHaveBeenCalledExactlyOnceWith("turn-i", expect.any(AbortSignal));
    expect.soft(session("bracken").busy).toBe(true);
    expect.soft(session("bracken").resumable).toBe(false);
    await vi.advanceTimersByTimeAsync(1199);
    expect(read).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(1);
    await resuming;
    expect(session("bracken").messages.at(-1)).toMatchObject({ from: "bot", text: "Late reply." });
    expect(session("bracken").error).toBeNull();
    expect(read).toHaveBeenCalledTimes(2);
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
  });

  it.each([false, true])("keeps Stop pressed before a 504 when all checks fail: %s", async allFail => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    let lose!: (error: Error) => void;
    const post = vi.spyOn(api, "resumeChatTurn").mockReturnValue(new Promise((_, reject) => { lose = reject; }));
    const running = interrupted({ state: "running", event: "working", updated_at: "2026-12-06T12:02:00Z" });
    const cancelled = { ...running, state: "cancelled", event: "error" } as const;
    const read = vi.spyOn(api, "chatTurn").mockRejectedValueOnce(new TypeError("Failed to fetch"));
    if (allFail) read.mockRejectedValue(new TypeError("Failed to fetch"));
    else read.mockResolvedValueOnce(running).mockResolvedValue(cancelled);
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue(cancelled);
    // The old path hands this claim to discovery after losing the pending Stop.
    if (allFail) vi.mocked(api.latestChatTurn).mockRejectedValue(new ApiError(503, "Service Unavailable"));
    else vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: running });
    const resuming = chat.resume("bracken", "Bracken");
    expect(session("bracken").busy).toBe(true);
    chat.stop("bracken");
    expect(stop).not.toHaveBeenCalled();
    lose(new ApiError(504, "Gateway Timeout"));
    await vi.advanceTimersByTimeAsync(0);
    expect(read).toHaveBeenCalledExactlyOnceWith("turn-i", expect.any(AbortSignal));
    expect(stop).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(allFail ? 37_200 : 1200);
    await resuming;
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
    if (allFail) {
      expect(stop).not.toHaveBeenCalled();
      expect(session("bracken").notice).toContain("Stop wasn't applied");
      expect(read).toHaveBeenCalledTimes(6);
      expect(session("bracken").resumable).toBe(false);
      expect(api.latestChatTurn).toHaveBeenCalledTimes(3);
    } else {
      expect(stop).toHaveBeenCalledExactlyOnceWith("turn-i");
      expect(read).toHaveBeenCalledTimes(2);
    }
    expect(session("bracken").busy).toBe(false);
  });

  it("stops resume checks when unmounted during the backoff", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    const resuming = chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(read).toHaveBeenCalledExactlyOnceWith("turn-i", expect.any(AbortSignal));
    const before = session("bracken");
    unmount();
    await vi.advanceTimersByTimeAsync(60_000);
    await resuming;
    expect(read).toHaveBeenCalledOnce();
    expect(post).toHaveBeenCalledOnce();
    expect(api.latestChatTurn).toHaveBeenCalledTimes(2);
    expect(session("bracken")).toBe(before);
  });

  it("reads back a resume answered by a proxy 408", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(408, "Request Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValue({ ...completed, id: "turn-i", data: { text: "Finished." }, updated_at: "2026-12-06T12:02:00Z" });
    await chat.resume("bracken", "Bracken");
    expect(read).toHaveBeenCalledWith("turn-i", expect.any(AbortSignal));
    expect(session("bracken").messages.some(m => m.from === "bot" && m.text === "Finished.")).toBe(true);
  });

  it.each([new TypeError("Failed to fetch"), new ApiError(504, "Gateway Timeout")])("shows a committed resume that finished after %s", async error => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const done = { ...completed, id: "turn-i", data: { text: "Finished." }, updated_at: "2026-12-06T12:02:00Z" };
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(error);
    vi.spyOn(api, "chatTurn").mockResolvedValue(done);
    await chat.resume("bracken", "Bracken");
    const after = session("bracken");
    expect(after.busy).toBe(false);
    expect(after.error).toBeNull();
    expect(after.messages.some(m => m.from === "bot" && m.text === "Finished.")).toBe(true);
  });

  it("shows the refusal and stays idle when resume is refused", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(409, "This reply has no checkpoint to resume from."));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    await chat.resume("bracken", "Bracken");
    expect(read).toHaveBeenCalledExactlyOnceWith("turn-i", expect.any(AbortSignal));
    const after = session("bracken");
    expect(after.busy).toBe(false);
    expect(after.resumable).toBe(false);
    expect(after.error?.message).toBe("This reply has no checkpoint to resume from.");
  });
  const running = () => interrupted({ state: "running", event: "working", updated_at: "2026-12-06T12:02:00Z" });
  const done = () => interrupted({ state: "completed", event: "reply", data: { text: "Finished." }, updated_at: "2026-12-06T12:02:00Z" });
  const cancelled = () => ({ ...running(), state: "cancelled", event: "error" } as const);
  const stalledRead = (_id: string, signal?: AbortSignal) => new Promise<ChatTurn>((_, reject) => {
    signal?.addEventListener("abort", () => reject(signal.reason), { once: true });
  });
  const expiredAttachments = "The attached files are no longer available. Send the message again.";

  it("a failed read-back can undo a definite refusal", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(409, expiredAttachments));
    vi.spyOn(api, "chatTurn").mockRejectedValue(new ApiError(503, "Service Unavailable"));
    await chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(session("bracken").resumable).toBe(false);
    expect(session("bracken").error?.message).toBe(expiredAttachments);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(3);
    // Retaining a refusal must still allow a later claim from another tab.
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: done() });
    await chat.recover("bracken", "Bracken");
    expect(session("bracken").messages.at(-1)?.text).toBe("Finished.");
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
    unmount();
  });

  it("the backoff does not bound a stalled GET", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockImplementation(stalledRead);
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: done() });
    let finished = false;
    const resuming = chat.resume("bracken", "Bracken").then(() => { finished = true; });
    await vi.advanceTimersByTimeAsync(40_000);
    expect.soft(finished).toBe(true);
    expect.soft(session("bracken").busy).toBe(false);
    expect.soft(session("bracken").messages.at(-1)?.text).toBe("Finished.");
    await vi.advanceTimersByTimeAsync(80_000);
    expect.soft(session("bracken").busy).toBe(false);
    expect.soft(api.latestChatTurn).toHaveBeenCalledTimes(3);
    expect.soft(read.mock.calls[0]?.[1]?.aborted).toBe(true);
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
    unmount();
    if (finished) await resuming;
  });

  it("one early unchanged read can still silently discard Stop", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    let lose!: (error: Error) => void;
    const post = vi.spyOn(api, "resumeChatTurn").mockReturnValue(new Promise((_, reject) => { lose = reject; }));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValueOnce(interrupted())
      .mockRejectedValue(new ApiError(503, "Service Unavailable"));
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue(cancelled());
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: running() });
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    lose(new ApiError(504, "Gateway Timeout"));
    await vi.advanceTimersByTimeAsync(37_199);
    expect.soft(session("bracken").notice).toContain("Stop will apply if the reply resumes");
    expect(session("bracken").error?.message).toBe(session("bracken").notice);
    await vi.advanceTimersByTimeAsync(1);
    await resuming;
    expect(read).toHaveBeenCalledTimes(6);
    await vi.advanceTimersByTimeAsync(0);
    // Discovery shows the running reply but must keep saying Stop was not sent.
    expect(session("bracken").busy).toBe(true);
    expect(session("bracken").error?.message).toContain("Stop wasn't applied");
    expect(session("bracken").notice).toBe(session("bracken").error?.message);
    // Later progress of the same reply keeps the warning until the user presses Stop.
    read.mockResolvedValue({ ...running(), updated_at: "2026-12-06T12:09:00Z" });
    await vi.advanceTimersByTimeAsync(1200);
    expect(read).toHaveBeenCalledTimes(7);
    expect(session("bracken").error?.message).toContain("Stop wasn't applied");
    expect(stop).not.toHaveBeenCalled();
    chat.stop("bracken");
    expect(stop).toHaveBeenCalledExactlyOnceWith("turn-i");
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
    unmount();
  });

  it("shows a finished reply stamped before the interruption after the unsent-Stop warning", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn").mockResolvedValueOnce(interrupted())
      .mockRejectedValue(new ApiError(503, "Service Unavailable"));
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: running() });
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    await finishChecks(resuming);
    await vi.advanceTimersByTimeAsync(0);
    expect(session("bracken").error?.message).toContain("Stop wasn't applied");
    // The gateway clock stepped back before it wrote the final reply.
    read.mockResolvedValue({ ...completed, id: "turn-i", updated_at: "2026-12-06T11:59:00Z" });
    await vi.advanceTimersByTimeAsync(1200);
    expect(session("bracken").busy).toBe(false);
    expect(session("bracken").error).toBeNull();
    expect(session("bracken").messages.at(-1)?.text).toBe("Done");
    unmount();
  });

  it("follows an acknowledged resume stamped before the cached interruption", async () => {
    const { chat } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted({ updated_at: "2026-12-06T12:05:00Z" }) });
    await chat.recover("bracken", "Bracken");
    // The gateway clock stepped back: the claim is older than the copy on screen.
    vi.spyOn(api, "resumeChatTurn").mockResolvedValue({ ...interrupted(), state: "running", event: "working", updated_at: "2026-12-06T12:01:00Z" });
    const read = vi.spyOn(api, "chatTurn").mockResolvedValue({ ...completed, id: "turn-i", updated_at: "2026-12-06T12:02:00Z" });
    const resuming = chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(1200);
    await resuming;
    expect(read).toHaveBeenCalled();
    expect(session("bracken").busy).toBe(false);
    expect(session("bracken").messages.at(-1)?.text).toBe("Done");
  });

  it("aborts an exact read on unmount without any further API calls", async () => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.fn((_path: string, init?: RequestInit) => stalledRead("turn-i", init?.signal ?? undefined));
    vi.stubGlobal("fetch", read);
    const resuming = chat.resume("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    const before = session("bracken");
    unmount();
    expect(read.mock.calls[0][1]?.signal?.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(120_000);
    await resuming;
    expect(read).toHaveBeenCalledOnce();
    expect(post).toHaveBeenCalledOnce();
    expect(api.latestChatTurn).toHaveBeenCalledTimes(2);
    expect(session("bracken")).toBe(before);
  });

  it.each(["running", "waiting"] as const)("never stops a phone's later %s resume after reconciliation", async state => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue(cancelled());
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    await finishChecks(resuming);
    expect(session("bracken").error?.message).toContain("Stop wasn't applied");
    expect(session("bracken").notice).toBe(session("bracken").error?.message);
    await vi.advanceTimersByTimeAsync(3_600_000);
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: { ...running(), state } });
    const recovering = chat.recover("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(session("bracken").busy).toBe(true);
    expect(stop).not.toHaveBeenCalled();
    expect(post).toHaveBeenCalledOnce();
    unmount();
    await recovering;
  });

  it.each([false, true])("shows undelivered Stop visibly after failed reads: %s", async failed => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    const read = vi.spyOn(api, "chatTurn");
    if (failed) read.mockRejectedValue(new TypeError("Failed to fetch"));
    else read.mockResolvedValue(interrupted());
    vi.mocked(api.latestChatTurn).mockRejectedValue(new ApiError(503, "Service Unavailable"));
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    expect(session("bracken").error?.message).toBe("Stop will apply if the reply resumes.");
    await finishChecks(resuming);
    expect(session("bracken").error?.message).toBe("Couldn't confirm the resume, so Stop wasn't applied. Press Stop again if the reply is running.");
    expect(session("bracken").notice).toBe(session("bracken").error?.message);
    unmount();
  });

  it.each([false, true])("keeps Resume available after 429 and unchanged discovery, failed read: %s", async failed => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const message = "a reply is already running for this conversation";
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(429, message));
    const read = vi.spyOn(api, "chatTurn");
    if (failed) read.mockRejectedValue(new TypeError("Failed to fetch"));
    else read.mockResolvedValue(interrupted());
    await chat.resume("bracken", "Bracken");
    expect(session("bracken").error?.message).toBe(message);
    expect(session("bracken").resumable).toBe(true);
    await vi.advanceTimersByTimeAsync(0);
    await chat.recover("bracken", "Bracken");
    expect(session("bracken").resumable).toBe(true);
    expect(session("bracken").error?.message).toBe(message);
    expect(read).toHaveBeenCalledOnce();
    expect(post).toHaveBeenCalledOnce();
    unmount();
  });

  it.each(["newer", "other", "send", "resume"] as const)("clears the previous Stop intent after %s", async resolution => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const post = vi.spyOn(api, "resumeChatTurn").mockRejectedValue(new ApiError(504, "Gateway Timeout"));
    vi.spyOn(api, "chatTurn").mockResolvedValue(interrupted());
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue(cancelled());
    const resuming = chat.resume("bracken", "Bracken");
    chat.stop("bracken");
    await finishChecks(resuming);
    if (resolution === "newer" || resolution === "other") {
      vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted({
        id: resolution === "other" ? "other" : "turn-i", order: 2, updated_at: "2026-12-06T12:03:00Z",
      }) });
      await chat.recover("bracken", "Bracken");
      expect(session("bracken").notice).not.toContain("Stop will apply");
    }
    if (resolution === "send") {
      vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
      await chat.send("bracken", "New message", "Bracken");
    } else {
      post.mockResolvedValue(running());
      vi.mocked(api.chatTurn).mockResolvedValue(done());
      const next = chat.resume("bracken", "Bracken");
      await vi.advanceTimersByTimeAsync(1200);
      await next;
    }
    expect(stop).not.toHaveBeenCalled();
    unmount();
  });

  it("aborts a stalled discovery read on unmount", async () => {
    const { chat, unmount } = conversation("fern");
    await vi.advanceTimersByTimeAsync(0);
    let signal!: AbortSignal;
    vi.mocked(api.latestChatTurn).mockImplementation((_bot, _session, readSignal) => {
      signal = readSignal!;
      return new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }));
    });
    const recovering = chat.recover("bracken", "Bracken");
    unmount();
    expect(signal.aborted).toBe(true);
    await recovering;
    const calls = vi.mocked(api.latestChatTurn).mock.calls.length;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(calls);
  });

  const scenarios = ["success", "expired", "not-interrupted", "lost"].flatMap(post =>
    ["running", "completed", "unchanged", "older", "fails", "stalls"].flatMap(read =>
      ["none", "before", "during"].flatMap(stop =>
        ["running", "completed", "unchanged", "fails"].map(discovery => ({ post, read, stop, discovery })))));
  it.each(scenarios)("scenario $post / $read / Stop $stop / discovery $discovery", async scenario => {
    const { chat, unmount } = conversation("fern");
    vi.mocked(api.latestChatTurn).mockResolvedValue({ turn: interrupted() });
    await chat.recover("bracken", "Bracken");
    const refused = scenario.post === "expired" || scenario.post === "not-interrupted";
    const refusal = scenario.post === "expired" ? expiredAttachments : "This reply is not interrupted.";
    let answer!: () => void;
    const post = vi.spyOn(api, "resumeChatTurn").mockImplementation(() => new Promise((resolve, reject) => {
      answer = () => scenario.post === "success" ? resolve(done())
        : reject(new ApiError(refused ? 409 : 504, refused ? refusal : "Gateway Timeout"));
    }));
    const snapshot = (kind: string) => kind === "running" ? running() : kind === "completed" ? done()
      : kind === "older" ? interrupted({ updated_at: "2026-12-06T11:59:00Z" }) : interrupted();
    let release!: () => void;
    let polling = false;
    let first = true;
    vi.spyOn(api, "chatTurn").mockImplementation((id, signal) => {
      if (polling && scenario.discovery === "running") return Promise.resolve(running());
      const result = () => scenario.read === "fails" ? Promise.reject(new ApiError(503, "Service Unavailable"))
        : scenario.read === "stalls" ? stalledRead(id, signal) : Promise.resolve(snapshot(scenario.read));
      if (first && scenario.stop === "during") {
        first = false;
        return new Promise<ChatTurn>((resolve, reject) => { release = () => { void result().then(resolve, reject); }; });
      }
      return result();
    });
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue(cancelled());
    if (scenario.discovery === "fails") vi.mocked(api.latestChatTurn).mockRejectedValue(new ApiError(503, "Service Unavailable"));
    else vi.mocked(api.latestChatTurn).mockImplementation(async () => {
      polling = true;
      return { turn: snapshot(scenario.discovery) };
    });
    const resuming = chat.resume("bracken", "Bracken");
    if (scenario.stop === "before") chat.stop("bracken");
    answer();
    await vi.advanceTimersByTimeAsync(0);
    if (scenario.stop === "during") {
      chat.stop("bracken");
      release?.();
    }
    await vi.advanceTimersByTimeAsync(40_000);
    const result = scenario.post === "success" ? "completed"
      : ["running", "completed"].includes(scenario.read) ? scenario.read
      : scenario.discovery === "fails" ? scenario.read : scenario.discovery;
    const stopped = scenario.stop !== "none" && scenario.post !== "success" && scenario.read === "running";
    expect(stop).toHaveBeenCalledTimes(stopped ? 1 : 0);
    if (stopped) expect(stop).toHaveBeenCalledWith("turn-i");
    expect(session("bracken").busy).toBe(result === "running" && !stopped);
    expect(session("bracken").resumable).toBe(result === "unchanged" && !refused);
    if (result === "completed") expect(session("bracken").messages.at(-1)?.text).toBe("Finished.");
    else if (result !== "running") {
      if (refused && scenario.stop === "none") expect(session("bracken").error?.message).toBe(refusal);
      if (scenario.stop !== "none") expect(session("bracken").notice).toContain("Stop wasn't applied");
    }
    expect(post).toHaveBeenCalledExactlyOnceWith("turn-i");
    unmount();
    await resuming;
    expect(post).toHaveBeenCalledOnce();
  });

  it.each(["older", "unchanged", "newer", "other"] as const)("classifies %s without mutating the record", kind => {
    const attempt = { id: "turn-i", version: "2026-12-06T12:00:01Z", stop: true };
    const snapshot = kind === "other" ? interrupted({ id: "other" }) : interrupted({
      updated_at: kind === "newer" ? "2026-12-06T12:00:01.000000001Z"
        : kind === "older" ? "2026-12-06T12:00:00.999999999Z" : "2026-12-06T12:00:01.000Z",
    });
    expect(classifyResume(Object.freeze(attempt), Object.freeze(snapshot))).toBe(kind);
  });

});

describe("context meter", () => {
  const usage = { promptTokens: "9", windowTokens: "64" };
  const a = { id: "a", durableId: "durable-a", usage };
  const b = { id: "b", durableId: "durable-b" };
  const said = (id: string, from: ChatMessage["from"], durableTurnId?: string): ChatMessage =>
    ({ kind: "said", id, from, durableTurnId, at: 1, text: id });

  it("restores the matching meter after history arrives, even after a stopped follow-up", () => {
    const stopped = said("message-b", "me");
    expect(contextForMessages([stopped], undefined, a)).toEqual({ contextUsage: undefined, contextTurnId: undefined });
    const merged = mergeHistory([said("stored-1", "bot", a.durableId)], [stopped], "b");
    expect(contextForMessages(merged, undefined, a)).toEqual({ contextUsage: usage, contextTurnId: "a" });
  });

  it("keeps a newer meterless reply through late discovery or history", () => {
    const newer = said("reply-b", "bot", b.durableId);
    expect(contextForMessages([newer], b, a)).toEqual({ contextUsage: undefined, contextTurnId: "b" });
    const history = [said("stored-1", "bot", a.durableId), said("stored-2", "bot", b.durableId)];
    expect(contextForMessages(history, a, a)).toEqual({ contextUsage: undefined, contextTurnId: undefined });
    const merged = mergeHistory(history, [{ ...history[0], id: "reply-a", at: 10 }], "a");
    expect(merged.map(m => [m.id, m.at])).toEqual([["reply-a", 10], ["stored-2", 10]]);
    expect(contextForMessages(merged, a, a).contextUsage).toBeUndefined();
  });

  it("discovers a second tab's meter for its matching stored reply", () => {
    expect(contextForMessages([said("stored-2", "bot", b.durableId)], a, { ...b, usage })).toEqual({ contextUsage: usage, contextTurnId: "b" });
  });
});

describe("turn ordering", () => {
  it("rejects delayed discovery at the same timestamp and accepts a newer admission after clock rollback", () => {
    const old = { ...completed, id: "old", order: 1 };
    const current = { ...completed, id: "new", order: 2 };
    expect(supersededTurn(current, old)).toBe(true);
    expect(supersededTurn(old, { ...current, created_at: "2026-12-06T11:00:00Z" })).toBe(false);
    expect(supersededTurn(undefined, old)).toBe(false);
  });

  it("allows approval and completion snapshots for an active turn, but never reopens a stopped turn", () => {
    const running = { ...completed, state: "running" } as const;
    const waiting = { ...running, state: "waiting" } as const;
    const stopped = { ...waiting, state: "cancelled" } as const;
    expect(supersededTurn(running, waiting)).toBe(false);
    expect(supersededTurn(waiting, completed)).toBe(false);
    expect(supersededTurn(stopped, waiting)).toBe(true);
    const interrupted = { ...running, state: "interrupted" } as const;
    expect(supersededTurn(interrupted, { ...running, updated_at: "2026-12-06T12:00:02Z" })).toBe(false);
    expect(supersededTurn(interrupted, running)).toBe(true);
    expect(supersededTurn(interrupted, completed)).toBe(true);
  });

  it.each(["running", "completed", "interrupted"] as const)("accepts a newer same-id %s snapshot after interruption", state => {
    const interrupted = { ...completed, state: "interrupted" } as const;
    expect(supersededTurn(interrupted, { ...completed, state, updated_at: "2026-12-06T12:00:02Z" })).toBe(false);
  });

  it.each(["2026-12-06T12:00:00Z", completed.updated_at])("rejects an older or equal-time running snapshot at %s", updated_at => {
    expect(supersededTurn({ ...completed, state: "interrupted" }, { ...completed, state: "running", updated_at })).toBe(true);
  });

  it("keeps a new approval prompt when the previous acknowledgement arrives late", () => {
    const next = { id: "next", reason: "A second action needs approval" };
    expect(acknowledgePrompt(next, "previous")).toBe(next);
    expect(acknowledgePrompt(next, "next")).toEqual({ ...next, decision: "approved" });
    expect(acknowledgePrompt(next, "next", false)).toEqual({ ...next, decision: "denied" });
  });

  it("preserves older gateways' sub-millisecond timestamps", () => {
    const older = { ...completed, id: "z", created_at: "2026-12-06T12:00:00.000001Z" };
    const newer = { ...older, id: "a", created_at: "2026-12-06T12:00:00.000002Z" };
    expect(supersededTurn(newer, older)).toBe(true);
  });

  it("refreshes discovery when history arrives with a reply while the first GET is pending", async () => {
    let discover!: (result: Awaited<ReturnType<typeof api.latestChatTurn>>) => void;
    vi.mocked(api.latestChatTurn)
      .mockReturnValueOnce(new Promise(resolve => { discover = resolve; }))
      .mockResolvedValueOnce({ turn: completed });
    const { chat } = conversation("bracken");
    const timer = vi.spyOn(window, "setTimeout");
    chat.history("bracken", [{ kind: "said", id: "stored-1", from: "bot", text: "Done", at: 1 }]);
    discover({ turn: { ...completed, id: "old", state: "waiting" } });
    await Promise.resolve();
    await Promise.resolve();
    expect(api.latestChatTurn).toHaveBeenCalledTimes(2);
    expect(timer).not.toHaveBeenCalled();
  });

  it("does not watch the invalidated attempt when the refresh fails, and reads again later", async () => {
    vi.useFakeTimers();
    window.setTimeout = setTimeout;
    window.clearTimeout = clearTimeout;
    let discover!: (result: Awaited<ReturnType<typeof api.latestChatTurn>>) => void;
    const waiting = { ...completed, id: "pending", state: "waiting", event: "needs_confirmation", data: { promptId: "p1" } } as const;
    vi.mocked(api.latestChatTurn)
      .mockReturnValueOnce(new Promise(resolve => { discover = resolve; }))
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ turn: waiting });
    const poll = vi.spyOn(api, "chatTurn").mockReturnValue(new Promise(() => {}));
    const { chat } = conversation("bracken");
    chat.history("bracken", [{ kind: "said", id: "stored-1", from: "bot", text: "Done", at: 1 }]);
    discover({ turn: { ...completed, id: "old", state: "waiting", event: "needs_confirmation" } });
    await vi.advanceTimersByTimeAsync(0);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(2);
    expect(poll).not.toHaveBeenCalled();
    // A genuinely waiting attempt is found once the endpoint answers again.
    await vi.advanceTimersByTimeAsync(1200);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(1200);
    expect(poll).toHaveBeenCalledWith("pending", expect.any(AbortSignal));
  });

  it("retries only failures that may pass", () => {
    for (const error of [new Error("offline"), new ApiError(408, ""), new ApiError(429, ""), new ApiError(502, "")]) expect(retryableDiscoveryError(error)).toBe(true);
    for (const status of [400, 401, 403, 404]) expect(retryableDiscoveryError(new ApiError(status, ""))).toBe(false);
  });

  for (const status of [403, 404]) it(`does not poll a ${status} discovery, first or refresh, until the conversation is reopened`, async () => {
    vi.useFakeTimers();
    window.setTimeout = setTimeout;
    window.clearTimeout = clearTimeout;
    let discover!: (result: Awaited<ReturnType<typeof api.latestChatTurn>>) => void;
    vi.mocked(api.latestChatTurn)
      .mockRejectedValueOnce(new ApiError(status, "refused"))
      .mockReturnValueOnce(new Promise(resolve => { discover = resolve; }))
      .mockRejectedValueOnce(new ApiError(status, "refused"))
      .mockResolvedValueOnce({ turn: null });
    const { chat } = conversation("bracken");
    await vi.advanceTimersByTimeAsync(120_000);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(1);
    // Reopening looks it up again; a refused refresh keeps the metadata and does not poll.
    void chat.recover("bracken", "Bracken");
    chat.history("bracken", [{ kind: "said", id: "stored-1", from: "bot", text: "Done", at: 1 }]);
    discover({ turn: null, reply_turn_id: "earlier" });
    await vi.advanceTimersByTimeAsync(120_000);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(3);
    void chat.recover("bracken", "Bracken");
    await vi.advanceTimersByTimeAsync(0);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(4);
  });

  it("retries the first discovery with backoff after a failure", async () => {
    vi.useFakeTimers();
    window.setTimeout = setTimeout;
    window.clearTimeout = clearTimeout;
    vi.mocked(api.latestChatTurn)
      .mockRejectedValueOnce(new Error("offline"))
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ turn: null });
    const { chat } = conversation("bracken");
    void chat;
    await vi.advanceTimersByTimeAsync(0);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1200);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1200);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1200);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(3);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(api.latestChatTurn).toHaveBeenCalledTimes(3);
  });

  it("ignores a waiting poll received after Stop and admits the next send", async () => {
    vi.useFakeTimers();
    window.setTimeout = setTimeout;
    const { chat } = conversation("bracken");
    const running = { ...completed, state: "running", order: 1 } as const;
    const create = vi.spyOn(api, "createChatTurn").mockResolvedValueOnce(running)
      .mockResolvedValueOnce({ ...completed, id: "next", order: 2 });
    let releasePoll!: (turn: ChatTurn) => void;
    const poll = vi.spyOn(api, "chatTurn").mockReturnValue(new Promise(resolve => { releasePoll = resolve; }));
    vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    const first = chat.send("bracken", "Hello", "Bracken");
    await vi.advanceTimersByTimeAsync(1200);
    expect(poll).toHaveBeenCalledExactlyOnceWith(running.id, expect.any(AbortSignal));
    chat.stop("bracken");
    await Promise.resolve();
    await chat.send("bracken", "Again", "Bracken");
    releasePoll({ ...running, state: "waiting", event: "needs_confirmation" });
    await first;
    expect(create).toHaveBeenCalledTimes(2);
    expect(hooks.notify).toHaveBeenCalledExactlyOnceWith("Bracken replied");
  });

  it("stops the newly admitted turn while its creation response is pending", async () => {
    vi.useFakeTimers();
    window.setTimeout = setTimeout;
    const { chat } = conversation("bracken");
    let admit!: (turn: ChatTurn) => void;
    vi.spyOn(api, "createChatTurn").mockReturnValue(new Promise(resolve => { admit = resolve; }));
    const running = { ...completed, state: "running", event: "working" } as const;
    const stop = vi.spyOn(api, "stopChatTurn").mockResolvedValue({ ...running, state: "cancelled", event: "error" });
    const sending = chat.send("bracken", "Hello", "Bracken");
    chat.stop("bracken");
    expect(stop).not.toHaveBeenCalled();
    admit(running);
    await sending;
    expect(stop).toHaveBeenCalledExactlyOnceWith(running.id);
  });
});

describe("queuePosition", () => {
  it("shows only how many requests are ahead", () => {
    expect(queuePosition({ ahead: 2 })).toEqual({ ahead: 2, notice: "Waiting for the model: 2 requests ahead of yours." });
    expect(queuePosition({ ahead: 1 }).notice).toBe("Waiting for the model: 1 request ahead of yours.");
    expect(queuePosition({ turnId: "t" })).toEqual({ ahead: 0, notice: "Waiting for the model: 0 requests ahead of yours." });
  });

  it("treats an unreadable count as working", () => {
    for (const ahead of [-1, 1.5, "x"]) expect(queuePosition({ ahead })).toEqual({ ahead: null, notice: "Working on a reply. You can safely close this tab." });
  });
});

describe("a job's unsent message", () => {
  type Held = { draft: string; error: Error | null; asides?: Record<string, { text: string; refused?: string }> };
  const held = () => hooks.sessions.bracken as unknown as Held;
  const sendAside = (chat: ReturnType<typeof conversation>["chat"], text: string) =>
    chat.send("bracken", text, "Bracken", ["upload-1"], [], undefined, "scan", "job:scan");

  it("is kept, with the reason, when the server refuses it", async () => {
    const { chat } = conversation("bracken");
    chat.aside("bracken", "job:scan", "About the scan");
    vi.spyOn(api, "createChatTurn").mockRejectedValue(new ApiError(400, "That is too long."));
    await sendAside(chat, "About the scan");
    expect(held().asides).toEqual({ "job:scan": { text: "About the scan", refused: "That is too long.", about: expect.any(String) } });
    expect(held().error).toBeNull();
    expect(hooks.accept).not.toHaveBeenCalled();
  });

  it("goes once accepted, with its own files, and leaves every other draft", async () => {
    const { chat } = conversation("bracken");
    chat.draft("bracken", "for the main chat");
    chat.aside("bracken", "job:scan", "About the scan ");
    chat.aside("bracken", "job:other", "About another");
    vi.spyOn(api, "createChatTurn").mockResolvedValue(completed);
    await sendAside(chat, "About the scan");
    expect(held().asides).toEqual({ "job:other": { text: "About another" } });
    expect(held().draft).toBe("for the main chat");
    expect(hooks.accept).toHaveBeenLastCalledWith("job:scan", ["upload-1"]);
  });

  it("keeps words typed while the earlier ones were on their way", async () => {
    const { chat } = conversation("bracken");
    chat.aside("bracken", "job:scan", "First");
    let admit!: (turn: ChatTurn) => void;
    vi.spyOn(api, "createChatTurn").mockReturnValue(new Promise(resolve => { admit = resolve; }));
    const sending = sendAside(chat, "First");
    chat.aside("bracken", "job:scan", "Second");
    admit(completed);
    await sending;
    expect(held().asides).toEqual({ "job:scan": { text: "Second" } });
  });
});

describe("a send whose answer is lost", () => {
  const sendAside = (chat: ReturnType<typeof conversation>["chat"], text: string) =>
    chat.send("bracken", text, "Bracken", ["upload-1"], [], undefined, "scan", "job:scan");
  it("counts only a clear answer from the server as a refusal", () => {
    for (const status of [400, 401, 409, 429]) expect(sendRefused(new ApiError(status, "no"))).toBe(true);
    for (const status of [408, 500, 502, 503, 504]) expect(sendRefused(new ApiError(status, "no"))).toBe(false);
    expect(sendRefused(new TypeError("Failed to fetch"))).toBe(false);
  });

  it("reuses the ID for the same words, and takes a new one for new words", async () => {
    const { chat, unmount } = conversation("fern");
    const create = vi.spyOn(api, "createChatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    vi.spyOn(api, "chatTurn").mockRejectedValue(new TypeError("Failed to fetch"));
    await chat.send("bracken", "Once", "Bracken");
    expect((hooks.sessions.bracken as unknown as { error: Error }).error.message).toBe("Couldn't confirm this was sent.");
    await chat.send("bracken", "Once", "Bracken");
    await chat.send("bracken", "Twice", "Bracken");
    const ids = create.mock.calls.map(call => call[0]);
    expect(new Set(ids.slice(0, 4)).size).toBe(1);
    expect(ids[4]).not.toBe(ids[0]);
    unmount();
  });

  type Held = { error: Error | null; messages: ChatMessage[]; asides?: Record<string, { unsure?: string; refused?: string }> };
  const held = () => hooks.sessions.bracken as unknown as Held;
  const lost = () => new TypeError("Failed to fetch");
  const fake = () => { vi.useFakeTimers(); window.setTimeout = setTimeout as typeof window.setTimeout; };

  it("looks up a message a proxy answered with 503", async () => {
    const { chat, unmount } = conversation("fern");
    vi.spyOn(api, "createChatTurn").mockRejectedValue(new ApiError(503, "upstream reset"));
    vi.spyOn(api, "chatTurn").mockImplementation(async id => ({ ...completed, id }));
    await chat.send("bracken", "Hello", "Bracken");
    expect(held().error).toBeNull();
    expect(held().messages.map(m => m.from)).toEqual(["me", "bot"]);
    unmount();
  });

  it("calls a send lost behind two 503s unconfirmed, and finds it on a later look", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    vi.spyOn(api, "createChatTurn").mockRejectedValue(new ApiError(503, "upstream reset"));
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(new ApiError(404, "turn not found"));
    await sendAside(chat, "Hello");
    expect(held().asides?.["job:scan"]).toMatchObject({ text: "Hello", unsure: "Couldn't confirm this was sent." });
    read.mockImplementation(async id => ({ ...completed, id }));
    await vi.advanceTimersByTimeAsync(1300);
    expect(held().asides).toEqual({});
    unmount();
  });

  const doubted = "Couldn't confirm this was sent. Trying again was refused: Too many messages";
  const busy = () => new ApiError(429, "Too many messages");

  it("never calls a message refused because its repeat was, and still finds it later", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    vi.spyOn(api, "createChatTurn").mockRejectedValueOnce(lost()).mockRejectedValue(busy());
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(new ApiError(404, "turn not found"));
    await sendAside(chat, "Hello");
    for (const wait of [0, 9000, 60_000]) {
      await vi.advanceTimersByTimeAsync(wait);
      expect(held().asides?.["job:scan"]).toMatchObject({ text: "Hello", unsure: doubted });
      expect(held().asides?.["job:scan"]?.refused).toBeUndefined();
    }
    read.mockImplementation(async id => ({ ...completed, id }));
    await vi.advanceTimersByTimeAsync(31_000);
    expect(held().asides).toEqual({});
    unmount();
  });

  it("keeps a message in doubt when sending it again by hand is refused", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    const create = vi.spyOn(api, "createChatTurn").mockRejectedValueOnce(lost()).mockRejectedValueOnce(lost()).mockRejectedValue(busy());
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(new ApiError(404, "turn not found"));
    await chat.send("bracken", "Hello", "Bracken");
    await chat.send("bracken", "Hello", "Bracken");
    expect(new Set(create.mock.calls.map(call => call[0])).size).toBe(1);
    expect(held().error?.message).toBe(doubted);
    read.mockImplementation(async id => ({ ...completed, id }));
    await vi.advanceTimersByTimeAsync(1300);
    expect(held().error).toBeNull();
    unmount();
  });

  it("finds a message in doubt while another reply is still running", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    const create = vi.spyOn(api, "createChatTurn").mockRejectedValueOnce(lost()).mockRejectedValueOnce(lost()).mockRejectedValue(new ApiError(409, "a reply is already running"));
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(new ApiError(404, "turn not found"));
    await chat.send("bracken", "Hello", "Bracken");
    const first = create.mock.calls[0][0];
    const elsewhere = { ...completed, id: "elsewhere", message: "Another tab", state: "running" as const, order: 3 };
    vi.spyOn(api, "latestChatTurn").mockResolvedValue({ turn: elsewhere });
    let landed = false;
    read.mockImplementation(async id => {
      if (id !== first) return elsewhere;
      if (!landed) throw new ApiError(404, "turn not found");
      return { ...completed, id, message: "Hello", order: 1 };
    });
    void chat.send("bracken", "Hello", "Bracken");
    await vi.advanceTimersByTimeAsync(1300);
    expect(create.mock.calls.at(-1)![0]).toBe(first);
    expect(held()).toMatchObject({ busy: true, turnId: "elsewhere", error: { message: "Couldn't confirm this was sent. Trying again was refused: a reply is already running" } });
    landed = true;
    await vi.advanceTimersByTimeAsync(3000);
    expect(held()).toMatchObject({ busy: true, turnId: "elsewhere", error: null });
    expect(held().messages.map(m => m.id)).toContain(`message-${first}`);
    unmount();
  });

  it("calls a message refused when its only try was", async () => {
    const { chat, unmount } = conversation("fern");
    vi.spyOn(api, "createChatTurn").mockRejectedValue(busy());
    await sendAside(chat, "Hello");
    expect(held().asides?.["job:scan"]).toMatchObject({ text: "Hello", refused: "Too many messages" });
    expect(held().asides?.["job:scan"]?.unsure).toBeUndefined();
    unmount();
  });

  it("keeps an earlier message's ID and note when other words are sent", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    const create = vi.spyOn(api, "createChatTurn").mockRejectedValue(lost());
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(lost());
    const say = (words: string) => { chat.aside("bracken", "job:1", words); return chat.send("bracken", words, "Bracken", [], [], undefined, "job", "job:1"); };
    for (const words of ["First", "Second", "First"]) await say(words);
    const ids = create.mock.calls.map(call => call[0]);
    expect(ids[4]).toBe(ids[0]);
    await say("Second");
    read.mockImplementation(async id => { if (id !== ids[0]) throw lost(); return { ...completed, id, message: "First" }; });
    await vi.advanceTimersByTimeAsync(5000);
    expect(held().asides?.["job:1"]?.unsure).toBeTruthy();
    unmount();
  });

  it("adds a found message and its reply under a newer turn", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    const create = vi.spyOn(api, "createChatTurn").mockRejectedValue(lost());
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(lost());
    await chat.send("bracken", "First", "Bracken");
    const first = create.mock.calls[0][0];
    create.mockResolvedValue({ ...completed, id: "later", message: "Second", order: 2 });
    await chat.send("bracken", "Second", "Bracken");
    read.mockResolvedValue({ ...completed, id: first, message: "First", order: 1 });
    await vi.advanceTimersByTimeAsync(5000);
    expect(held().messages.map(m => m.id)).toEqual(["message-later", "reply-later", `message-${first}`, `reply-${first}`]);
    unmount();
  });

  it("says so when the server never answers", async () => {
    const limit = new AbortController();
    vi.spyOn(AbortSignal, "timeout").mockReturnValue(limit.signal);
    const { chat, unmount } = conversation("fern");
    vi.spyOn(api, "createChatTurn").mockImplementation((...args) => new Promise((_, reject) => args[7]?.addEventListener("abort", () => reject(args[7]!.reason))));
    const sending = chat.send("bracken", "Hello", "Bracken");
    limit.abort(new DOMException("late", "TimeoutError"));
    await sending;
    expect(held().error?.message).toBe("Couldn't confirm this was sent.");
    unmount();
  });

  it("stops the reply when Stop was pressed before the answer was lost", async () => {
    fake();
    const { chat, unmount } = conversation("fern");
    vi.spyOn(api, "createChatTurn").mockImplementation(async () => { chat.stop("bracken"); throw lost(); });
    const read = vi.spyOn(api, "chatTurn").mockRejectedValue(lost());
    const stop = vi.spyOn(api, "stopChatTurn").mockImplementation(async id => ({ ...completed, id, state: "cancelled", event: "error" }));
    await chat.send("bracken", "Hello", "Bracken");
    read.mockImplementation(async id => ({ ...completed, id, state: "running", event: "start" }));
    await vi.advanceTimersByTimeAsync(1300);
    expect(stop).toHaveBeenCalledOnce();
    unmount();
  });
});
