import { ApiError } from "../api";
import type { Bot } from "../api";
import type { IconName } from "./Icon";
import type { SearchKind, SearchResponse, SearchResult } from "./model";
import { HEARTH_GUIDE, hobRole, listTime } from "./presentation";
import type { Theme } from "./hearthTheme";

/** How long typing must pause before the workspace is searched. */
export const SEARCH_DEBOUNCE_MS = 200;
/** Below this many characters only local items are matched; mirrors searchQueryMinRunes in internal/hearth/search.go, checked by commandItems.test.ts. */
export const SEARCH_QUERY_MIN_RUNES = 2;
/** The server refuses longer queries (searchQueryMaxBytes, checked the same way), so the bar sends at most this many UTF-8 bytes. */
export const SEARCH_QUERY_MAX_BYTES = 200;
const HTTP_TOO_MANY_REQUESTS = 429;

/** As much of the text as fits in this many UTF-8 bytes, cut on a whole character. */
export const cutToBytes = (text: string, max: number) => text.slice(0, new TextEncoder().encodeInto(text, new Uint8Array(max)).read);

/** The query the server is sent, or "" when too short: trimmed as the server trims and cut to the byte cap on a whole character, so a long paste still searches. */
export function serverQuery(text: string) {
  const trimmed = text.trim();
  const capped = cutToBytes(trimmed, SEARCH_QUERY_MAX_BYTES).trim();
  return [...capped].length < SEARCH_QUERY_MIN_RUNES ? "" : capped;
}

export type CommandOption =
  | { kind: "go"; key: string; label: string; icon: IconName; to: string; meta?: string; disabled?: string }
  | { kind: "job"; key: string; label: string; icon: IconName; meta?: string; disabled?: string }
  | { kind: "hob"; key: string; label: string; to: string; bot: string; meta: string }
  | { kind: "result"; key: string; result: SearchResult; icon: IconName; meta: string }
  | { kind: "link"; key: string; label: string; icon: IconName; href: string }
  | { kind: "theme"; key: string; label: string; icon: IconName; theme: Theme }
  | { kind: "ask"; key: string; text: string; who: string };
export type CommandGroup = { key: string; label: string; options: CommandOption[] };

/** Where search state stands for the Workspace group. */
export type WorkspaceState =
  | { status: "idle" }
  | { status: "loading" }
  | { status: "done"; results: SearchResult[] }
  | { status: "error" };

const goTo: CommandOption[] = [
  { kind: "go", key: "go-chat", label: "Main chat", icon: "chat", to: "/" },
  { kind: "go", key: "go-board", label: "Board", icon: "board", to: "/board" },
  { kind: "go", key: "go-inbox", label: "Inbox", icon: "inbox", to: "/inbox" },
  { kind: "go", key: "go-hobs", label: "Team", icon: "hobs", to: "/hobs" },
  { kind: "go", key: "go-files", label: "Files", icon: "files", to: "/artifacts" },
  { kind: "go", key: "go-schedules", label: "Schedules", icon: "clock", to: "/schedules" },
  { kind: "go", key: "go-settings", label: "Settings", icon: "settings", to: "/settings/delivery" },
  { kind: "link", key: "go-help", label: "Help", icon: "question", href: HEARTH_GUIDE },
];

function actions(hobsOnDuty: boolean, demo: boolean, theme: Theme): CommandOption[] {
  const needsHob = hobsOnDuty ? undefined : "Add a hob first";
  const other: Theme = theme === "dark" ? "light" : "dark";
  return [
    { kind: "job", key: "act-job", label: "New job", icon: "plus", meta: needsHob, disabled: needsHob },
    { kind: "go", key: "act-schedule", label: "New schedule", icon: "clock", to: "/schedules/new", meta: needsHob, disabled: needsHob },
    { kind: "go", key: "act-monitor", label: "Add a monitor", icon: "pulse", to: "/schedules/monitor", meta: needsHob, disabled: needsHob },
    ...(demo ? [] : [{ kind: "go", key: "act-hob", label: "Add a hob", icon: "plus", to: "/bots/new" } as const]),
    { kind: "theme", key: "act-theme", label: `Switch to ${other} theme`, icon: "theme", theme: other },
  ];
}

