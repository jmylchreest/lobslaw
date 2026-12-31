import { api, ApiError, type LearnedReview } from "../api";
import { REPLY_MS } from "./decisions";
import { oneLine } from "./hiddenText";
import { inTime } from "./inTime";
import type { Kept } from "./kept";

type Version = Pick<LearnedReview, "id" | "revision" | "digest">;

/** One answer. "lost": may have counted. "past": told as unknown. */
export interface Answer {
  review: LearnedReview; approve: boolean; phase: "sending" | "lost" | "past" | "accepted"; tries: number;
  /** When this was learned, by the store's own count. */
  at: number;
  /** Lost, but seen still waiting since the owner asked. */
  checked?: boolean;
}

/** What Learned keeps while the owner is on other pages. */
export interface LearnedState {
  /** By version, as a hob can use a name again. */
  answers: Readonly<Record<string, Answer>>;
  /** Counts what has been learned, to tell old reads apart. */
  clock: number;
  news?: { text: string; failed?: boolean };
  /** The idea to read again, once more is known about it. */
  look?: { id: string };
  /** Whether Learned is on screen to say its own news. */
  here?: () => boolean;
}

/** A list, and the store's count when it was asked for. */
export interface Listed { rows: LearnedReview[]; since: number }

export const noAnswers: LearnedState = { answers: {}, clock: 0 };

type Store = Kept<LearnedState>;
type Say = (text: string) => void;

/** An idea's name, quoted so it reads as a name. */
export const named = (name: string) => `“${oneLine(name)}”`;

const sentence = (text: string) => text.replace(/\.?$/, ".");

export const versionOf = ({ id, revision, digest }: Version) => `${id} ${revision} ${digest}`;

export async function readList(store: Store): Promise<Listed> {
  const since = store.get().clock;
  return { since, rows: await api.learnedReviews(inTime()) };
}

/** Whether a list from before an answer may be showing something settled. */
const outdated = (row: Version, { review, at }: Answer, since: number) =>
  at > since && row.id === review.id && BigInt(row.revision) <= BigInt(review.revision);

/** The ideas still to decide. Doubtful ones wait for a newer list. */
export function waiting(answers: LearnedState["answers"], { rows, since }: Listed) {
  const accepted = Object.values(answers).filter(({ phase }) => phase === "accepted");
  return rows.filter(row => answers[versionOf(row)]?.phase !== "accepted" && !accepted.some(answer => outdated(row, answer, since)));
}

/** Learns something about one answer, or forgets a refused one. */
function put(store: Store, review: LearnedReview, next?: Omit<Answer, "review" | "at">) {
  const key = versionOf(review);
  store.set(({ answers: { [key]: _, ...rest }, ...state }) => {
    const clock = state.clock + 1;
    return { ...state, clock, answers: next ? { ...rest, [key]: { ...next, review, at: clock } } : rest, look: { id: review.id } };
  });
}

/** Told on the page, or wherever the owner is now. */
function tell(store: Store, say: Say, text: string, failed: boolean, check = false) {
  if (store.get().here?.()) store.set(state => ({ ...state, news: { text, failed } }));
  else say(check ? `${text} Open Learned to check.` : text);
}

/** Settles lost answers by a newer list. "asked" frees one still waiting. */
export function see(store: Store, { rows, since }: Listed, say: Say, asked?: string) {
  const found: string[] = [];
  for (const answer of Object.values(store.get().answers)) {
    const { review } = answer, name = named(review.name), row = rows.find(each => each.id === review.id);
    if (answer.phase !== "lost" || answer.at > since) continue;
    if (row && versionOf(row) === versionOf(review)) {
      if (asked !== review.id) continue;
      store.set(state => ({ ...state, answers: { ...state.answers, [versionOf(review)]: { ...answer, checked: true } } }));
      tell(store, say, `${name} is still waiting, so you can choose again.`, false);
      continue;
    }
    put(store, review, { ...answer, phase: "past" });
    found.push(row ? `${name} has changed since you answered. We cannot tell whether that answer counted. Read it again before choosing.`
      : `${name} is no longer waiting. We cannot tell whether your answer settled it.`);
  }
  if (found.length) tell(store, say, found.join(" "), true);
}

/** Sends an answer. Until checked, a lost one only repeats. */
export async function answer(store: Store, review: LearnedReview, approve: boolean, say: Say) {
  const key = versionOf(review), before = store.get().answers[key];
  if (before && before.phase !== "past" && (before.phase !== "lost" || (before.approve !== approve && !before.checked))) return;
  const tries = (before?.tries ?? 0) + 1, name = named(review.name);
  store.set(state => ({ ...state, news: undefined, answers: { ...state.answers, [key]: { review, approve, phase: "sending", tries, at: state.clock } } }));

  // A later try, or what was seen since, says more.
  const current = () => { const now = store.get().answers[key]; return now?.phase === "sending" && now.tries === tries; };
  const lost = async (why = "") => {
    if (!current()) return;
    put(store, review, { approve, tries, phase: "lost" });
    tell(store, say, `We could not confirm your answer on ${name}. It may still go through.${why}`, true, true);
    // On the page, the list is read again anyway.
    if (store.get().here?.()) return;
    const list = await readList(store).catch(() => undefined);
    if (list) see(store, list, say);
  };
  const timer = setTimeout(() => void lost(), REPLY_MS);
  try {
    const { message } = await api.decideLearnedReview(review, approve);
    put(store, review, { approve, tries, phase: "accepted" });
    tell(store, say, `${name}: ${/installed and active/.test(message) ? `${sentence(message)} A hob with a set list of tools can only use a skill its list names.` : message}`, false);
  } catch (error) {
    const status = error instanceof ApiError ? error.status : 0, said = status ? ` The server said: ${sentence((error as Error).message)}` : "";
    const refused = status >= 400 && status < 500 && status !== 408;
    // Refusing a repeat says nothing about the first try.
    if (!refused || tries > 1) return await lost(said);
    if (!current()) return;
    put(store, review);
    tell(store, say, status === 409 ? `${name} has changed or was already decided.` : `Your answer on ${name} was not taken.${said}`, true);
  } finally {
    clearTimeout(timer);
  }
}
