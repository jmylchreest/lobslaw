import type { Bot, InboxItem, ReportReference, TaskApproval } from "../api";
import { sourceSubject } from "../sourceBlocks";
import { date, type Artifact, type Delivery, type Job, type Snapshot } from "./model";

type SessionActivity = { ask?: unknown; busy?: boolean };
const MINUTE = 60_000;
const HOUR_MINUTES = 60;

/** A clock time in the reader's own locale, so 12- or 24-hour follows their browser. */
export const clock = (value: string | number, timeZone?: string) => new Date(value).toLocaleTimeString([], { hour: "numeric", minute: "2-digit", timeZone });

/** How long ago something happened: minutes within the hour, the clock time today, the date before that. */
export function age(value: string) {
  const mins = Math.max(0, Math.floor((Date.now() - Date.parse(value)) / MINUTE));
  if (mins < 1) return "Just now";
  if (mins < HOUR_MINUTES) return `${mins}m ago`;
  return new Date(value).toDateString() === new Date().toDateString()
    ? clock(value)
    : date(value);
}

export const HEARTH_GUIDE = "https://github.com/jmylchreest/lobslaw/blob/main/web/HEARTH.md";

export const botName = (bots: Bot[], id: string) => bots.find(bot => bot.id === id)?.display_name || id || "Hob";

export type InboxSummary = ReturnType<typeof inboxSummary>;

export function groupDeliveries(deliveries: readonly Delivery[]) {
  const groups = new Map<string, Delivery[]>();
  const newestFirst = [...deliveries].sort((a, b) => Date.parse(b.date) - Date.parse(a.date));
  for (const delivery of newestFirst) {
    // Only saved reports repeat; reminders and monitor alerts share titles but are separate events.
    const key = JSON.stringify(delivery.artifact ? [delivery.team, delivery.bot, delivery.title] : [delivery.id]);
    const versions = groups.get(key);
    if (versions) versions.push(delivery);
    else groups.set(key, [delivery]);
  }
  return [...groups.values()].map(versions => ({
    latest: versions[0],
    versions,
    label: versions[0].title + (versions.length > 1 ? ` · ${versions.length} versions` : ""),
  }));
}

export const isActiveJob = (job: Pick<Job, "state">) => ["queued", "admitted", "working"].includes(job.state);

/** A job waiting for approval, or whose outcome is uncertain, needs the person to look at it. */
export const needsReview = (job: Pick<Job, "state">) => job.state === "waiting" || job.state === "uncertain";

export function inboxSummary(state: Snapshot | undefined, team: string | undefined, bots: Bot[], approvals: TaskApproval[], sessions: Record<string, SessionActivity>) {
  const entries = (state?.deliveries || []).filter(d => !team || d.team === team);
  const waiting = (state?.jobs || []).filter(j => needsReview(j) && (!team || j.team === team));
  const requests = approvals.filter(a => a.state === "TASK_APPROVAL_STATE_WAITING" && bots.some(b => a.actor === `bot:${b.id}`));
  const otherApprovals = requests.filter(a => !waiting.some(j => j.task === a.id));
  const prompts = bots.filter(b => sessions[b.id]?.ask);
  return { entries, waiting, requests, otherApprovals, prompts,
    // Repeated deliveries show as one card, so they count once.
    unread: groupDeliveries(entries.filter(d => !d.archived)).filter(group => group.versions.some(d => !d.read)).length,
    needsYou: waiting.length + otherApprovals.length + prompts.length };
}

/** The sample workshop's permission request: the only kind that may be answered in one click. */
export const isSampleRequest = (job: Pick<Job, "state" | "task"> | undefined, demo: boolean | undefined) =>
  !!demo && job?.state === "waiting" && job.task === "sample";

// A pending request's name and plain summary, worded the same on every surface that shows it.
export function requestCopy({ name, job, approval, demo }: {
  name: string;
  job?: Pick<Job, "title" | "state" | "task">;
  approval?: Pick<TaskApproval, "state" | "operation">;
  demo?: boolean;
}) {
  if (job?.state === "uncertain" || approval?.state === "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN") {
    return { heading: `${name}’s last step may have run`, detail: `Check what happened${job ? ` to ${job.title}` : ""} before running it again.` };
  }
  if (isSampleRequest(job, demo)) {
    return { heading: `${name} wants to open Sample notebook`, detail: `Read-only, for ${job!.title} only. The job is paused.` };
  }
  const operation = sourceSubject(approval?.operation?.summary || "")
    || [approval?.operation?.action, approval?.operation?.resource].filter(Boolean).join(" ");
  const paused = job ? `${job.title} is paused until you decide.` : "The task is paused until you decide.";
  return { heading: `${name} needs your approval`, detail: operation ? `${operation.replace(/[.\s]+$/, "")}. ${paused}` : paused };
}

