import type { ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { UploadsProvider } from "../components/Uploads";
import { api } from "../api";
import { CONTINUE_INTERRUPTED } from "../components/ChatSessions";
import { Composer } from "../components/Composer";
import { Approval, BotRoom, composerCommands, modelRolePatch, useStoredConversation, type ConversationPresentation } from "./BotRoom";

const hooks = vi.hoisted(() => ({ effects: [] as (() => void | (() => void))[], layout: [] as (() => void | (() => void))[], resize: undefined as (() => void) | undefined, work: [] as unknown[], loadIndex: 0 }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useEffect: (effect: () => void | (() => void)) => { hooks.effects.push(effect); },
  useLayoutEffect: (effect: () => void | (() => void)) => { hooks.layout.push(effect); },
  useEffectEvent: <T,>(handler: T) => handler,
}));
vi.mock("../components/ui", async original => ({
  ...await original<typeof import("../components/ui")>(),
  useLoad: () => ({ data: [{ id: "bracken", display_name: "Bracken", enabled: true }, hooks.work, [], [{ id: "chief", display_name: "Bracken" }]][hooks.loadIndex++ % 4], loading: false }),
}));
// Only useBotChat is faked; the real module still loads, so CONTINUE_INTERRUPTED
// below is the shipped constant, not a copy the test could drift from.
const chat = vi.hoisted(() => ({
  session: { messages: [] as never[], draft: "", busy: false, interrupted: false, error: null as Error | null },
  send: vi.fn(),
  saveDraft: vi.fn(),
  history: vi.fn(),
  cleared: vi.fn(),
}));
vi.mock("../components/ChatSessions", async original => ({
  ...await original<typeof import("../components/ChatSessions")>(),
  useBotChat: () => ({ session: chat.session, send: chat.send, draft: chat.saveDraft, history: chat.history, cleared: chat.cleared, showsReplies: () => undefined }),
}));

// The room is rendered without its children so the test can supply measured DOM geometry.
function findThread(node: ReactElement | null): ReactElement<Record<string, unknown>> | undefined {
  if (!node) return;
  const props = node.props as { className?: string; children?: unknown };
  if (props.className === "thread") return node as ReactElement<Record<string, unknown>>;
  for (const child of [props.children].flat(Infinity)) {
    if (child && typeof child === "object" && "props" in child) {
      const found = findThread(child as ReactElement);
      if (found) return found;
    }
  }
}

beforeEach(() => {
  hooks.effects = [];
  hooks.layout = [];
  hooks.resize = undefined;
  hooks.loadIndex = 0;
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { hooks.resize = callback; }
    observe = vi.fn();
    disconnect = vi.fn();
  });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("omits a stored review continuation from the bot chat thread", async () => {
  vi.spyOn(api, "transcript").mockResolvedValue([
    { seq: "1", role: "user", content: "Review these changes." },
    { seq: "2", role: "continuation", content: "Read the remaining files." },
    { seq: "3", role: "assistant", content: "Review complete." },
  ]);
  vi.spyOn(api, "botSessions").mockResolvedValue([]);
  const history = vi.fn();
  function Probe() {
    useStoredConversation("bracken", history);
    return null;
  }
  renderToStaticMarkup(<Probe />);
  hooks.effects.forEach(effect => effect());
  await vi.waitFor(() => expect(history).toHaveBeenCalledOnce());
  expect(history).toHaveBeenCalledWith("bracken", [
    expect.objectContaining({ from: "me", text: "Review these changes." }),
    expect.objectContaining({ from: "bot", text: "Review complete." }),
  ]);
});

// Generic element-tree search; findButton below is the label-specific case.
function findElement(node: ReactElement | null, match: (element: ReactElement) => boolean): ReactElement | undefined {
  if (!node) return;
  if (match(node)) return node;
  const props = node.props as { children?: unknown };
  for (const child of [props.children].flat(Infinity)) {
    if (child && typeof child === "object" && "props" in child) {
      const found = findElement(child as ReactElement, match);
      if (found) return found;
    }
  }
}

// The error row's buttons sit in the same element tree; find them the same way.
function findButton(node: ReactElement | null, label: string): ReactElement<Record<string, unknown>> | undefined {
  if (!node) return;
  const props = node.props as { children?: unknown };
  if (node.type === "button" && props.children === label) return node as ReactElement<Record<string, unknown>>;
  for (const child of [props.children].flat(Infinity)) {
    if (child && typeof child === "object" && "props" in child) {
      const found = findButton(child as ReactElement, label);
      if (found) return found;
    }
  }
}

