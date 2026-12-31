import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import { flushSync } from "react-dom";
import { ApiError, type Bot, type BotDeleteImpact } from "../api";
import { OTHER_VERSION } from "../hearth/prefQueue";
import { onAccountLeft } from "./account";

type Roster = (update: (bots: Bot[]) => Bot[]) => void;
const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;
const said = (error: unknown) => error instanceof Error ? error.message : String(error);
const nameOf = (bot: Bot) => bot.display_name || bot.id;
const status = (error: unknown) => error instanceof ApiError ? error.status : 0;
// Without a clear no from the server, a write may have landed.
const refused = (error: unknown) => status(error) >= 400 && status(error) < 500 && status(error) !== 408;
const why = (error: unknown) => refused(error) ? said(error) : "No answer from the server.";
// A hob that has gone gets 403, not 404.
const unfindable = (error: unknown) => status(error) === 403 || status(error) === 404;

/** A stale read must not arm a later confirmation. */
export function latestOnly() { let current = 0; return { start() { const id = ++current; return { current: () => id === current }; }, cancel() { current++; } }; }

/** Held work is left to finish, so it is named apart. */
export function impactText(name: string, impact: BotDeleteImpact): string[] {
  const lines = [`Delete ${name}? ${count(impact.queued_jobs, "queued job")} and ${count(impact.schedules, "schedule")} will be cancelled.`];
  if (impact.held_jobs > 0) lines.push(`${count(impact.held_jobs, "job")} already under way ${impact.held_jobs === 1 ? "is" : "are"} left to finish.`);
  return lines;
}

// Kept here so leaving the page does not forget a change in flight.
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => { listeners.add(listener); return () => { listeners.delete(listener); }; };
const changed = () => listeners.forEach(listener => listener());
const writing = new Set<string>();
const writes = new Map<string, number>();
function mark(key: string, on: boolean) {
  if (on) writing.add(key); else writing.delete(key);
  writes.set(key, (writes.get(key) ?? 0) + 1);
  changed();
}
export const useWriting = (key: string) => useSyncExternalStore(subscribe, () => writing.has(key), () => false);

// Deleting or deleted here, so no list read may bring them back.
const gone = new Set<string>();
const identity = (bot: Bot) => `${bot.id} ${bot.created_at ?? ""}`;
export const stillHere = (bot: Bot) => !gone.has(identity(bot));

/** A list read must not undo a change still being sent. */
export const keepChanging = (read: Bot[], roster: Bot[]) => read.map(bot => writing.has(bot.id) ? roster.find(other => other.id === bot.id) ?? bot : bot);

/** Puts the server's copy in the roster, only if it differs. */
function adopt(setRoster: Roster, roster: Bot | undefined, fresh: Bot) {
  if (roster && JSON.stringify(roster) !== JSON.stringify(fresh)) setRoster(bots => bots.map(other => other.id === fresh.id ? fresh : other));
}

/** Reads one hob again, giving way to any change made meanwhile. */
export async function readHob(bot: Bot, deps: { getBot: (id: string) => Promise<Bot>; setRoster: Roster }, current: () => boolean) {
  const before = writes.get(bot.id);
  const fresh = await deps.getBot(bot.id);
  if (current() && !writing.has(bot.id) && writes.get(bot.id) === before) adopt(deps.setRoster, bot, fresh);
}

/** The hob read afresh on opening, and when the window comes back. */
export function useFreshHob(bot: Bot | undefined, deps: { getBot: (id: string) => Promise<Bot>; setRoster: Roster; lost: () => void; back: () => void }) {
  const [result, setResult] = useState<{ id: string; error?: string }>();
  const latest = useRef({ bot, deps });
  latest.current = { bot, deps };
  const reads = useRef(latestOnly());
  const id = bot?.id;
  const read = useCallback(() => {
    const { bot, deps } = latest.current;
    if (!bot) return;
    const turn = reads.current.start();
    const current = () => turn.current() && latest.current.bot?.id === bot.id;
    readHob({ ...bot }, { getBot: deps.getBot, setRoster: deps.setRoster }, current).then(
      () => { if (current()) setResult({ id: bot.id }); },
      error => {
        if (!current()) return;
        setResult({ id: bot.id, error: said(error) });
        if (unfindable(error)) deps.lost();
      },
    );
  }, []);
  useEffect(() => {
    if (!id) return;
    read();
    const back = () => { if (document.hidden) return; read(); latest.current.deps.back(); };
    window.addEventListener("focus", back);
    document.addEventListener("visibilitychange", back);
    return () => {
      reads.current.cancel();
      window.removeEventListener("focus", back);
      document.removeEventListener("visibilitychange", back);
    };
  }, [id, read]);
  const mine = result?.id === id ? result : undefined;
  return { fresh: !!mine && !mine.error, error: mine?.error, retry: read };
}

