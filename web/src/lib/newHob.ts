import { api, ApiError, type Bot } from "../api";

export interface NewHob { group_id?: string; id: string; display_name: string; description: string; instructions: string; tools?: string[] }

/** A hob sent with no clear answer. "missing" means we have since looked and said so. */
export interface Sent { hob: NewHob; state: "missing" | "unsure" }

export type Added =
  | { kind: "made"; bot: Bot; hob: NewHob }
  | { kind: "refused"; message: string }
  | { kind: "lost"; sent: Sent };

export const hobId = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 63);

const same = (bot: Bot, hob: NewHob) => bot.id === hob.id && bot.display_name === hob.display_name
  && bot.instructions === hob.instructions && (!hob.group_id || bot.group_id === hob.group_id);

async function look(hob: NewHob): Promise<Bot | "other" | "absent" | "unknown"> {
  try {
    const bot = await api.getBot(hob.id);
    return same(bot, hob) ? bot : "other";
  } catch (error) {
    return error instanceof ApiError && error.status === 404 ? "absent" : "unknown";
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
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
      if (error.status !== 409) return { kind: "refused", message: error.message };
      const seen = await look(hob);
      // The first send can land between the look and the second.
      if (typeof seen === "object" && sent?.hob.id === hob.id) return { kind: "made", bot: seen, hob };
      return { kind: "refused", message: typeof seen === "object" || seen === "other" || /changed/.test(error.message) ? taken(hob.id) : error.message };
    }
    const seen = await look(hob);
    if (typeof seen === "object") return { kind: "made", bot: seen, hob };
    if (seen === "other") return { kind: "refused", message: taken(hob.id) };
    return { kind: "lost", sent: { hob, state: seen === "absent" ? "missing" : "unsure" } };
  }
}
