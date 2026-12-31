import { api, ApiError, type LearnedReview } from "../api";
import { REPLY_MS } from "./decisions";
import { oneLine } from "./hiddenText";
import type { Kept } from "./kept";

/** An answer to one version. "lost" means nobody knows if it counted. */
export interface Answer { review: LearnedReview; approve: boolean; phase: "sending" | "lost" | "accepted"; tries: number }

/** What Learned keeps while the owner is on other pages. */
export interface LearnedState {
  answers: Readonly<Record<string, Answer>>;
  news?: { text: string; failed?: boolean };
  /** The idea to read again, once more is known about it. */
  look?: { id: string };
  /** Whether Learned is on screen to say its own news. */
  here?: () => boolean;
}

export const noAnswers: LearnedState = { answers: {} };

type Store = Kept<LearnedState>;
type Say = (text: string) => void;

/** An idea's name, quoted so it reads as a name. */
export const named = (name: string) => `“${oneLine(name)}”`;

const sentence = (text: string) => text.replace(/\.?$/, ".");

/** Whether an answer was to this version, or to a later one. */
export const covers = (answer: Answer | undefined, { revision }: Pick<LearnedReview, "revision">) =>
  !!answer && BigInt(revision) <= BigInt(answer.review.revision);

function put(store: Store, id: string, answer?: Answer) {
  store.set(({ answers: { [id]: _, ...rest }, ...state }) => ({ ...state, answers: answer ? { ...rest, [id]: answer } : rest, look: { id } }));
}

/** Told on the page, or wherever the owner is now. */
function tell(store: Store, say: Say, text: string, failed: boolean, check = false) {
  if (store.get().here?.()) store.set(state => ({ ...state, news: { text, failed } }));
  else say(check ? `${text} Open Learned to check.` : text);
}

/** Settles lost answers by what is listed. Still being there proves nothing. */
export function see(store: Store, rows: readonly LearnedReview[], say: Say) {
  const found: string[] = [];
  for (const [id, answer] of Object.entries(store.get().answers)) {
    const row = rows.find(each => each.id === id), name = named(answer.review.name);
    if (answer.phase !== "lost" || (row && covers(answer, row))) continue;
    put(store, id);
    found.push(row ? `${name} has changed since you answered. We cannot tell whether that answer counted. Read it again before choosing.`
      : `${name} is no longer waiting. We cannot tell whether your answer settled it.`);
  }
  if (found.length) tell(store, say, found.join(" "), true);
}

/** Sends an answer. While unconfirmed, only the same one goes again. */
export async function answer(store: Store, shown: LearnedReview, approve: boolean, say: Say) {
  const { id } = shown, before = store.get().answers[id];
  if (before?.phase === "sending") return;
  const again = covers(before, shown) ? before : undefined;
  if (again && (again.phase === "accepted" || again.approve !== approve)) return;
  const sent: Answer = again ? { ...again, phase: "sending", tries: again.tries + 1 } : { review: { ...shown }, approve, phase: "sending", tries: 1 };
  const name = named(shown.name);
  store.set(state => ({ ...state, news: undefined, answers: { ...state.answers, [id]: sent } }));

  const held = () => { const now = store.get().answers[id]; return now?.review === sent.review ? now : undefined; };
  const lost = async (why = "") => {
    put(store, id, { ...sent, phase: "lost" });
    tell(store, say, `We could not confirm your answer on ${name}. It may still go through.${why}`, true, true);
    // On the page, the list is read again anyway.
    if (store.get().here?.()) return;
    const rows = await api.learnedReviews().catch(() => undefined);
    if (rows) see(store, rows, say);
  };
  const timer = setTimeout(() => void lost(), REPLY_MS);
  try {
    const { message } = await api.decideLearnedReview(sent.review, approve);
    if (held() || !store.get().answers[id]) put(store, id, { ...sent, phase: "accepted" });
    tell(store, say, `${name}: ${approve ? `${sentence(message)} A hob with a set list of tools can only use a skill its list names.` : message}`, false);
  } catch (error) {
    const now = held();
    // A later try, or what was seen since, says more.
    if (now?.tries !== sent.tries || now.phase === "accepted") return;
    const status = error instanceof ApiError ? error.status : 0, said = status ? ` The server said: ${sentence((error as Error).message)}` : "";
    const refused = status >= 400 && status < 500 && status !== 408;
    // Refusing a repeat says nothing about the first try.
    if (!refused || sent.tries > 1) { if (now.phase === "sending") await lost(said); return; }
    put(store, id);
    tell(store, say, status === 409 ? `${name} has changed or was already decided.` : `Your answer on ${name} was not taken.${said}`, true);
  } finally {
    clearTimeout(timer);
  }
}