/** Shows the change at once; if it fails, asks the server again. */
export async function changeHob(bot: Bot, enabled: boolean, deps: {
  updateBot: (id: string, patch: Partial<Bot>) => Promise<Bot>; getBot: (id: string) => Promise<Bot>;
  setRoster: Roster; setMessage: (message: string) => void; reload: () => Promise<void>;
}, words: { done: string; refused: string }): Promise<void> {
  // One at a time, as each needs the last one's revision.
  if (writing.has(bot.id)) return;
  mark(bot.id, true);
  const show = (change: (now: Bot) => Bot) => deps.setRoster(bots => bots.map(other => other.id === bot.id ? change(other) : other));
  // Once deleted, only the delete has anything left to say.
  const say = (message: string) => { if (stillHere(bot)) deps.setMessage(message); };
  say("");
  show(now => ({ ...now, enabled }));
  try {
    const saved = await deps.updateBot(bot.id, { revision: bot.revision, enabled });
    show(now => ({ ...now, ...saved }));
    say(words.done);
  } catch (error) {
    try {
      const now = await deps.getBot(bot.id);
      show(() => now);
      say(now.enabled === enabled ? words.done
        : `${words.refused} ${status(error) === 409 ? "They had changed meanwhile, so try again." : why(error)}`);
    } catch (unread) {
      // Take back only our own change, never over anything newer.
      show(now => now.revision === bot.revision ? { ...now, enabled: bot.enabled } : now);
      say(unfindable(unread) ? `${nameOf(bot)} could not be found. They may have been deleted.`
        : refused(error) ? `${words.refused} ${said(error)}`
        : `Could not tell whether the change to ${nameOf(bot)} was saved.`);
      void deps.reload();
    }
  } finally {
    mark(bot.id, false);
  }
}

/** The hob leaves at once; only the list says whether it stayed. */
export async function removeHob(bot: Bot, deps: {
  deleteBot: (id: string) => Promise<unknown>; listBots: () => Promise<Bot[]>;
  setRoster: Roster; reload: () => Promise<void>; leave: () => void; setMessage: (message: string) => void; wait?: () => Promise<void>;
}): Promise<void> {
  const name = nameOf(bot);
  const without = (bots: Bot[]) => bots.filter(other => other.id !== bot.id);
  const back = (now: Bot) => deps.setRoster(bots => [...without(bots), now].sort((a, b) => a.id.localeCompare(b.id)));
  deps.setMessage("");
  gone.add(identity(bot));
  deps.leave();
  deps.setRoster(without);
  const look = async () => { try { return await deps.listBots(); } catch { return undefined; } };
  const restore = (now: Bot) => { gone.delete(identity(bot)); back(now); };
  const unknown = `Could not tell whether ${name} was deleted.`;
  try {
    await deps.deleteBot(bot.id);
    deps.setMessage(`${name} deleted`);
  } catch (error) {
    let list = await look();
    let now = list?.find(other => other.id === bot.id);
    if (list && !now) {
      deps.setMessage(unfindable(error) ? `${name} had already been deleted.`
        : status(error) ? `${name} deleted, but some of their work may not be cancelled. ${said(error)}`
        : `${name} deleted`);
    } else if (refused(error)) {
      restore(now ?? bot);
      deps.setMessage(now || !unfindable(error) ? `${name} was not deleted. ${why(error)}` : unknown);
    } else {
      // The delete may still be running, so look once more.
      restore(now ?? bot);
      deps.setMessage(`Could not tell yet whether ${name} was deleted. Looking again…`);
      await (deps.wait ?? (() => new Promise<void>(done => setTimeout(done, 5000))))();
      // Pressed again meanwhile, so that one reports.
      if (!stillHere(bot)) return;
      list = await look();
      now = list?.find(other => other.id === bot.id);
      if (list && !now) {
        gone.add(identity(bot));
        deps.setRoster(without);
        deps.setMessage(`${name} deleted`);
      } else deps.setMessage(now ? `${name} was not deleted. ${why(error)}` : unknown);
    }
  }
  await deps.reload();
}

/** A note being written. `sent` holds each text still without a clear answer. */
export interface NoteDraft { text: string; from: string; sent?: string[] }

// Unsaved notes last while the console is open.
const drafts = new Map<string, NoteDraft>();
export const keptNote = (key: string) => drafts.get(key);
export const useNoteDraft = (key: string) => useSyncExternalStore(subscribe, () => keptNote(key), () => undefined);
export function keepNote(key: string, draft: NoteDraft | undefined) {
  if (draft) drafts.set(key, draft); else drafts.delete(key);
  changed();
}
onAccountLeft(() => { drafts.clear(); changed(); });

