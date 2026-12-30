import go from "../../../internal/hearth/search.go?raw";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type Bot } from "../api";
import { pages } from "../pages";
import type { SearchResponse, SearchResult } from "./model";
import {
  askOption, commandGroups, commandKey, COMPOSER_WAIT_FRAMES, focusDraftAfterRelease, isAppPath, isCommandShortcut, serverQuery, WorkspaceSearch,
  SEARCH_DEBOUNCE_MS, SEARCH_QUERY_MAX_BYTES, SEARCH_QUERY_MIN_RUNES, type CommandOption, type WorkspaceState,
} from "./commandItems";

const bot = (id: string, name: string, extra: Partial<Bot> = {}) =>
  ({ id, display_name: name, enabled: true, is_coordinator: false, description: "", group_id: "team", ...extra }) as Bot;
const bracken = bot("bracken", "Bracken", { is_coordinator: true, description: "Briefs & triage" });
const fern = bot("fern", "Fern", { description: "Research" });
const pip = bot("pip", "Pip", { description: "Reports & summaries", enabled: false });
const bots = [bracken, fern, pip];
const result = (id: string, title: string, extra: Partial<SearchResult> = {}): SearchResult =>
  ({ type: "artifact", id, title, snippet: "", link: `/artifacts/${id}`, bot: "fern", date: "2026-12-08T17:10:00Z", ...extra });
const groups = (text: string, workspace: WorkspaceState = { status: "idle" }, list = bots) =>
  commandGroups({ pages, text, bots: list, coordinator: bracken, demo: true, theme: "light", workspace, dateLabel: () => "8 Dec" });
const shape = (text: string, workspace?: WorkspaceState, list?: Bot[]) =>
  groups(text, workspace, list).map(g => [g.label, g.options.map(o => o.key)]);

describe("server limits", () => {
  it("match the server's own constants", () => {
    expect(go).toMatch(new RegExp(`searchQueryMaxBytes = ${SEARCH_QUERY_MAX_BYTES}\\b`));
    expect(go).toMatch(new RegExp(`searchQueryMinRunes = ${SEARCH_QUERY_MIN_RUNES}\\b`));
  });

  it("trims, and leaves anything shorter than the minimum to local matching", () => {
    expect(serverQuery("  p ")).toBe("");
    expect(serverQuery("😀")).toBe("");
    expect(serverQuery(" pr ")).toBe("pr");
    expect(serverQuery("é😀")).toBe("é😀");
  });

  it("cuts a long query to the byte cap on a whole character", () => {
    expect(new TextEncoder().encode(serverQuery("a".repeat(300))).length).toBe(SEARCH_QUERY_MAX_BYTES);
    const cut = serverQuery(`${"a".repeat(SEARCH_QUERY_MAX_BYTES - 1)}é`);
    expect(cut).toBe("a".repeat(SEARCH_QUERY_MAX_BYTES - 1));
    expect(cut).not.toContain("�");
  });
});