function room() {
  let thread!: ReactElement<Record<string, unknown>>;
  let tree!: ReturnType<typeof BotRoom>;
  function Probe() {
    tree = BotRoom({ onChanged: () => {}, conversationId: "bracken", presentation: { publications: [] } as unknown as ConversationPresentation });
    thread = findThread(tree)!;
    return null;
  }
  renderToStaticMarkup(<MemoryRouter><Probe /></MemoryRouter>);
  const pane = { scrollHeight: 600, clientHeight: 500, scrollTop: 100, querySelector: () => ({}), scrollTo: vi.fn() };
  (thread.props.ref as (element: unknown) => void)(pane);
  const onScroll = thread.props.onScroll as (event: { currentTarget: typeof pane }) => void;
  hooks.layout.forEach(effect => effect());
  return { pane, onScroll, tree };
}

describe("thread following", () => {
  it("follows a finished job summary and attachment as the content grows", () => {
    const { pane, onScroll } = room();
    onScroll({ currentTarget: pane });
    pane.scrollHeight = 1657;
    pane.scrollTo.mockClear();
    hooks.resize?.();
    expect(pane.scrollTo).toHaveBeenCalledWith({ top: 1657, behavior: "instant" });
  });

  it.each([0, 50, 79])("keeps following when the user was %i pixels from the bottom", gap => {
    const { pane, onScroll } = room();
    pane.scrollTop = 100 - gap;
    onScroll({ currentTarget: pane });
    pane.scrollHeight += 700;
    pane.scrollTo.mockClear();
    hooks.resize?.();
    expect(pane.scrollTo).toHaveBeenCalledOnce();
  });

  it("preserves a deliberate scroll upwards and resumes when the user returns", () => {
    const { pane, onScroll } = room();
    onScroll({ currentTarget: pane });
    pane.scrollTop = 0;
    onScroll({ currentTarget: pane });
    pane.scrollHeight += 700;
    pane.scrollTo.mockClear();
    hooks.resize?.();
    expect(pane.scrollTo).not.toHaveBeenCalled();
    pane.scrollTop = pane.scrollHeight - pane.clientHeight;
    onScroll({ currentTarget: pane });
    pane.scrollHeight += 200;
    hooks.resize?.();
    expect(pane.scrollTo).toHaveBeenCalledWith({ top: 1500, behavior: "instant" });
  });
});

describe("thread following under fast growth", () => {
  it("keeps following when content outgrows the threshold before the scroll event lands", () => {
    const { pane, onScroll } = room();
    onScroll({ currentTarget: pane });
    pane.scrollHeight += 300;
    onScroll({ currentTarget: pane });
    pane.scrollTo.mockClear();
    hooks.resize?.();
    expect(pane.scrollTo).toHaveBeenCalledWith({ top: 900, behavior: "instant" });
  });
});

it("offers New job, which opens its dialog, and New schedule as shortcuts", () => {
  expect(composerCommands.map(({ label, name, to }) => [label, name, to])).toEqual([
    ["/job", "New job", undefined],
    ["/schedule", "New schedule", "/schedules/new"],
  ]);
});

describe("model choice", () => {
  it("sends model_role only when the owner changed it, including back to the node default", () => {
    expect(modelRolePatch("removed-chain", "removed-chain")).toEqual({});
    expect(modelRolePatch(undefined, "")).toEqual({});
    expect(modelRolePatch(undefined, "claude")).toEqual({ model_role: "claude" });
    expect(modelRolePatch("claude", "")).toEqual({ model_role: "" });
  });
});

describe("interrupted replies", () => {
  beforeEach(() => {
    chat.session = { messages: [], draft: "half-written", busy: false, interrupted: false, error: new Error("the gateway went away") };
    chat.send.mockReset();
    chat.saveDraft.mockReset();
  });

  it("offers Continue for an interrupted turn and sends the fixed continuation", () => {
    chat.session.interrupted = true;
    const { tree } = room();
    const button = findButton(tree!, "Continue");
    expect(button).toBeDefined();
    (button!.props.onClick as () => void)();
    // The draft stays as typed: only the fixed continuation is sent.
    expect(chat.saveDraft).not.toHaveBeenCalled();
    expect(chat.send).toHaveBeenCalledExactlyOnceWith("bracken", CONTINUE_INTERRUPTED, "Bracken", [], [], undefined, undefined, true);
  });

  it("keeps the resend button and hides Continue for an ordinary error", () => {
    const { tree } = room();
    expect(findButton(tree!, "Continue")).toBeUndefined();
    expect(findButton(tree!, "Use last message again")).toBeDefined();
  });

  it("hides Continue while the bot is still busy", () => {
    chat.session.interrupted = true;
    chat.session.busy = true;
    const { tree } = room();
    expect(findButton(tree!, "Continue")).toBeUndefined();
    expect(findButton(tree!, "Use last message again")).toBeDefined();
  });
});

