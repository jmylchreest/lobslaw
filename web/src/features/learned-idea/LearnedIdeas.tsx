import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
import { api, ApiError, type LearnedChange, type LearnedReview } from "../../api";
import { useLoad } from "../../components/ui";
import { moveFocus } from "../../lib/focus";
import { oneLine, reveal } from "../../lib/hiddenText";
import { diffLines, type LineDiff } from "../../lib/lineDiff";
import { Button } from "../../ui/button";
import { Menu } from "../../ui/menu";
import { Notice } from "../../ui/notice";
import { Body, FirstChange } from "./Body";
import { count, linesOf, prose } from "./text";
import type { LearnedQueue } from "./useLearnedQueue";
import { currentTitle, provenance } from "./words";
import "./learned-idea.css";

type HobOf = (author: string | undefined) => string | undefined;

/** One proposal at a time, with a way to the others. */
export function LearnedIdeas({ queue, hobOf }: { queue: LearnedQueue; hobOf: HobOf }) {
  const { rows, current, news, reading } = queue;
  const card = useRef<HTMLDivElement>(null);
  const shown = useRef("");

  // A choice takes its buttons with it, so focus stays here.
  useLayoutEffect(() => {
    if (shown.current && shown.current !== reading) moveFocus(null, card.current ?? document.getElementById("hearth-main"));
    shown.current = reading;
  }, [reading]);

  // For buttons that may vanish once pressed.
  const then = (action: () => unknown) => () => {
    moveFocus(document.activeElement, card.current);
    void action();
  };

  return <div className="hb-learned">
    {/* Always present, so a new message is announced. */}
    <div role="status">{news && !news.failed && <p className="hb-learned-news">{news.text}</p>}</div>
    {news?.failed && <Notice>{news.text}</Notice>}
    <div className="hb-learned-card" ref={card} tabIndex={-1} role="group" aria-label={current ? oneLine(current.name) : "Proposals"}>
      {queue.error ? <Notice action={<Button onClick={then(queue.refresh)}>Try again</Button>}>{queue.error.message}</Notice>
        : queue.loading ? <p role="status">Reading what there is to learn…</p>
        : !current ? <div className="hb-learned-empty"><p>No proposals are waiting for you.</p><Button onClick={then(queue.refresh)}>Check again</Button></div>
        : <>
          <div className="hb-learned-bar">
            {rows.length > 1 ? <>
              <Menu label={`Proposal ${rows.indexOf(current) + 1} of ${rows.length}`} icon="chevron" items={rows.map(row => ({
                label: oneLine(row.name),
                detail: provenance(row, hobOf(row.author)).kind,
                onSelect: () => queue.go(row.id),
              }))} />
              <Button onClick={queue.previous}>Previous</Button>
              <Button onClick={queue.next}>Next</Button>
            </> : <p>One proposal waiting</p>}
            <Button onClick={then(queue.reload)}>Read it again</Button>
          </div>
          <Idea key={reading} reading={reading} row={current} queue={queue} hobOf={hobOf} card={card} />
        </>}
    </div>
  </div>;
}

function Idea({ reading, row, queue, hobOf, card }: {
  reading: string; row: LearnedReview; queue: LearnedQueue; hobOf: HobOf; card: RefObject<HTMLDivElement | null>;
}) {
  const { id, name } = row;
  const { data, error, reload } = useLoad(() => api.learnedReview(id), [id]);
  const gone = error instanceof ApiError && (error.status === 404 || error.status === 409);
  // The list is out of date if this one has gone.
  useEffect(() => { if (gone) queue.gone(id, name); }, [gone]);
  const { open } = queue;
  useEffect(() => { if (data) open(reading, data); }, [data, open, reading]);
  if (gone) return <Notice>This one has already been decided, or has changed.</Notice>;
  if (error) return <Notice action={<Button onClick={() => { moveFocus(document.activeElement, card.current); void reload(); }}>Try again</Button>}>{error.message}</Notice>;
  if (!data) return <p role="status">Opening the proposal…</p>;
  return <Proposal review={data} hob={hobOf(data.author)} busy={queue.deciding.has(id)} onDecide={queue.decide} />;
}

const texts = (content: LearnedChange) => [content.description ?? "", content.body ?? "", content.rationale ?? "", ...Object.entries(content.files ?? {}).flat()];

const fileOf = (content: LearnedChange, name: string) => Object.hasOwn(content.files ?? {}, name) ? content.files![name] : undefined;

/** Line changes between two versions, by file name; "" is the instructions. */
function compare(now: LearnedReview, next: LearnedChange) {
  const found = new Map<string, LineDiff | null>();
  const add = (name: string, a?: string, b?: string) => { if (a && b && a !== b) found.set(name, diffLines(linesOf(a), linesOf(b))); };
  add("", now.body, next.body);
  for (const name of Object.keys(now.files ?? {})) add(`file ${name}`, fileOf(now, name), fileOf(next, name));
  return found;
}