describe("result grouping", () => {
  it("offers only Go to and Actions for an empty query", () => {
    expect(shape("")).toEqual([
      ["Go to", ["page:/", "page:/board", "page:/inbox", "page:/hobs", "page:/artifacts", "page:/schedules", "page:/settings/delivery", "go-help"]],
      ["Actions", ["act-job", "act-schedule", "act-monitor", "act-theme"]],
    ]);
  });

  it("offers Add a hob outside the sample workshop", () => {
    const live = commandGroups({ pages, text: "", bots, coordinator: bracken, demo: false, theme: "light", workspace: { status: "idle" }, dateLabel: String });
    expect(live[1].options.map(o => o.key)).toContain("act-hob");
  });

  it("matches local items and hobs below the server minimum, without a Workspace group", () => {
    expect(shape("f")).toEqual([["Go to", ["page:/artifacts"]], ["Hobs", ["hob-bracken", "hob-fern"]]]);
  });

  it("matches hobs by name, id or role, and sends the lead to main chat", () => {
    const hobs = groups("re", { status: "idle" }).find(g => g.key === "hobs")!.options;
    expect(hobs.map(o => o.key)).toEqual(["hob-fern", "hob-pip"]);
    expect(groups("brack").find(g => g.key === "hobs")!.options[0]).toMatchObject({ to: "/", meta: "Briefs & triage" });
    expect(hobs[1]).toMatchObject({ to: "/bots/pip", meta: "Off duty" });
  });

  it("dates results as the Inbox does, in the reader's own clock today", () => {
    const toTime = Date.prototype.toLocaleTimeString, toDate = Date.prototype.toLocaleDateString;
    const time = vi.spyOn(Date.prototype, "toLocaleTimeString").mockImplementation(function (this: Date, _locales, options) { return toTime.call(this, "en-US", options); });
    const day = vi.spyOn(Date.prototype, "toLocaleDateString").mockImplementation(function (this: Date, _locales, options) { return toDate.call(this, "en-US", options); });
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 9, 22, 0));
    try {
      const today = new Date(2026, 11, 9, 21, 4).toISOString(), older = new Date(2026, 11, 8, 17, 10).toISOString();
      const workspace: WorkspaceState = { status: "done", results: [result("a", "Pricing today", { date: today }), result("b", "Pricing before", { date: older })] };
      const metas = commandGroups({ pages, text: "pricing", bots, coordinator: bracken, demo: true, theme: "light", workspace }).find(g => g.key === "workspace")!.options.map(o => o.kind === "result" && o.meta);
      expect(metas).toEqual(["File · Fern · 9:04 PM", "File · Fern · Dec 8"]);
    } finally {
      vi.useRealTimers();
      time.mockRestore();
      day.mockRestore();
    }
  });

  it("lists workspace results after local items with kind, hob and date", () => {
    const found = groups("pricing", { status: "done", results: [result("job-123", "Competitor pricing scan"), result("s1", "Pricing watch", { type: "schedule", bot: "pip", link: "/schedules" })] });
    expect(found.map(g => g.label)).toEqual(["Workspace"]);
    expect(found[0].options).toMatchObject([
      { key: "result-artifact-job-123", icon: "files", meta: "File · Fern · 8 Dec" },
      { key: "result-schedule-s1", icon: "clock", meta: "Schedule · Pip · 8 Dec" },
    ]);
  });

  it("keeps the Workspace group for loading, no matches and errors", () => {
    for (const status of ["loading", "error"] as const) expect(shape("zz", { status })).toEqual([["Workspace", []]]);
    expect(shape("zz", { status: "done", results: [] })).toEqual([["Workspace", []]]);
  });

  it("disables hob actions when no hob is on duty, and says why", () => {
    const actions = groups("", { status: "idle" }, [{ ...fern, enabled: false }]).find(g => g.key === "actions")!.options;
    expect(actions).toMatchObject([{ key: "act-job", disabled: "Add a hob first" }, { key: "act-schedule", disabled: "Add a hob first", meta: "Add a hob first" }, { key: "act-monitor", disabled: "Add a hob first" }, { key: "act-theme" }]);
  });

  it("asks the lead hob, with the text as typed, only when there is a query", () => {
    expect(askOption("  ", bracken)).toBeUndefined();
    expect(askOption(" what changed? ", bracken)).toEqual({ kind: "ask", key: "ask", text: "what changed?", who: "Bracken" });
    expect(askOption("x", undefined)).toBeUndefined();
  });

  it("follows only in-app result links, without relying on the router", () => {
    const origin = "https://hob.example";
    expect(isAppPath("/artifacts/job-123?version=2", origin)).toBe(true);
    expect(isAppPath("/schedules", origin)).toBe(true);
    for (const link of [
      "//evil.example", "/\\evil.example", "https://evil.example", "javascript:alert(1)",
      // URL parsing strips tab, LF and CR, which would turn each of these into "//evil.example".
      "/\t/evil.example", "/\n/evil.example", "/\r/evil.example",
      "/\u0000x", "/x\u007f", "/artifacts\\x",
    ]) expect(isAppPath(link, origin), JSON.stringify(link)).toBe(false);
  });

  it("offers the theme the workshop is not in", () => {
    const action = (theme: "light" | "dark", text = "") =>
      commandGroups({ pages, text, bots, coordinator: bracken, demo: true, theme, workspace: { status: "idle" }, dateLabel: String })
        .find(g => g.key === "actions")?.options.find(o => o.key === "act-theme");
    expect(action("light")).toEqual({ kind: "theme", key: "act-theme", label: "Switch to dark theme", icon: "theme", theme: "dark" });
    expect(action("dark")).toMatchObject({ label: "Switch to light theme", theme: "light" });
    expect(action("light", "dark")).toBeDefined();
    expect(action("light", "light")).toBeUndefined();
  });
});

