import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError, type LearnedReview } from "../../api";
import { useLoad } from "../../components/ui";
import { oneLine } from "../../lib/hiddenText";

/** A proposal's name, quoted so it reads as a name. */
const named = (name: string) => `“${oneLine(name)}”`;

/** The proposals waiting, the one on screen, and each choice made. */
export function useLearnedQueue(say: (text: string) => void) {
  const list = useLoad(api.learnedReviews);
  const [at, setAt] = useState("");
  const [seen, setSeen] = useState<Record<string, number>>({});
  const [news, setNews] = useState<{ text: string; failed?: boolean }>();
  const [deciding, setDeciding] = useState<ReadonlySet<string>>(new Set());
  const [opened, setOpened] = useState<{ reading: string; review: LearnedReview }>();
  const sending = useRef(new Set<string>()), live = useRef(true);
  useEffect(() => { live.current = true; return () => { live.current = false; }; }, []);
  const rows = list.data ?? [];
  const current = rows.find(row => row.id === at) ?? rows[0];
  const reading = current ? `${current.id} ${seen[current.id] ?? 0}` : "";

  // Keeps the same proposal on screen when the list is read again.
  if (current && current.id !== at) setAt(current.id);

  function reread(id: string) {
    setSeen(all => ({ ...all, [id]: (all[id] ?? 0) + 1 }));
    return list.reload();
  }
  function step(by: number) {
    const index = rows.findIndex(row => row.id === current?.id);
    setNews(undefined);
    setAt(rows[(index + by + rows.length) % rows.length].id);
  }
  function leave(id: string) {
    const index = rows.findIndex(row => row.id === id);
    const next = rows[index + 1] ?? rows[index - 1];
    setAt(now => now === id ? next?.id ?? "" : now);
  }
  function gone(id: string, name: string) {
    leave(id);
    // A failed choice has already said why.
    setNews(now => now?.failed ? now : { text: `${named(name)} is no longer waiting.` });
  }

  async function decide(review: LearnedReview, approve: boolean) {
    const { id } = review, name = named(review.name);
    if (sending.current.has(id)) return;
    sending.current.add(id);
    setDeciding(new Set(sending.current));
    setNews(undefined);
    try {
      const { message } = await api.decideLearnedReview(review, approve);
      leave(id);
      setNews({ text: `${name}: ${message}` });
      await list.reload();
    } catch (error) {
      const waiting = () => api.learnedReviews().then(all => all.some(row => row.id === id), () => undefined);
      const { message } = error as Error;
      let text: string;
      if (error instanceof ApiError && error.status > 0) {
        text = error.status >= 500 && await waiting() === false
          ? `${name} is no longer waiting. The server said: ${message}`
          : `${name} was not decided. ${message}`;
      } else {
        // The reply was lost, so the choice may have landed.
        const still = await waiting();
        text = still === undefined ? `The reply was lost, and we cannot tell whether ${name} was decided. Check again before choosing.`
          : still ? `The reply was lost and ${name} is still waiting. Read it again before choosing.`
          : `The reply was lost, but ${name} is no longer waiting.`;
      }
      setNews({ text, failed: true });
      if (!live.current) say(text);
      await reread(id);
    } finally {
      sending.current.delete(id);
      setDeciding(new Set(sending.current));
    }
  }

  async function reload() {
    setNews(undefined);
    if (!current) return list.reload();
    const { id, name } = current;
    const all = await api.learnedReviews().catch(() => undefined);
    if (all && !all.some(row => row.id === id)) { gone(id, name); return list.reload(); }
    return reread(id);
  }

  return {
    rows, current, news, deciding,
    /** The open proposal once read, else its row in the list. */
    shown: opened?.reading === reading ? opened.review : current,
    loading: list.loading && !list.data, error: list.error,
    /** Changes whenever a proposal must be read and ticked afresh. */
    reading,
    open: useCallback((key: string, review: LearnedReview) => setOpened({ reading: key, review }), []),
    gone: (id: string, name: string) => { gone(id, name); void list.reload(); },
    refresh: () => list.reload(),
    go: (id: string) => { setNews(undefined); setAt(id); },
    reload, next: () => step(1), previous: () => step(-1), decide,
  };
}

export type LearnedQueue = ReturnType<typeof useLearnedQueue>;