export function hobRole(bot: Pick<Bot, "description" | "is_coordinator">) {
  return bot.description || (bot.is_coordinator ? "Chief of staff" : "Specialist");
}

export type HobStatus = "Needs you" | "Working" | "Available" | "Off duty";

export function hobStatus(bot: Bot, state: Snapshot | undefined, approvals: TaskApproval[], sessions: Record<string, SessionActivity>, work: InboxItem[]): HobStatus {
  if (!bot.enabled) return "Off duty";
  if (sessions[bot.id]?.ask || state?.jobs?.some(j => j.bot === bot.id && needsReview(j)) || approvals.some(a => a.actor === `bot:${bot.id}` && a.state === "TASK_APPROVAL_STATE_WAITING")) return "Needs you";
  if (sessions[bot.id]?.busy || state?.jobs?.some(j => j.bot === bot.id && isActiveJob(j)) || work.some(i => i.recipient === bot.id && i.status === "claimed")) return "Working";
  return "Available";
}

/** The update for a delivery and its other versions; a single delivery keeps the original request shape. */
export function deliveryUpdate(versions: readonly Delivery[], value: { read?: boolean; archived?: boolean }) {
  const [first, ...rest] = versions;
  return first && { id: first.id, body: rest.length ? { ...value, versions: rest.map(d => d.id) } : value };
}

/** Approves a version, says so, then moves focus to what replaces the button; a refusal is said and focus stays put. */
export async function approveVersion({ approve, announce, moveFocus }: {
  approve: () => Promise<unknown>; announce: (text: string) => void; moveFocus: () => void;
}, version: number) {
  try { await approve(); }
  catch (e) { announce((e as Error).message); return; }
  announce(`Version ${version} approved.`);
  moveFocus();
}

