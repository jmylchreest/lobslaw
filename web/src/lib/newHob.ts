import { api, ApiError, type Bot } from "../api";

export interface NewHob { group_id?: string; id: string; display_name: string; description: string; instructions: string; tools?: string[] }

/** A hob sent with no clear answer. "missing": looked since, not found. */
export interface Sent { hob: NewHob; state: "missing" | "unsure" }

export type Added =
  | { kind: "made"; bot: Bot; hob: NewHob }
  | { kind: "refused"; message: string }
  | { kind: "lost"; sent: Sent };

export type HobDraft = Pick<NewHob, "id" | "display_name" | "description" | "instructions">;

/** What Add a hob keeps for each workshop. */
export interface AddState {
  choice?: string;
  drafts: Record<string, HobDraft>;
  refusals: Record<string, string>;
  sent?: Sent & { choice: string; first?: string };
  sending?: boolean;
  arrived?: string;
}

export const emptyAdd: AddState = { drafts: {}, refusals: {} };

/** Accents are dropped, so "Zoë" is zoe. */
export const hobId = (name: string) => name.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase()
  .replace(/[^a-z0-9]+/g, "-").replace(/^-+/, "").slice(0, 63).replace(/-+$/, "");

export const sameHob = (bot: Bot, hob: NewHob) => bot.id === hob.id && bot.display_name === hob.display_name
  && bot.instructions === hob.instructions && (!hob.group_id || bot.group_id === hob.group_id);

async function look(hob: NewHob): Promise<Bot | "other" | "absent" | "unknown"> {
  try {
    const bot = await api.getBot(hob.id);
    return sameHob(bot, hob) ? bot : "other";
  } catch (error) {
    // The server answers 403 for an ID that does not exist.
    return error instanceof ApiError && (error.status === 403 || error.status === 404) ? "absent" : "unknown";
  }
}

const taken = (id: string) => `The ID ${id} is already taken. Change the name or the ID.`;

/** Adds a hob, looking before anything is sent twice or called failed. */
export async function addHob(hob: NewHob, sent?: Sent): Promise<Added> {
  if (sent) {
    const seen = await look(sent.hob);
    if (typeof seen === "object") return { kind: "made", bot: seen, hob: sent.hob };
    if (seen === "unknown") return { kind: "lost", sent: { hob: sent.hob, state: "unsure" } };
    // Not there after all: say so before sending anything.
    if (seen === "absent" && sent.state === "unsure") return { kind: "lost", sent: { hob: sent.hob, state: "missing" } };
  }
  try {
    return { kind: "made", bot: await api.createBot(hob), hob };
  } catch (error) {
    // A write can land yet still be refused, so look first.
    const seen = await look(hob);
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
      // An earlier send of this ID can land in between.
      if (typeof seen === "object" && (error.status !== 409 || sent?.hob.id === hob.id)) return { kind: "made", bot: seen, hob };
      if (error.status !== 409) return { kind: "refused", message: error.message };
      return { kind: "refused", message: typeof seen === "object" || seen === "other" || /changed/.test(error.message) ? taken(hob.id) : error.message };
    }
    if (typeof seen === "object") return { kind: "made", bot: seen, hob };
    if (seen === "other") return { kind: "refused", message: taken(hob.id) };
    return { kind: "lost", sent: { hob, state: seen === "absent" ? "missing" : "unsure" } };
  }
}