it.each([
  ["notify:chief:1798649436", "from Bracken"],
  ["schedule:daily:always", "Scheduled work"],
  ["user:8805536611", "asked by 8805536611"],
  ["bot:chief", "asked by Bracken"],
  ["operator", "you asked for this"],
])("N2 names or tidies sender %s in job card labels", (sender, label) => {
  hooks.work = [{ id: "reminder", recipient: "bracken", sender, kind: "task", subject: "Water the plants", status: "done", created_at: "2026-12-31T13:14:00Z", attempts: 1 }];
  try {
    const html = renderToStaticMarkup(<MemoryRouter><UploadsProvider><BotRoom conversationId="bracken" onChanged={() => {}} /></UploadsProvider></MemoryRouter>);
    expect(html).toContain(label);
    expect(html).not.toMatch(/notify:|user:|1798649436/);
  } finally { hooks.work = []; }
});

it("shows where outside work came from rather than calling it scheduled", () => {
  hooks.work = [{ id: "hook", recipient: "bracken", sender: "service:github-hook", kind: "task", subject: "Check the build", status: "done", created_at: "2026-12-31T13:14:00Z", attempts: 1 }];
  try {
    const html = renderToStaticMarkup(<MemoryRouter><UploadsProvider><BotRoom conversationId="bracken" onChanged={() => {}} /></UploadsProvider></MemoryRouter>);
    expect(html).toContain("from service:github-hook");
    expect(html).not.toContain("Scheduled work");
  } finally { hooks.work = []; }
});

it("uses the session display name for the owner of a chat job card", () => {
  hooks.work = [{ id: "reminder", recipient: "bracken", sender: "user:8805536611", kind: "task", subject: "Water the plants", status: "done", created_at: "2026-12-31T13:14:00Z", attempts: 1 }];
  try {
    const presentation = { user: "user:8805536611", you: "Stephen", publications: [] } as unknown as ConversationPresentation;
    const html = renderToStaticMarkup(<MemoryRouter><UploadsProvider><BotRoom conversationId="bracken" onChanged={() => {}} presentation={presentation} /></UploadsProvider></MemoryRouter>);
    expect(html).toContain("asked by Stephen");
    expect(html).not.toMatch(/user:|8805536611/);
  } finally { hooks.work = []; }
});

it("shows exposure approval in plain words without its internal policy name", () => {
  const html = renderToStaticMarkup(<Approval ask={{ id: "plain-approval", reason: "This turn read untrusted content.", action: "tool:exposed_turn", resource: "shell_command" }} onAnswered={() => {}} />);
  expect(html).toContain("Shell command");
  expect(html).toContain("Approve");
  expect(html).toContain("Deny");
  expect(html).not.toContain("tool:exposed_turn");
});

it.each([
  ["commitment_create", "Set a reminder"],
  ["schedule_create", "Set up a schedule"],
])("names %s in the approval card", (resource, label) => {
  const html = renderToStaticMarkup(<Approval ask={{ id: "schedule-approval", reason: "This turn read untrusted content.", action: "tool:exposed_turn", resource }} onAnswered={() => {}} />);
  expect(html).toContain(label);
  expect(html).not.toContain(resource);
});

const githubAsk = {
  id: "github-write", reason: 'old duplicated reason body: "Exact comment."', action: "github:comment", resource: "alice/repo#863 sha256:binding",
  preview: { actor: "Code Reviewer", label: "comment on", target: "alice/repo #863", body: "Exact comment.\n\nSecond paragraph." },
};

it("shows a structured GitHub write once with the exact quoted body", () => {
  const html = renderToStaticMarkup(<Approval ask={githubAsk} onAnswered={() => {}} />);
  expect(html).toContain("Code Reviewer");
  expect(html).toContain(" wants to ");
  expect(html).toContain("comment on");
  expect(html).toContain("alice/repo #863");
  expect(html).toContain('<blockquote class="ask-quote">Exact comment.\n\nSecond paragraph.</blockquote>');
  expect(html.match(/<blockquote/g)).toHaveLength(1);
  expect(html).not.toContain("sha256:");
  expect(html).not.toContain("old duplicated reason");
  expect(html).not.toContain("github:comment");
});