describe("focus after Ask", () => {
  const setup = (value: string, path = "/") => {
    const keys = new EventTarget(), page = new EventTarget();
    const composer = { value, focus: vi.fn(), setSelectionRange: vi.fn() };
    const frames: (() => void)[] = [];
    const where = { path };
    const added = vi.spyOn(keys, "addEventListener"), removed = vi.spyOn(keys, "removeEventListener");
    const env = { keys, page, path: () => where.path, composer: () => composer, frame: (next: () => void) => void frames.push(next) };
    const run = (count = 1) => { for (let i = 0; i < count && frames.length; i++) frames.shift()!(); };
    const listening = () => added.mock.calls.filter(([type]) => type === "keyup").length - removed.mock.calls.filter(([type]) => type === "keyup").length;
    return { keys, page, composer, frames, where, env, run, listening };
  };
  const keyup = (key: string) => Object.assign(new Event("keyup"), { key });

  it("waits for the Enter that chose Ask to be released before focusing the composer", () => {
    const { keys, composer, env, run, listening } = setup("what changed?");
    focusDraftAfterRelease("what changed?", "Enter", env);
    run(3);
    expect(composer.focus).not.toHaveBeenCalled();
    keys.dispatchEvent(keyup("Shift"));
    run();
    expect(composer.focus).not.toHaveBeenCalled();
    keys.dispatchEvent(keyup("Enter"));
    run();
    expect(composer.focus).toHaveBeenCalledOnce();
    expect(composer.setSelectionRange).toHaveBeenCalledWith(13, 13);
    expect(listening()).toBe(0);
  });

  it("focuses after a click once main chat has seeded the draft", () => {
    const { composer, env, run, frames } = setup("", "/inbox");
    focusDraftAfterRelease("hello", undefined, env);
    run();
    expect(composer.focus).not.toHaveBeenCalled();
    env.path = () => "/";
    composer.value = "hello";
    run();
    expect(composer.focus).toHaveBeenCalledOnce();
    expect(composer.setSelectionRange).toHaveBeenCalledWith(5, 5);
    expect(frames).toHaveLength(0);
  });

  it("never focuses a composer holding anything but the asked text", () => {
    const { composer, env, run, frames, listening } = setup("my unsent note");
    focusDraftAfterRelease("hello", undefined, env);
    run(COMPOSER_WAIT_FRAMES + 1);
    expect(frames).toHaveLength(0);
    expect(composer.focus).not.toHaveBeenCalled();
    expect(listening()).toBe(0);
  });

  it("gives up when the keyup is lost and the reader moves on", () => {
    const { keys, composer, where, env, run, frames, listening } = setup("hello");
    focusDraftAfterRelease("hello", "Enter", env);
    run(2);
    expect(listening()).toBe(1);
    where.path = "/inbox";
    run();
    expect(frames).toHaveLength(0);
    expect(listening()).toBe(0);
    where.path = "/";
    keys.dispatchEvent(keyup("Enter"));
    run();
    expect(composer.focus).not.toHaveBeenCalled();
  });

  it("gives up when the window loses focus or the page is hidden", () => {
    for (const [target, type] of [["keys", "blur"], ["page", "visibilitychange"]] as const) {
      const s = setup("hello");
      focusDraftAfterRelease("hello", "Enter", s.env);
      s[target].dispatchEvent(new Event(type));
      expect(s.listening()).toBe(0);
      s.keys.dispatchEvent(keyup("Enter"));
      s.run(3);
      expect(s.composer.focus).not.toHaveBeenCalled();
    }
  });

  it("gives up after the frame budget when the key is never released", () => {
    const { composer, env, run, frames, listening } = setup("hello");
    focusDraftAfterRelease("hello", "Enter", env);
    run(COMPOSER_WAIT_FRAMES + 1);
    expect(frames).toHaveLength(0);
    expect(listening()).toBe(0);
    expect(composer.focus).not.toHaveBeenCalled();
  });
});

