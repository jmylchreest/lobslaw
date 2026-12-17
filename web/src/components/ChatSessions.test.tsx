import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, type ChatTurn } from "../api";
import { ChatSessionsProvider, discoveredContextUsage, nextContextUsage, useBotChat } from "./ChatSessions";

const hooks = vi.hoisted(() => ({ effects: [] as (() => void | (() => void))[], notify: vi.fn() }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useEffect: (effect: () => void | (() => void)) => { hooks.effects.push(effect); },
}));
vi.mock("./Motion", () => ({ useFeedback: () => hooks.notify }));
vi.mock("./Uploads", () => ({ useUploadAcceptance: () => () => {} }));

beforeEach(() => {
  hooks.effects = [];
  hooks.notify.mockReset();
  const events = new EventTarget();
  vi.stubGlobal("window", { location: { pathname: "/" }, dispatchEvent: events.dispatchEvent.bind(events) });
  vi.stubGlobal("document", { visibilityState: "visible" });
  vi.spyOn(api, "latestChatTurn").mockResolvedValue({ turn: null });
});
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); });

function conversation(bot: string) {
  let chat!: ReturnType<typeof useBotChat>;
  function Probe() { chat = useBotChat(bot); return null; }
  renderToStaticMarkup(<ChatSessionsProvider><Probe /></ChatSessionsProvider>);
  hooks.effects.forEach(effect => effect());
  return { chat, show: () => chat.showsReplies({} as HTMLElement) };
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

describe("context meter", () => {
  const shown = { promptTokens: "9", windowTokens: "64" };
  const newer = { promptTokens: "20", windowTokens: "64" };
  it.each([
    ["a stopped turn keeps it", { state: "cancelled", event: "error" }, undefined, shown],
    ["a failed turn keeps it", { state: "failed", event: "error" }, undefined, shown],
    ["a running turn keeps it", { state: "running", event: "working" }, undefined, shown],
    ["a joined message keeps it", { state: "completed", event: "accepted" }, undefined, shown],
    ["a new reply replaces it", { state: "completed", event: "reply" }, newer, newer],
    ["a new reply with no known window clears it", { state: "completed", event: "final" }, undefined, undefined],
  ] as const)("%s", (_, turn, usage, want) => {
    expect(nextContextUsage(shown, turn as ChatTurn, usage)).toEqual(want);
  });
  it("ignores a discovery that a newer reply overtook, even one with no meter", () => {
    expect(discoveredContextUsage(undefined, 3, 4, shown)).toBeUndefined();
    expect(discoveredContextUsage(newer, 3, 4, shown)).toEqual(newer);
  });
  it("uses a discovery when nothing was shown meanwhile", () => {
    expect(discoveredContextUsage(undefined, 0, 0, shown)).toEqual(shown);
    expect(discoveredContextUsage(newer, 2, 2, undefined)).toEqual(newer);
  });
});