it.each([["denied", "Denied"], ["approved", "Approved"]])("keeps a %s card without answer buttons", (decision, outcome) => {
  const html = renderToStaticMarkup(<Approval ask={{ ...githubAsk, decision }} onAnswered={() => {}} />);
  expect(html).toContain(outcome);
  expect(html).toContain("Exact comment.");
  expect(html).not.toContain("<button");
});

it("restores the approval outcome with the stored hob reply", async () => {
  const approval = { ...githubAsk, promptId: githubAsk.id, decision: "denied" };
  vi.spyOn(api, "transcript").mockResolvedValue([
    { seq: "1", role: "user", content: "Post this comment.", turn_id: "turn" },
    { seq: "2", role: "assistant", content: "You declined the approval.", turn_id: "turn", approvals: [approval] },
  ]);
  vi.spyOn(api, "botSessions").mockResolvedValue([]);
  const history = vi.fn();
  function Probe() { useStoredConversation("reviewer", history); return null; }
  renderToStaticMarkup(<Probe />);
  hooks.effects.forEach(effect => effect());
  await vi.waitFor(() => expect(history).toHaveBeenCalledOnce());
  expect(history.mock.calls[0][1][1]).toMatchObject({ text: "You declined the approval.", approvals: [approval] });
});

describe("new chat button", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    chat.session = { messages: [], draft: "", busy: false, interrupted: false, error: null };
    chat.send.mockReset();
    chat.saveDraft.mockReset();
    chat.history.mockReset();
  });

  it("renders the New chat button in the header", () => {
    const { tree } = room();
    const button = findButton(tree!, "New chat");
    expect(button).toBeDefined();
    expect(button!.props.title).toContain("Start a new conversation");
  });

  it("resets the conversation when the New chat button is clicked", async () => {
    const resetSpy = vi.spyOn(api, "resetBotChat").mockResolvedValue({ ok: true, bot: "bracken" });
    const { tree } = room();
    const button = findButton(tree!, "New chat");
    expect(button).toBeDefined();
    (button!.props.onClick as () => void)();
    // resetBotChat resolves, then the room is cleared in a microtask; poll
    // for both together so the assertion isn't racing the promise continuation.
    await vi.waitFor(() => {
      expect(resetSpy).toHaveBeenCalledWith("bracken");
      expect(chat.cleared).toHaveBeenCalledWith("bracken");
    });
  });

  it("keeps New chat off while a reply is running", () => {
    chat.session.busy = true;
    try {
      const { tree } = room();
      expect(findButton(tree!, "New chat")!.props.disabled).toBe(true);
    } finally {
      chat.session.busy = false;
    }
  });

  // The composer's send is a form submit, so drive the onSend prop that
  // BotRoom wires the reset interception into.
  it("intercepts /new in the composer to reset the conversation", async () => {
    const resetSpy = vi.spyOn(api, "resetBotChat").mockResolvedValue({ ok: true, bot: "bracken" });
    vi.stubGlobal("document", { activeElement: null, hidden: false, body: {} });
    chat.session.draft = "/new";
    const { tree } = room();
    const composer = findElement(tree!, el => el.type === Composer);
    expect(composer).toBeDefined();
    (composer!.props as { onSend: (ids: string[]) => void }).onSend([]);
    await vi.waitFor(() => expect(resetSpy).toHaveBeenCalledWith("bracken"));
    expect(chat.send).not.toHaveBeenCalled();
    expect(chat.saveDraft).toHaveBeenCalledWith("bracken", "");
  });

  it("sends a normal message through the composer instead of resetting", async () => {
    const resetSpy = vi.spyOn(api, "resetBotChat").mockResolvedValue({ ok: true, bot: "bracken" });
    vi.stubGlobal("document", { activeElement: null, hidden: false, body: {} });
    chat.session.draft = "hello hob";
    const { tree } = room();
    const composer = findElement(tree!, el => el.type === Composer);
    expect(composer).toBeDefined();
    (composer!.props as { onSend: (ids: string[]) => void }).onSend([]);
    expect(resetSpy).not.toHaveBeenCalled();
    expect(chat.send).toHaveBeenCalled();
  });
});

it("opens remembered facts directly from the hob page before opening settings", () => {
  const { tree } = room();
  const action = findButton(tree, "What it remembers");
  expect(action).toBeDefined();
  expect(action?.props["aria-expanded"]).toBe(false);
  expect(action?.props["aria-controls"]).toBe("bot-memory");
});
