import { api, ApiError, type Bot } from "../api";
import { replyLost } from "../hearth/sent";
import { inTime } from "./inTime";

export interface NewHob { group_id?: string; id: string; display_name: string; description: string; instructions: string; tools?: string[] }

/** A hob sent with no clear answer. "missing": looked since, not found. */
export interface Sent { hob: NewHob; state: "missing" | "unsure" }

export type Added =
  | { kind: "made"; bot: Bot; hob: NewHob }
  /** "settled" is the ID whose sends can no longer land. */
  | { kind: "refused"; message: string; settled?: string }
  | { kind: "lost"; sent: Sent };

export type HobDraft = Pick<NewHob, "id" | "display_name" | "description" | "instructions">;

export interface KeptSend extends Sent { choice: string; first?: string }

/** What Add a hob keeps for each workshop. */
export interface AddState {
  choice?: string;
  drafts: Record<string, HobDraft>;
  refusals: Record<string, string>;
  /** By card: a hob that landed late, not as asked. */
  arrivals: Record<string, { id: string; name: string; message: string }>;
  /** Every send with no clear answer. One ID can have several versions. */
  sent: KeptSend[];
  /** The card being sent. */
  sending?: string;
}

export const emptyAdd: AddState = { drafts: {}, refusals: {}, arrivals: {}, sent: [] };

/** Accents are dropped, so "Zoë" is zoe. */
export const hobId = (name: string) => name.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase()
  .replace(/[^a-z0-9]+/g, "-").replace(/^-+/, "").slice(0, 63).replace(/-+$/, "");

/** The text of a draft as it is sent. */
export const asSent = (draft: HobDraft): HobDraft => ({
  id: draft.id.trim(), display_name: draft.display_name.trim() || draft.id.trim(),
  description: draft.description.trim(), instructions: draft.instructions.trim(),
});

export const sameText = (a: HobDraft, b: HobDraft) => a.id === b.id && a.display_name === b.display_name
  && a.description === b.description && a.instructions === b.instructions;

/** Whether two lists allow the same tools. An empty list allows every one. */
export function sameTools(a: readonly string[] = [], b: readonly string[] = []) {
  const allowed = new Set(b);
  return new Set(a).size === allowed.size && a.every(name => allowed.has(name));
}

const sameHob = (hob: NewHob | Bot, sent: NewHob) => sameText(hob, sent) && sameTools(hob.tools, sent.tools)
  && (!sent.group_id || hob.group_id === sent.group_id);

/** Remembers a send without forgetting other versions sent under its ID. */
export const keepSend = (sent: KeptSend[], next: KeptSend) => [
  ...sent.filter(send => !sameHob(send.hob, next.hob)).map(send => send.hob.id === next.hob.id ? { ...send, state: next.state } : send), next,
];

async function look(id: string, wanted: NewHob[]): Promise<Extract<Added, { kind: "made" }> | "other" | "absent" | "unknown"> {
  try {
    const bot = await api.getBot(id, inTime()), hob = wanted.find(want => sameHob(bot, want));
    return hob ? { kind: "made", bot, hob } : "other";
  } catch (error) {
    // The server answers 403 for an ID that does not exist.
    return error instanceof ApiError && (error.status === 403 || error.status === 404) ? "absent" : "unknown";
  }
}

/** Older nodes answer 400 when a write may still land. */
const lost = (error: unknown) => replyLost(error) || (error as ApiError).status === 408
  || (error as ApiError).status === 400 && /raft apply/.test((error as ApiError).message);

/** Adds a hob, looking before anything is sent twice or called failed. */
export async function addHob(hob: NewHob, sent: Sent[] = []): Promise<Added> {
  for (const id of new Set(sent.map(send => send.hob.id))) {
    const sends = sent.filter(send => send.hob.id === id), first = sends[0].hob;
    const seen = await look(id, sends.map(send => send.hob));
    if (typeof seen === "object") return seen;
    if (seen === "other") return { kind: "refused", message: changed(id), settled: id };
    if (seen === "unknown") return { kind: "lost", sent: { hob: first, state: "unsure" } };
    // Not there after all: say so before sending anything.
    if (sends.some(send => send.state === "unsure")) return { kind: "lost", sent: { hob: first, state: "missing" } };
  }
  try {
    return { kind: "made", bot: await api.createBot(hob, inTime()), hob };
  } catch (error) {
    const earlier = sent.map(send => send.hob).filter(other => other.id === hob.id);
    // A write can land yet still be refused, so look first.
    const seen = await look(hob.id, [hob, ...earlier]);
    const unknown = lost(error), why = (error as Error).message, conflict = !unknown && (error as ApiError).status === 409;
    const refused = (message: string, settled?: string): Added => ({ kind: "refused", message, settled });
    if (typeof seen === "object" && (!conflict || earlier.length)) return seen;
    if (typeof seen === "object" || seen === "other") return refused(earlier.length ? changed(hob.id) : unknown || conflict ? taken(hob.id) : why, hob.id);
    if (unknown) return { kind: "lost", sent: { hob, state: seen === "absent" ? "missing" : "unsure" } };
    const inUse = conflict && /changed/.test(why);
    // Refusing this try says nothing about one whose reply was lost.
    if (earlier.length) return refused(inUse
      ? `The ID ${hob.id} is in use, perhaps by the hob you sent. Look on Hobs before trying another ID.`
      : `This try was refused: ${why}.`);
    return refused(inUse ? taken(hob.id) : why);
  }
}

const taken = (id: string) => `The ID ${id} is already taken. Change the name or the ID.`;
const changed = (id: string) => `You now have a hob with the ID ${id}, but not as you sent it. Look at it on Hobs before adding another.`;