/** The box's text, what it was written over, and any newer note. */
export function noteView(draft: NoteDraft | undefined, saved: string): { text: string; from: string; newer?: string } {
  if (!draft || draft.text === saved || draft.text === draft.from && !draft.sent) return { text: saved, from: saved };
  // Our own text, saved, is never someone else's.
  const from = draft.sent?.includes(saved) ? saved : draft.from;
  return { text: draft.text, from, newer: saved !== from ? saved : undefined };
}

/** Whether a draft is saved, with nothing still on its way. */
export const noteLanded = (draft: NoteDraft | undefined, saved: string) => draft?.text === saved && !draft.sent;

export const noteKey = (user: string, bot: string) => `note:${user}/${bot}`;

// What each save replaces, until the page reads any other note.
const replacing = new Map<string, string>();

/** Reading our own text on the page is as good as an answer. */
export function notesRead(user: string, notes: Record<string, string>) {
  const start = noteKey(user, ""), read = (key: string) => notes[key.slice(start.length)] || "";
  for (const [key, over] of replacing) if (key.startsWith(start) && read(key) !== over) replacing.delete(key);
  for (const [key, draft] of drafts) {
    if (!key.startsWith(start)) continue;
    const note = read(key), at = draft.sent?.lastIndexOf(note) ?? -1;
    // The note it began from may only be an old read.
    if (at < 0 || note === draft.from) continue;
    const since = draft.sent!.slice(at + 1);
    keepNote(key, { text: draft.text, from: note, sent: since.length ? since : undefined });
  }
}

/** A note, and the save it was read from where the server says. */
export interface ReadNote { note: string; revision?: string }

/** The later of the page's note and one just saved over another. */
export function laterNote(page: ReadNote, saved: ReadNote, over: string | undefined): string {
  // Unnumbered, the page's is old only if still the one replaced.
  const old = page.revision && saved.revision ? BigInt(page.revision) < BigInt(saved.revision) : page.note === over;
  return old ? saved.note : page.note;
}

/** Saves a note over the one it was written from, never over a newer one. */
export async function saveNote(key: string, name: string, saved: string, deps: {
  read: () => Promise<ReadNote & { checksNotes?: boolean }>; post: (text: string, from: string) => Promise<{ revision?: string }>;
  show: (saved: ReadNote, over: string | undefined) => void; reload: () => Promise<void>; setMessage: (message: string) => void;
}): Promise<void> {
  if (writing.has(key)) return;
  const draft = drafts.get(key), { text, from, newer } = noteView(draft, saved);
  const done = `Notes for ${name} saved`, failed = `Notes for ${name} were not saved.`;
  if (newer !== undefined) return deps.setMessage("Choose which note to keep first.");
  // The page's note and the draft's move together, or one looks newer.
  const settle = (now: ReadNote | undefined, next: (draft: NoteDraft) => NoteDraft) => flushSync(() => {
    if (now) deps.show(now, replacing.get(key));
    const latest = drafts.get(key);
    if (latest) keepNote(key, next(latest));
  });
  const earlier = draft?.sent;
  // Already settled if it was read back or a newer one chosen.
  const landed = (latest: NoteDraft): NoteDraft => latest.sent?.includes(text) ? { text: latest.text, from: text } : latest;
  const left = (latest: NoteDraft): NoteDraft => {
    const sent = latest.sent?.filter((_, at, all) => at !== all.lastIndexOf(text));
    return { ...latest, sent: sent?.length ? sent : undefined };
  };
  if (draft) keepNote(key, { text, from, sent: [...earlier ?? [], text] });
  replacing.set(key, from);
  mark(key, true);
  deps.setMessage("");
  try {
    let took: { revision?: string };
    try { took = await deps.post(text, from); }
    catch (error) {
      const now = await deps.read().catch(() => undefined);
      const conflict = status(error) === 409, older = !!now && !now.checksNotes;
      if (now?.note === text) settle(now, landed);
      // Not saved. A newer note now shows beside this one.
      else if (refused(error)) settle(conflict ? now : undefined, left);
      await deps.reload();
      return deps.setMessage(now?.note === text ? done
        : !refused(error) ? `Could not tell whether notes for ${name} were saved. Saving again is safe.`
        : conflict ? `${failed} The saved note changed${earlier ? ", perhaps by your earlier try." : " elsewhere."}`
        // Refusing this try says nothing about one whose reply was lost.
        : earlier ? `Your earlier try may have saved, so check the note first. This one was refused: ${older ? "this page and this node are on different versions, so reload the page" : said(error)}.`
        : older ? OTHER_VERSION : `${failed} ${said(error)}`);
    }
    settle({ note: text, revision: took.revision }, landed);
    await deps.reload();
    deps.setMessage(done);
  } finally {
    replacing.delete(key);
    mark(key, false);
  }
}