const resultIcons: Record<SearchKind, IconName> = { artifact: "files", delivery: "inbox", job: "pulse", schedule: "clock" };
const resultKinds: Record<SearchKind, string> = { artifact: "File", delivery: "Inbox", job: "Job", schedule: "Schedule" };

const fold = (text: string) => text.toLocaleLowerCase();
const matches = (query: string, ...fields: string[]) => fields.some(field => fold(field).includes(query));

/** The bar's groups for a query: local items, hobs from the loaded bot list, the workspace (dated as the Inbox dates them), then the Ask row. */
export function commandGroups({ text, bots, coordinator, demo, theme, workspace, dateLabel = listTime }: {
  text: string; bots: Bot[]; coordinator?: Bot; demo: boolean; theme: Theme; workspace: WorkspaceState; dateLabel?: (date: string) => string;
}): CommandGroup[] {
  const query = fold(text.trim());
  const onDuty = bots.filter(b => b.enabled);
  const nameOf = (id: string) => bots.find(b => b.id === id)?.display_name || id;
  const local = (options: CommandOption[]) => options.filter(o => (o.kind === "go" || o.kind === "job" || o.kind === "link" || o.kind === "theme") && (!query || matches(query, o.label)));
  const groups: CommandGroup[] = [
    { key: "go", label: "Go to", options: local(goTo) },
    { key: "actions", label: "Actions", options: local(actions(onDuty.length > 0, demo, theme)) },
  ];
  if (!query) return groups.filter(g => g.options.length);
  groups.push({
    key: "hobs", label: "Hobs",
    options: bots.filter(b => matches(query, b.display_name || "", b.id, hobRole(b))).map(b => ({
      kind: "hob", key: `hob-${b.id}`, label: b.display_name || b.id, bot: b.id,
      to: b.id === coordinator?.id ? "/" : `/bots/${encodeURIComponent(b.id)}`, meta: b.enabled ? hobRole(b) : "Off duty",
    })),
  });
  const results = workspace.status === "done" ? workspace.results : [];
  groups.push({
    key: "workspace", label: "Workspace",
    options: results.map(result => ({
      kind: "result", key: `result-${result.type}-${result.id}`, result, icon: resultIcons[result.type],
      meta: [resultKinds[result.type], nameOf(result.bot), dateLabel(result.date)].join(" · "),
    })),
  });
  return groups.filter(g => g.options.length || g.key === "workspace" && workspace.status !== "idle");
}

/** The Ask row: always last, present whenever there is a query. */
export function askOption(text: string, coordinator?: Bot): CommandOption | undefined {
  const asked = text.trim();
  return asked && coordinator ? { kind: "ask", key: "ask", text: asked, who: coordinator.display_name || coordinator.id } : undefined;
}

// Control characters (URL parsing strips tab, CR and LF, so "/\t/host" becomes "//host") and backslashes (read as "/") can turn a path into another origin.
const unsafePathCharacters = /[\u0000-\u001f\u007f\\]/;

/** Only in-app paths: a result link must not leave the console, whatever the router would make of it. */
export function isAppPath(link: string, origin = window.location.origin) {
  if (!link.startsWith("/") || unsafePathCharacters.test(link)) return false;
  try {
    return new URL(link, origin).origin === origin;
  } catch {
    return false;
  }
}

export const enabled = (option: CommandOption) => !("disabled" in option && option.disabled);

/** What a key does in the bar's input: move the active option, activate it, close the bar, or nothing. */
export type KeyOutcome = { active: string } | { activate: CommandOption } | { close: true } | undefined;

export function commandKey(key: string, options: CommandOption[], active: string | undefined): KeyOutcome {
  const usable = options.filter(enabled);
  const at = usable.findIndex(o => o.key === active);
  switch (key) {
    case "Escape": return { close: true };
    case "ArrowDown": return usable.length ? { active: usable[(at + 1) % usable.length].key } : undefined;
    case "ArrowUp": return usable.length ? { active: usable[at <= 0 ? usable.length - 1 : at - 1].key } : undefined;
    case "Home": return usable.length ? { active: usable[0].key } : undefined;
    case "End": return usable.length ? { active: usable[usable.length - 1].key } : undefined;
    case "Enter": return at >= 0 ? { activate: usable[at] } : undefined;
    default: return undefined;
  }
}