export function Proposal({ review, hob, busy, onDecide }: {
  review: LearnedReview; hob?: string; busy: boolean; onDecide: (review: LearnedReview, approve: boolean) => void;
}) {
  const [read, setRead] = useState(false);
  const why = useId(), warned = useId(), base = useId();
  const change = review.pending;
  const from = provenance(review, hob);
  const diffs = useMemo(() => change ? compare(review, change) : new Map<string, LineDiff | null>(), [review, change]);
  const hidden = [review.name, ...texts(review), ...(change ? texts(change) : [])].some(text => reveal(text) !== text);
  const warnings = review.warnings ?? [];
  const warns = warnings.length > 0 || review.outsideContent;
  const described = warns ? `${why} ${warned}` : why;
  const choose = (approve: boolean) => { if (read) onDecide(review, approve); };

  return <>
    <div className="hb-learned-head">
      <h2>{oneLine(review.name)}</h2>
      <p className="hb-learned-from">{from.line}</p>
    </div>
    {warns && <div className="hb-learned-warnings" id={warned} role="note" aria-label="Before you choose">
      <h3>Before you choose</h3>
      <ul>
        {warnings.map((warning, i) => <li key={i}>{reveal(warning)}</li>)}
        {review.outsideContent && <li>This drew on outside content, such as a web page.</li>}
      </ul>
    </div>}
    {change?.rationale && <p className="hb-learned-text"><strong>Why:</strong> {prose(change.rationale)}</p>}
    {hidden && <Notice standing>Some characters here are hidden or reorder text. They are shown as codes, like {"\\u{202e}"}.</Notice>}
    <div className="hb-learned-sides">
      {change && <Side title={currentTitle(review)} content={review} against={change} diffs={diffs} base={base} old />}
      <Side title={from.side} content={change ?? review} against={change && review} diffs={diffs} base={base} />
    </div>
    <details className="hb-learned-record">
      <summary>Record details</summary>
      <dl>
        <dt>Belongs to</dt><dd>{oneLine(review.author || "not recorded")}</dd>
        <dt>Revision</dt><dd>{review.revision}</dd>
        <dt>Digest</dt><dd>{review.digest}</dd>
        <dt>Outside content</dt><dd>{review.outsideContent ? "Yes" : "Not known"}</dd>
        <dt>Source turn</dt><dd>{oneLine(review.turnId || "not recorded")}</dd>
        {change && <><dt>Change’s source turn</dt><dd>{oneLine(change.turnId || "not recorded")}</dd></>}
      </dl>
    </details>
    <div className="hb-learned-choose">
      <label><input type="checkbox" checked={read} disabled={busy} onChange={e => setRead(e.target.checked)} /> I have read the instructions and every file above.</label>
      <p id={why}>{review.active ? "The version you approved stays in use unless you keep this one." : "It is not in use unless you keep it."}{!read && " Tick the box to choose."}</p>
      <div>
        <Button disabled={!read} busy={busy} describedBy={described} onClick={() => choose(false)}>No thanks</Button>
        <Button tone="primary" disabled={!read} busy={busy} describedBy={described} onClick={() => choose(true)}>Good idea, keep it</Button>
      </div>
    </div>
  </>;
}

/** What differs, as words, linking to the first marked line. */
function Changes({ diff, total, base, at, old }: { diff: LineDiff | null; total: number; base: string; at: number; old?: boolean }) {
  if (!diff) return old ? null : <p className="hb-learned-counts">Too much has changed to mark line by line.</p>;
  // Said once, on the newer side.
  if (old) return null;
  const { added, removed } = diff;
  const extra = removed.size - added.size;
  const words = added.size
    ? `${added.size.toLocaleString("en-GB")} of ${count(total, "line")} changed${extra > 0 ? `, ${count(extra, "line")} removed` : ""}`
    : removed.size ? `${count(removed.size, "line")} removed` : "";
  if (!words) return null;
  return <p className="hb-learned-counts"><FirstChange to={`${base}${added.size ? "new" : "old"}${at}`}>{words}</FirstChange></p>;
}

/** One version, in full. */
function Side({ title, content, against, diffs, base, old }: {
  title: string; content: LearnedChange; against?: LearnedChange; diffs: Map<string, LineDiff | null>; base: string; old?: boolean;
}) {
  const heading = useId();
  const files = Object.entries(content.files ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const mark = (name: string, body: string) => {
    if (!against) return "";
    const other = fileOf(against, name);
    if (other === undefined) return old ? "removed by this change" : "new";
    return other === body ? "unchanged" : old ? "" : "changed";
  };
  // Places are by file name, so both sides agree.
  const at = (name: string) => name ? 1 + Object.keys({ ...content.files, ...against?.files }).sort().indexOf(name.slice(5)) : 0;
  const block = (key: string, body: string) => {
    const diff = diffs.get(key), place = at(key);
    return <>
      {diffs.has(key) && <Changes diff={diff!} total={linesOf(body).length} base={base} at={place} old={old} />}
      <Body text={body} marked={old ? diff?.removed : diff?.added} gone={old} anchor={diffs.has(key) ? `${base}${old ? "old" : "new"}${place}` : undefined} />
    </>;
  };
  const size = (body: string) => <span> ({count(linesOf(body).length, "line")})</span>;
  return <section className={`hb-learned-side${old ? "" : " idea"}`} aria-labelledby={heading}>
    <h3 id={heading}>{title}</h3>
    <h4>Description</h4>
    {content.description ? <p className="hb-learned-text">{prose(content.description)}</p> : <p>No description.</p>}
    <h4>Instructions{content.body && size(content.body)}</h4>
    {content.body ? block("", content.body) : <p>No instructions.</p>}
    {!files.length && <p>No files.</p>}
    {files.map(([name, body]) => <div key={name} className="hb-learned-file">
      <h4>File: {oneLine(name)}{body && size(body)}{mark(name, body) && <span> ({mark(name, body)})</span>}</h4>
      {body ? block(`file ${name}`, body) : <p>An empty file.</p>}
    </div>)}
  </section>;
}
