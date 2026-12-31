import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import type { LearnedReview } from "../../api";
import { useLoad } from "../../components/ui";
import type { Kept } from "../../lib/kept";
import { answer, named, readList, see, versionOf, waiting, type LearnedState } from "../../lib/learnedAnswers";

/** The proposals waiting, the one on screen, and each choice made. */
export function useLearnedQueue(kept: Kept<LearnedState>, say: (text: string) => void) {
  const { answers, news, look } = useSyncExternalStore(kept.subscribe, kept.get, kept.get);
  const list = useLoad(() => readList(kept));
  const [at, setAt] = useState("");
  const [seen, setSeen] = useState<Record<string, number>>({});
  const [opened, setOpened] = useState<{ reading: string; review: LearnedReview }>();
  const looked = useRef(look);
  const followed = useRef<LearnedReview>(undefined);
  const all = list.data?.rows ?? [];
  const rows = list.data ? waiting(answers, list.data) : [];
  const place = all.findIndex(row => row.id === at);
  const current = rows.find(row => row.id === at) ?? rows.find(row => all.indexOf(row) > place) ?? rows.at(-1);
  const reading = current ? `${current.id} ${seen[current.id] ?? 0}` : "";

  // Keeps the same proposal on screen when the list is read again.
  if (current && current.id !== at) setAt(current.id);

  const setNews = useCallback((change: (now: LearnedState["news"]) => LearnedState["news"]) => kept.set(state => ({ ...state, news: change(state.news) })), [kept]);
  useEffect(() => {
    const { pathname } = location;
    // The address changes a moment before the page goes.
    kept.set(state => ({ ...state, here: () => location.pathname === pathname }));
    return () => kept.set(state => ({ ...state, here: undefined, news: undefined }));
  }, [kept]);
  useEffect(() => { if (list.data) see(kept, list.data, say); }, [list.data, kept, say]);
  // The idea is read apart from the list, so it can show a change first.
  const ahead = !list.loading && !!current && answers[versionOf(current)]?.phase === "lost" && opened?.reading === reading && versionOf(opened.review) !== versionOf(current);
  useEffect(() => {
    if (!ahead || followed.current === opened!.review) return;
    // Once for each reading, or a list that stays behind would loop.
    followed.current = opened!.review;
    void list.reload();
  }, [ahead]);
  useEffect(() => {
    if (look === looked.current) return;
    looked.current = look;
    if (look) void reread(look.id);
  }, [look]);

  function reread(id: string) {
    setSeen(all => ({ ...all, [id]: (all[id] ?? 0) + 1 }));
    return list.reload();
  }
  function step(by: number) {
    const index = rows.findIndex(row => row.id === current?.id);
    setNews(() => undefined);
    setAt(rows[(index + by + rows.length) % rows.length].id);
  }
  function leave(id: string) {
    const index = rows.findIndex(row => row.id === id);
    const next = rows[index + 1] ?? rows[index - 1];
    setAt(now => now === id ? next?.id ?? "" : now);
  }
  function gone(row: LearnedReview) {
    leave(row.id);
    // An answer on its way has news of its own.
    if (kept.get().answers[versionOf(row)]) return;
    // A failed choice has already said why.
    setNews(now => now?.failed ? now : { text: `${named(row.name)} is no longer waiting.` });
  }

  async function reload() {
    setNews(() => undefined);
    if (!current) return list.reload();
    const { id } = current;
    const now = await readList(kept).catch(() => undefined);
    if (now) see(kept, now, say, id);
    if (now && !now.rows.some(row => row.id === id)) { gone(current); return list.reload(); }
    return reread(id);
  }

  return {
    rows, current, news, answers,
    /** The open proposal once read, else its row in the list. */
    shown: opened?.reading === reading ? opened.review : current,
    loading: list.loading && !rows.length, error: list.error,
    /** Changes whenever a proposal must be read and ticked afresh. */
    reading,
    open: useCallback((key: string, review: LearnedReview) => setOpened({ reading: key, review }), []),
    gone: (row: LearnedReview) => { gone(row); void list.reload(); },
    refresh: () => list.reload(),
    go: (id: string) => { setNews(() => undefined); setAt(id); },
    reload, next: () => step(1), previous: () => step(-1),
    decide: (review: LearnedReview, approve: boolean) => void answer(kept, review, approve, say),
  };
}

export type LearnedQueue = ReturnType<typeof useLearnedQueue>;
