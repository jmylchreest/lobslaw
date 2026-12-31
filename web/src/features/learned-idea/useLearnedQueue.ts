import { useRef, useState } from "react";
import { api, ApiError, type LearnedReview } from "../../api";
import { useLoad } from "../../components/ui";

/** The proposals waiting, the one on screen, and what became of each choice. */
export function useLearnedQueue() {
  const list = useLoad(api.learnedReviews);
  const [at, setAt] = useState("");
  const [seen, setSeen] = useState<Record<string, number>>({});
  const [news, setNews] = useState<{ text: string; failed?: boolean }>();
  const [deciding, setDeciding] = useState<ReadonlySet<string>>(new Set());
  const sending = useRef(new Set<string>());
  const rows = list.data ?? [];
  const current = rows.find(row => row.id === at) ?? rows[0];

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

  async function decide(review: LearnedReview, approve: boolean) {
    const { id, name } = review;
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
      const refused = error instanceof ApiError && error.status < 500 && error.status > 0;
      let text = `${name} was not decided. ${(error as Error).message}`;
      if (!refused) {
        // The reply was lost, so the choice may have landed.
        const waiting = await api.learnedReviews().then(all => all.some(row => row.id === id), () => undefined);
        text = waiting === undefined ? `The reply was lost, and we cannot tell whether ${name} was decided. Check again before choosing.`
          : waiting ? `The reply was lost and ${name} is still waiting. Read it again before choosing.`
          : `The reply was lost, but ${name} is no longer waiting.`;
      }
      setNews({ text, failed: true });
      await reread(id);
    } finally {
      sending.current.delete(id);
      setDeciding(new Set(sending.current));
    }
  }

  return {
    rows, current, news, deciding,
    loading: list.loading && !list.data, error: list.error,
    /** Changes whenever a proposal must be read and ticked afresh. */
    reading: current ? `${current.id} ${seen[current.id] ?? 0}` : "",
    reload: () => { setNews(undefined); return current ? reread(current.id) : list.reload(); },
    refresh: () => list.reload(),
    next: () => step(1), previous: () => step(-1), decide,
  };
}

export type LearnedQueue = ReturnType<typeof useLearnedQueue>;