describe("keyboard handling", () => {
  const options: CommandOption[] = [
    { kind: "go", key: "a", label: "A", icon: "chat", to: "/" },
    { kind: "go", key: "b", label: "B", icon: "chat", to: "/b", disabled: "no" },
    { kind: "go", key: "c", label: "C", icon: "chat", to: "/c" },
    { kind: "ask", key: "ask", text: "hi", who: "Bracken" },
  ];

  it("moves down and up, skipping disabled options and wrapping", () => {
    expect(commandKey("ArrowDown", options, "a")).toEqual({ active: "c" });
    expect(commandKey("ArrowDown", options, "ask")).toEqual({ active: "a" });
    expect(commandKey("ArrowUp", options, "c")).toEqual({ active: "a" });
    expect(commandKey("ArrowUp", options, "a")).toEqual({ active: "ask" });
    expect(commandKey("ArrowDown", options, undefined)).toEqual({ active: "a" });
  });

  it("jumps to the ends", () => {
    expect(commandKey("Home", options, "ask")).toEqual({ active: "a" });
    expect(commandKey("End", options, "a")).toEqual({ active: "ask" });
  });

  it("activates the active option on Enter, never a disabled one", () => {
    expect(commandKey("Enter", options, "c")).toEqual({ activate: options[2] });
    expect(commandKey("Enter", options, "b")).toBeUndefined();
  });

  it("closes on Escape and ignores other keys", () => {
    expect(commandKey("Escape", options, "a")).toEqual({ close: true });
    expect(commandKey("a", options, "a")).toBeUndefined();
    expect(commandKey("ArrowDown", [], undefined)).toBeUndefined();
  });

  it("opens on ⌘K or Ctrl+K only", () => {
    const key = (k: string, mods: Partial<KeyboardEvent> = {}) => isCommandShortcut({ key: k, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...mods });
    expect(key("k", { metaKey: true })).toBe(true);
    expect(key("K", { ctrlKey: true })).toBe(true);
    expect(key("k")).toBe(false);
    expect(key("k", { metaKey: true, shiftKey: true })).toBe(false);
    expect(key("j", { ctrlKey: true })).toBe(false);
  });
});

describe("workspace search", () => {
  let fetch: ReturnType<typeof vi.fn<(q: string, signal: AbortSignal) => Promise<SearchResponse>>>;
  let states: WorkspaceState[];
  let search: WorkspaceSearch;
  const response = (query: string, ...titles: string[]): SearchResponse => ({ query, results: titles.map((t, i) => result(`${query}-${i}`, t)), truncated: false });

  beforeEach(() => {
    vi.useFakeTimers();
    fetch = vi.fn();
    states = [];
    search = new WorkspaceSearch(fetch, state => states.push(state));
  });
  afterEach(() => vi.useRealTimers());

  it("waits for typing to pause and sends one request", async () => {
    fetch.mockResolvedValue(response("pricing", "Competitor pricing scan"));
    for (const text of ["pr", "pri", "pric", "pricing"]) search.update(text);
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS - 1);
    expect(fetch).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(fetch).toHaveBeenCalledExactlyOnceWith("pricing", expect.any(AbortSignal));
    expect(states.at(-1)).toEqual({ status: "done", results: [expect.objectContaining({ title: "Competitor pricing scan" })] });
  });

  it("never calls the server below the minimum", async () => {
    search.update("p");
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS * 2);
    expect(fetch).not.toHaveBeenCalled();
    expect(states).toEqual([{ status: "idle" }]);
  });

  it("aborts the stale request before sending the next, and drops its late answer", async () => {
    let finishFirst!: (value: SearchResponse) => void;
    fetch.mockImplementationOnce(() => new Promise(resolve => { finishFirst = resolve; }));
    fetch.mockResolvedValueOnce(response("pricing", "Pricing watch"));
    search.update("pri");
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
    const first = fetch.mock.calls[0][1];
    search.update("pricing");
    expect(first.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
    finishFirst(response("pri", "Stale"));
    await vi.advanceTimersByTimeAsync(0);
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(fetch.mock.calls[1][1].aborted).toBe(false);
    expect(states.filter(s => s.status === "done")).toEqual([{ status: "done", results: [expect.objectContaining({ title: "Pricing watch" })] }]);
  });

  it("stops aborting the request in flight when the bar closes", async () => {
    fetch.mockImplementation(() => new Promise(() => {}));
    search.update("pricing");
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
    search.stop();
    expect(fetch.mock.calls[0][1].aborted).toBe(true);
  });

  it("treats 429 quietly: keeps the last results and does not retry", async () => {
    fetch.mockResolvedValueOnce(response("pricing", "Pricing watch"));
    fetch.mockRejectedValueOnce(new ApiError(429, "busy"));
    search.update("pricing");
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
    search.update("pricing scan");
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS * 10);
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(states.at(-1)).toEqual({ status: "done", results: [expect.objectContaining({ title: "Pricing watch" })] });
    expect(states).not.toContainEqual({ status: "error" });
  });

  it("reports other failures so the Workspace group can say search is unavailable", async () => {
    fetch.mockRejectedValueOnce(new ApiError(500, "boom"));
    search.update("pricing");
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
    expect(states.at(-1)).toEqual({ status: "error" });
  });
});