/** A hob's Markdown as plain text: link, image, code, paired emphasis and leading heading or quote syntax go; a lone #, _ or > stays. */
export const plainText = (text: string) => text
  .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
  .replace(/`([^`\n]+)`/g, "$1")
  .replace(/(\*\*|__)(?=\S)(.+?)(?<=\S)\1/g, "$2")
  .replace(/(^|[^\w*])\*(?=\S)(.+?)(?<=\S)\*(?![\w*])/gm, "$1$2")
  .replace(/(^|[^\w])_(?=\S)(.+?)(?<=\S)_(?!\w)/gm, "$1$2")
  .replace(/^[ \t]{0,3}(?:#{1,6}[ \t]+|>[ \t]?)/gm, "")
  .trim();

/** The label every needs-you card carries, for a job's request and a task approval alike. */
export const needsYouLabel = (name: string) => `${name} needs you`;

/** A time in a list column: the clock time today, the day and month before that. */
export function listTime(value: string | number, now = new Date()) {
  const at = new Date(value);
  return at.toDateString() === now.toDateString()
    ? clock(value)
    : at.toLocaleDateString([], { day: "numeric", month: "short" });
}

export const DAY_MS = 86_400_000;
const dayStart = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
/** A hob's next scheduled run as the Team card shows it: the clock time, then today, tomorrow or the date. */
export function nextRunParts(next: string, now = new Date()) {
  const at = new Date(next);
  const days = Math.round((dayStart(at) - dayStart(now)) / DAY_MS);
  return {
    time: clock(next),
    day: days === 0 ? "today" : days === 1 ? "tomorrow" : at.toLocaleDateString([], { day: "numeric", month: "short" }),
  };
}

const BYTES_PER_KB = 1024;
/** A file's size as whole kilobytes, never less than one, as the Files list shows it. */
export const fileKilobytes = (bytes: number) => Math.max(1, Math.ceil(bytes / BYTES_PER_KB));

/** What an Inbox delivery is: its label on the reading pane and the byline verb. */
export function deliveryKind(delivery: Pick<Delivery, "artifact" | "kind">): { label: string; verb: string } {
  if (delivery.artifact) return { label: "Report", verb: "delivered a report" };
  if (delivery.kind === "reminder") return { label: "Reminder", verb: "sent a reminder" };
  if (delivery.kind === "update") return { label: "Update", verb: "sent an update" };
  return { label: "Delivery", verb: "delivered" };
}

const NOTE_TAG = "MD";
/** The type tag on an Inbox row: the saved file's format, or MD for a written note with no file. */
export const deliveryTag = (files: readonly { format: string }[] = []) => files[0]?.format.toUpperCase() || NOTE_TAG;

const listNames = (names: string[]) => names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
const NUMBER_WORDS = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine"];

/** The line under "Your team", read with the cards below it: who needs you, who is working and who is free. */
export function teamSummary(people: readonly { name: string; status: HobStatus }[]) {
  const named = (status: HobStatus) => people.filter(p => p.status === status).map(p => p.name);
  const needs = named("Needs you").length, working = named("Working"), free = named("Available");
  const lines: string[] = [];
  if (needs) lines.push(`${NUMBER_WORDS[needs] ?? needs} ${needs === 1 ? "hob needs" : "hobs need"} you.`);
  const doing = [
    working.length ? `${listNames(working)} ${working.length === 1 ? "is" : "are"} working` : "",
    free.length ? `${listNames(free)} ${free.length === 1 ? "is" : "are"} free for new work` : "",
  ].filter(Boolean);
  if (doing.length) lines.push(`${doing.join("; ")}.`);
  return lines.join(" ") || "See what’s in progress and what’s ready to read.";
}

export type ActivityKind = "Handoff" | "Finished" | "Stopped" | "Delivered" | "Needs you";
export interface ActivityRow { id: string; at: number; bot: string; text: string; link?: { to: string; label: string }; tail?: string; kind: ActivityKind }
const ACTIVITY_ROWS = 8;
const timeOf = (value?: string) => Date.parse(value || "") || 0;

/** The team's recent activity, newest first: handoffs from the activity feed, deliveries, and requests waiting on you. */
export function teamActivity({ activity, deliveries, waiting, approvals, bots, limit = ACTIVITY_ROWS }: {
  activity: readonly InboxItem[];
  deliveries: readonly Delivery[];
  waiting: readonly Job[];
  approvals: readonly TaskApproval[];
  bots: Bot[];
  limit?: number;
}) {
  const ours = new Set(bots.map(b => b.id));
  const rows: ActivityRow[] = [];
  for (const item of activity) {
    if (!ours.has(item.recipient) || !["task", "question"].includes(item.kind)) continue;
    const subject = sourceSubject(item.subject) || "assigned work";
    const sender = item.sender.startsWith("bot:") ? item.sender.slice(4) : "";
    const tail = sender && sender !== item.recipient ? ` for ${botName(bots, sender)}` : "";
    const id = `work:${item.recipient}:${item.id}`;
    const ended = timeOf(item.completed_at) || timeOf(item.created_at);
    if (item.status === "done") rows.push({ id, at: ended, bot: item.recipient, text: `finished ${subject}`, tail, kind: "Finished" });
    else if (item.status === "failed" || item.status === "cancelled") rows.push({ id, at: ended, bot: item.recipient, text: `stopped ${subject}`, tail, kind: "Stopped" });
    else rows.push({ id, at: timeOf(item.created_at), bot: item.recipient, text: `started ${subject}`, tail, kind: "Handoff" });
  }
  for (const d of deliveries) {
    if (d.archived || !ours.has(d.bot)) continue;
    rows.push({ id: `delivery:${d.id}`, at: timeOf(d.date), bot: d.bot, text: "delivered", link: { to: `/inbox/${encodeURIComponent(d.id)}`, label: d.title }, kind: "Delivered" });
  }
  for (const j of waiting) {
    if (ours.has(j.bot)) rows.push({ id: `job:${j.id}`, at: timeOf(j.created), bot: j.bot, kind: "Needs you",
      text: j.state === "uncertain" ? `needs you to check what happened to ${j.title}` : `paused ${j.title} until you decide` });
  }
  for (const a of approvals) {
    const bot = a.actor.replace(/^bot:/, "");
    if (ours.has(bot)) rows.push({ id: `task:${a.id}`, at: timeOf(a.createdAt), bot, text: "is waiting for your approval", kind: "Needs you" });
  }
  return rows.sort((a, b) => b.at - a.at).slice(0, limit);
}

const WEEK_DAYS = 7;
/** Clock today, weekday within a week, else day and month. */
export function fileTime(value: string, now = new Date()) {
  const at = new Date(value);
  const days = Math.round((dayStart(now) - dayStart(at)) / DAY_MS);
  if (days <= 0) return clock(value);
  if (days < WEEK_DAYS) return at.toLocaleDateString([], { weekday: "long" });
  return at.toLocaleDateString([], { day: "numeric", month: "long", year: at.getFullYear() === now.getFullYear() ? undefined : "numeric" });
}

export type FileShow = "all" | "unread" | "archived";
export interface FileQuery { show: FileShow; search: string; format: string; bot: string; sort: "newest" | "oldest" }
export interface FileItem {
  key: string; to: string; title: string; bot: string; date: string; format: string;
  version?: number; approved: boolean; archived: boolean; unread: Delivery[];
}

const FORMAT_NAMES: Record<string, string> = { pdf: "PDF", csv: "CSV", md: "Markdown" };
const formatName = (format: string) => FORMAT_NAMES[format] || format.toUpperCase();

function artifactFile(artifact: Artifact, deliveries: readonly Delivery[], { search, format }: FileQuery) {
  const latest = artifact.versions.at(-1)!;
  const files = latest.files || [];
  const match = artifact.versions.some(v =>
    (!format || (format === "note" ? !v.files?.length : v.files?.some(f => f.format === format))) &&
    [artifact.title, v.text, ...(v.files || []).map(f => f.name)].some(t => t.toLowerCase().includes(search)));
  // A full Inbox clears archived entries only, so none left means archived.
  const archived = deliveries.every(d => d.archived);
  const item: FileItem = {
    key: `artifact:${artifact.id}`, to: `/artifacts/${encodeURIComponent(artifact.id)}`,
    title: artifact.title, bot: artifact.bot, date: latest.date,
    format: files.map(f => formatName(f.format)).join(" · ") || "Note",
    version: latest.number > 1 ? latest.number : undefined,
    approved: latest.number === artifact.approved,
    archived,
    // A version put away unread does not mark the file unread.
    unread: deliveries.filter(d => !d.read && d.archived === archived),
  };
  return { item, match };
}

function noteFile(delivery: Delivery, { search, format }: FileQuery) {
  const item: FileItem = {
    key: `delivery:${delivery.id}`, to: `/inbox/${encodeURIComponent(delivery.id)}`,
    title: delivery.title, bot: delivery.bot, date: delivery.date, format: "Note",
    approved: false, archived: delivery.archived, unread: delivery.read ? [] : [delivery],
  };
  const match = (!format || format === "note") && [delivery.title, delivery.text].some(t => t.toLowerCase().includes(search));
  return { item, match };
}

/** The report a hob can be asked about, if its team still has that version. */
export function reportVersion(state: Pick<Snapshot, "artifacts">, team: string | undefined, bot: string, about: ReportReference) {
  const artifact = state.artifacts?.find(a => a.id === about.id && a.bot === bot && (!team || a.team === team));
  return artifact?.versions.some(v => v.number === about.version) ? artifact : undefined;
}

/** Saved files and notes for a team, filtered and split by day. */
export function fileGroups(state: Pick<Snapshot, "artifacts" | "deliveries">, team: string | undefined, query: FileQuery, now = new Date()) {
  const lower = { ...query, search: query.search.toLowerCase() };
  const artifacts = (state.artifacts || []).filter(a => a.versions.length && (!team || a.team === team));
  const sent = new Map<string, Delivery[]>(artifacts.map(a => [a.id, []]));
  // A delivery with no file listed here shows as a note.
  const notes: Delivery[] = [];
  for (const delivery of state.deliveries || []) {
    const saved = sent.get(delivery.artifact || "");
    if (saved) saved.push(delivery);
    else if (!team || delivery.team === team) notes.push(delivery);
  }
  const all = [
    ...artifacts.map(a => artifactFile(a, sent.get(a.id)!, lower)),
    ...notes.map(delivery => noteFile(delivery, lower)),
  ];
  const newest = query.sort === "newest";
  const shown = all
    .filter(({ item, match }) => match && (!query.bot || item.bot === query.bot) && item.archived === (query.show === "archived") && (query.show !== "unread" || item.unread.length > 0))
    .map(({ item }) => item)
    .sort((a, b) => (Date.parse(b.date) - Date.parse(a.date)) * (newest ? 1 : -1));
  const today = shown.filter(f => Date.parse(f.date) >= dayStart(now));
  const earlier = shown.filter(f => Date.parse(f.date) < dayStart(now));
  const days = [{ title: "Today", files: today }, { title: "Earlier", files: earlier }];
  return {
    groups: (newest ? days : days.reverse()).filter(group => group.files.length),
    unread: all.filter(({ item }) => !item.archived && item.unread.length).length,
    total: all.length,
  };
}
