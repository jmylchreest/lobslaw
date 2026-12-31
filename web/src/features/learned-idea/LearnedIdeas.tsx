import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { api, ApiError, type LearnedChange, type LearnedReview } from "../../api";
import { useLoad } from "../../components/ui";
import { moveFocus } from "../../lib/focus";
import { Button } from "../../ui/button";
import { CodeBlock, oneLine, reveal } from "../../ui/code-block";
import { Notice } from "../../ui/notice";
import type { LearnedQueue } from "./useLearnedQueue";
import "./learned-idea.css";

/** One proposal at a time, with a way to the others. */
export function LearnedIdeas({ queue, idea }: { queue: LearnedQueue; idea: string }) {
  const { rows, current, news, reading } = queue;
  const card = useRef<HTMLDivElement>(null);
  const shown = useRef("");

  // A decision takes its buttons with it, so focus stays on the card.
  useLayoutEffect(() => {
    if (shown.current && shown.current !== reading) moveFocus(null, card.current ?? document.getElementById("hearth-main"));
    shown.current = reading;
  }, [reading]);

  return <div className="hb-learned">
    {/* Always present, so a new message is announced. */}
    <div role="status">{news && !news.failed && <p className="hb-learned-news">{news.text}</p>}</div>
    {news?.failed && <Notice>{news.text}</Notice>}
    <div className="hb-learned-card" ref={card} tabIndex={-1} role="group" aria-label={current ? oneLine(current.name) : "Proposals"}>
      {queue.error ? <Notice action={<Button onClick={() => void queue.refresh()}>Try again</Button>}>{queue.error.message}</Notice>
        : queue.loading ? <p role="status">Reading what there is to learn…</p>
        : !current ? <div className="hb-learned-empty"><p>No proposals are waiting for you.</p><Button onClick={() => void queue.refresh()}>Check again</Button></div>
        : <>
          <div className="hb-learned-bar">
            <p>{rows.length > 1 ? `Proposal ${rows.indexOf(current) + 1} of ${rows.length}` : "One proposal waiting"}</p>
            {rows.length > 1 && <>
              <Button onClick={queue.previous}>Previous</Button>
              <Button onClick={queue.next}>Next</Button>
            </>}
            <Button onClick={() => void queue.reload()}>Read it again</Button>
          </div>
          <Idea key={reading} id={current.id} idea={idea} busy={queue.deciding.has(current.id)} onDecide={queue.decide} onGone={queue.refresh} />
        </>}
    </div>
  </div>;
}

function Idea({ id, idea, busy, onDecide, onGone }: {
  id: string; idea: string; busy: boolean; onDecide: (review: LearnedReview, approve: boolean) => void; onGone: () => void;
}) {
  const { data, error, reload } = useLoad(() => api.learnedReview(id), [id]);
  const gone = error instanceof ApiError && (error.status === 404 || error.status === 409);
  // The list is out of date if this one has gone.
  useEffect(() => { if (gone) onGone(); }, [gone]);
  if (gone) return <Notice>This one has already been decided, or has changed.</Notice>;
  if (error) return <Notice action={<Button onClick={() => void reload()}>Try again</Button>}>{error.message}</Notice>;
  if (!data) return <p role="status">Opening the proposal…</p>;
  return <Proposal review={data} idea={idea} busy={busy} onDecide={onDecide} />;
}

const texts = (content: LearnedChange) => [content.description ?? "", content.body ?? "", content.rationale ?? "", ...Object.entries(content.files ?? {}).flat()];

export function Proposal({ review, idea, busy, onDecide }: {
  review: LearnedReview; idea: string; busy: boolean; onDecide: (review: LearnedReview, approve: boolean) => void;
}) {
  const [read, setRead] = useState(false);
  const why = useId();
  const change = review.pending;
  const hidden = [review.name, ...texts(review), ...(change ? texts(change) : [])].some(text => reveal(text) !== text);
  const choose = (approve: boolean) => { if (read) onDecide(review, approve); };

  return <>
    <div className="hb-learned-head">
      <h2>{oneLine(review.name)}</h2>
      {change?.rationale && <p className="hb-learned-text"><strong>Why:</strong> {reveal(change.rationale)}</p>}
    </div>
    {hidden && <Notice standing>Some characters here are hidden or reorder text. They are shown as codes, like {"\\u{202e}"}.</Notice>}
    <div className="hb-learned-sides">
      {change && <Side title={review.active ? "Now" : "First version, not in use"} content={review} against={change} old />}
      <Side title={idea} content={change ?? review} against={change && review} />
    </div>
    <details className="hb-learned-record">
      <summary>Record details</summary>
      <dl>
        <dt>Proposed by</dt><dd>{oneLine(review.author || "not recorded")}</dd>
        <dt>Revision</dt><dd>{review.revision}</dd>
        <dt>Digest</dt><dd>{review.digest}</dd>
        <dt>Source turn</dt><dd>{oneLine(review.turnId || "not recorded")}</dd>
        {change && <><dt>Change’s source turn</dt><dd>{oneLine(change.turnId || "not recorded")}</dd></>}
      </dl>
    </details>
    <div className="hb-learned-choose">
      <label><input type="checkbox" checked={read} disabled={busy} onChange={e => setRead(e.target.checked)} /> I have read the instructions and every file above.</label>
      <p id={why}>{review.active ? "The version you approved stays in use unless you keep this one." : "It is not in use unless you keep it."}{!read && " Tick the box to choose."}</p>
      <div>
        <Button disabled={!read} busy={busy} describedBy={why} onClick={() => choose(false)}>No thanks</Button>
        <Button tone="primary" disabled={!read} busy={busy} describedBy={why} onClick={() => choose(true)}>Good idea, keep it</Button>
      </div>
    </div>
  </>;
}

/** One version, in full. */
function Side({ title, content, against, old }: { title: string; content: LearnedChange; against?: LearnedChange; old?: boolean }) {
  const heading = useId();
  const files = Object.entries(content.files ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const mark = (name: string, body: string) => {
    if (!against) return "";
    const other = against.files?.[name];
    if (other === undefined) return old ? "removed by this change" : "new";
    return other === body ? "unchanged" : old ? "" : "changed";
  };
  return <section className={`hb-learned-side${old ? "" : " idea"}`} aria-labelledby={heading}>
    <h3 id={heading}>{title}</h3>
    {content.description ? <p className="hb-learned-text">{reveal(content.description)}</p> : <p>No description.</p>}
    <h4>Instructions</h4>
    {content.body ? <CodeBlock>{reveal(content.body)}</CodeBlock> : <p>No instructions.</p>}
    {!files.length && <p>No files.</p>}
    {files.map(([name, body]) => <div key={name} className="hb-learned-file">
      <h4>File: {oneLine(name)}{mark(name, body) && <span> ({mark(name, body)})</span>}</h4>
      {body ? <CodeBlock>{reveal(body)}</CodeBlock> : <p>An empty file.</p>}
    </div>)}
  </section>;
}