/** ⌘K on Apple platforms, Ctrl+K elsewhere; either is accepted so a remapped keyboard still works. */
export const isCommandShortcut = (event: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey">) =>
  (event.metaKey || event.ctrlKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "k";

/** How many animation frames Ask waits, for the key's release and for main chat's seeded composer: about a second at 60 Hz. */
export const COMPOSER_WAIT_FRAMES = 60;
/** Where Ask sends the reader. */
export const MAIN_CHAT_PATH = "/";

type Listening = Pick<EventTarget, "addEventListener" | "removeEventListener">;
export type DraftFocusEnv = {
  /** Receives keyup and blur (the window). */
  keys: Listening;
  /** Receives visibilitychange (the document). */
  page: Listening;
  path: () => string;
  composer: () => Pick<HTMLTextAreaElement, "value" | "focus" | "setSelectionRange"> | null;
  frame: (next: () => void) => void;
};
const browserEnv = (): DraftFocusEnv => ({
  keys: window,
  page: document,
  path: () => window.location.pathname,
  composer: () => document.querySelector<HTMLTextAreaElement>("#hearth-main textarea.ta"),
  frame: next => void requestAnimationFrame(next),
});

/** After Ask, focus main chat's composer holding exactly the asked text, once the choosing key is up; it gives up on blur, a hidden page, leaving chat or the frame budget. */
export function focusDraftAfterRelease(text: string, heldKey: string | undefined, env: DraftFocusEnv = browserEnv()) {
  let released = !heldKey, arrived = false, framesLeft = COMPOSER_WAIT_FRAMES, done = false;
  const release = (event: Event) => {
    if ((event as KeyboardEvent).key === heldKey) released = true;
  };
  const stop = () => {
    done = true;
    if (heldKey) env.keys.removeEventListener("keyup", release);
    env.keys.removeEventListener("blur", stop);
    env.page.removeEventListener("visibilitychange", stop);
  };
  const step = () => {
    if (done) return;
    const inChat = env.path() === MAIN_CHAT_PATH;
    if (inChat) arrived = true;
    else if (arrived) return stop();
    const composer = inChat && released ? env.composer() : null;
    if (composer && composer.value === text) {
      stop();
      composer.focus();
      composer.setSelectionRange(text.length, text.length);
      return;
    }
    if (framesLeft-- <= 0) return stop();
    env.frame(step);
  };
  if (heldKey) env.keys.addEventListener("keyup", release);
  env.keys.addEventListener("blur", stop);
  env.page.addEventListener("visibilitychange", stop);
  step();
}

/** Debounced workspace search: a new query aborts the one in flight, and a 429 is quiet, keeping the last results until the query changes. */
export class WorkspaceSearch {
  private timer: ReturnType<typeof setTimeout> | undefined;
  private inFlight: AbortController | undefined;
  private last: SearchResult[] = [];

  constructor(
    private readonly fetch: (q: string, signal: AbortSignal) => Promise<SearchResponse>,
    private readonly report: (state: WorkspaceState) => void,
  ) {}

  update(text: string) {
    this.stop();
    const q = serverQuery(text);
    if (!q) {
      this.report({ status: "idle" });
      return;
    }
    this.report({ status: "loading" });
    this.timer = setTimeout(() => void this.send(q), SEARCH_DEBOUNCE_MS);
  }

  stop() {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.inFlight?.abort();
    this.inFlight = undefined;
  }

  private async send(q: string) {
    const controller = new AbortController();
    this.inFlight = controller;
    try {
      const response = await this.fetch(q, controller.signal);
      if (controller.signal.aborted) return;
      this.last = response.results;
      this.report({ status: "done", results: this.last });
    } catch (error) {
      if (controller.signal.aborted) return;
      this.report(error instanceof ApiError && error.status === HTTP_TOO_MANY_REQUESTS ? { status: "done", results: this.last } : { status: "error" });
    } finally {
      if (this.inFlight === controller) this.inFlight = undefined;
    }
  }
}
