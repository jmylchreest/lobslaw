import { memo, useCallback, useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { threadLabel, threadPath } from "./jobThreads";
import { usePhoneLayout } from "./WorkspaceHeader";
import { useDesk } from "../frame/DeskProvider";
import { Portrait } from "./Hearth";
import { ChatDock } from "./ChatDock";
import { ProgressBar } from "./HobProgress";
import { BOARD_COLUMNS, BOARD_TIMES, DEFAULT_BOARD_TIME, boardAge, boardColumns, type BoardCard, type BoardColumn, type BoardTime } from "./boardCards";
import { botName, listTime, requestCopy } from "./presentation";
import { serverNow } from "./progress";
import { Icon } from "./Icon";
import type { Bot, TaskApproval } from "../api";

/** A small single-choice menu: arrow keys move, Enter or Space picks, Escape and Tab close. */
function ChoiceMenu<T extends string>({ label, value, options, onChange, className }: {
  label: string; value: T; options: readonly { id: T; label: string }[]; onChange: (value: T) => void; className: string;
}) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const menuId = useId();
  const current = options.find(option => option.id === value) ?? options[0];
  useEffect(() => {
    if (!open) return;
    root.current?.querySelector<HTMLElement>('[aria-checked="true"]')?.focus();
    const outside = (event: PointerEvent) => { if (!root.current?.contains(event.target as Node)) setOpen(false); };
    document.addEventListener("pointerdown", outside);
    return () => document.removeEventListener("pointerdown", outside);
  }, [open]);
  const pick = (id: T) => {
    onChange(id);
    setOpen(false);
    button.current?.focus();
  };
  const keys = (event: KeyboardEvent<HTMLUListElement>) => {
    const items = [...event.currentTarget.querySelectorAll<HTMLElement>('[role="menuitemradio"]')];
    const at = items.indexOf(document.activeElement as HTMLElement);
    const move = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: items.length - 1 }[event.key];
    if (move !== undefined) {
      event.preventDefault();
      items[(move + items.length) % items.length]?.focus();
    } else if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      setOpen(false);
      button.current?.focus();
    } else if (event.key === "Tab") setOpen(false);
  };
  return <div className="hb-board-menu" ref={root}>
    <button ref={button} type="button" className={className} aria-haspopup="menu" aria-expanded={open} aria-controls={open ? menuId : undefined}
      aria-label={`${label}: ${current.label}`} onClick={() => setOpen(value => !value)}
      onKeyDown={event => { if (event.key === "ArrowDown") { event.preventDefault(); setOpen(true); } }}>
      <bdi>{current.label}</bdi><span className="hb-board-caret"><Icon name="chevron" size={12} /></span>
    </button>
    {open && <ul role="menu" id={menuId} aria-label={label} className="hb-board-options" onKeyDown={keys}>
      {options.map(option => <li key={option.id} role="menuitemradio" aria-checked={option.id === value} tabIndex={-1}
        onClick={() => pick(option.id)} onKeyDown={event => { if (event.key === "Enter" || event.key === " ") { event.preventDefault(); pick(option.id); } }}>
        <bdi>{option.label}</bdi>
      </li>)}
    </ul>}
  </div>;
}

/** Everything one card draws, as plain values, so a poll that changes nothing on it leaves it alone. */
interface CardView {
  id: string; column: BoardColumn; title: string; state: string; label?: string; hob: string; name: string;
  chip?: string; percent?: number; fraction?: string; ended?: number; heading?: string; step?: string; age?: string;
}

function cardView(card: BoardCard, { bots, taskRecords, demo, now }: { bots: Bot[]; taskRecords: TaskApproval[]; demo?: boolean; now: number }): CardView {
  const { thread, column } = card;
  const name = botName(bots, card.hob);
  const view: CardView = { id: thread.id, column, title: thread.title, state: thread.state, label: card.label, hob: card.hob, name };
  if (column === "needs") {
    const approval = thread.job ? taskRecords.find(task => task.id === thread.job!.task) : thread.live?.steps.find(step => step.approval)?.approval;
    const uncertain = thread.job?.state === "uncertain" || !!thread.live?.steps.some(step => step.status === "uncertain");
    view.chip = uncertain ? "Check" : "Permission";
    view.heading = requestCopy({ name, job: thread.job, approval, demo }).heading;
  } else if (column === "progress") {
    Object.assign(view, { percent: card.percent, fraction: card.fraction, step: card.step, age: boardAge(card.moved, now) });
  } else Object.assign(view, { chip: thread.state.replace(/^./, c => c.toUpperCase()), ended: thread.ended });
  return view;
}

const sameView = (a: CardView, b: CardView) => {
  const keys = Object.keys(a) as (keyof CardView)[];
  return keys.length === Object.keys(b).length && keys.every(key => a[key] === b[key]);
};

/** One job on the Board; its title is the button that opens the job's thread in the dock. */
const Card = memo(function Card({ view, open, onOpen }: { view: CardView; open: boolean; onOpen: (id: string) => void }) {
  const id = useId();
  const { column, title, name } = view;
  const meta = column === "progress" ? [name, view.step, view.age].filter(Boolean) : [];
  return <article className={`hb-board-card is-${column}${open ? " open" : ""}`} aria-labelledby={`${id}-title`}>
    <div className="hb-board-top">
      {view.label && <span className="hb-board-id">{view.label}</span>}
      {view.chip && <span className={`hb-board-chip${column === "done" ? ` ${view.state}` : ""}`}>{view.chip}</span>}
      {column === "progress" && (view.percent !== undefined ? <span className="hb-board-value">{view.percent}%</span> : view.fraction && <span className="hb-board-value"><span aria-hidden="true">{view.fraction}</span><span className="sr-only">Step {view.fraction.replace("/", " of ")}</span></span>)}
      {column === "done" && view.ended ? <time className="hb-board-time" dateTime={new Date(view.ended).toISOString()}>{listTime(view.ended)}</time> : null}
    </div>
    <h3 id={`${id}-title`} className="hb-board-title">
      <button type="button" data-thread={view.id} aria-current={open ? "true" : undefined} aria-describedby={`${id}-state`} onClick={() => onOpen(view.id)}><bdi>{title}</bdi></button>
    </h3>
    <span className="sr-only" id={`${id}-state`}>{[view.label, view.state, name].filter(Boolean).join(", ")}</span>
    {view.heading && <p className="hb-board-desc">{view.heading}.</p>}
    {column === "progress" && view.percent !== undefined && <ProgressBar percent={view.percent} label={`${title}, ${view.percent}%`} />}
    {meta.length > 0 && <p className="hb-board-meta">{meta.map((part, index) => <span key={index}>{index > 0 && " · "}{index === 1 && view.step ? <bdi>{part}</bdi> : part}</span>)}</p>}
    {column === "needs" && <p className="hb-board-who">
      <Portrait bot={view.hob} size={20} /><span>{name}</span>
      {open && <span className="hb-board-discussing">Discussing in chat</span>}
    </p>}
  </article>;
}, (a, b) => a.open === b.open && a.onOpen === b.onOpen && sameView(a.view, b.view));

/** The Board: every job in Needs you, In progress and Finished, filtered by time and by hob, with the chat dock beside it. */
export function Board({ dock, onDock }: { dock: boolean; onDock: (open: boolean) => void }) {
  const { threads, state, bots, taskRecords, newJob } = useDesk();
  const [params, setParams] = useSearchParams();
  const [time, setTime] = useState<BoardTime>(DEFAULT_BOARD_TIME);
  const [hob, setHob] = useState("");
  const phone = usePhoneLayout();
  const navigate = useNavigate();
  const now = serverNow(state);
  const columns = boardColumns(threads, { time, hob, progress: state.progress, now });
  const selected = params.get("job") ?? undefined;
  const open = threads.find(thread => thread.id === selected);
  const openCard = open && Object.values(columns).flat().find(card => card.thread.id === open.id);
  const label = open && threadLabel(open);
  const wasOpen = useRef(dock);
  const grid = useRef<HTMLDivElement>(null);
  useEffect(() => {
    // Closing the dock drops the focus it held, so it goes back to the open card, or to the dock's toggle.
    if (wasOpen.current && !dock && (!document.activeElement || document.activeElement === document.body)) {
      const card = selected ? grid.current?.querySelector<HTMLElement>(`[data-thread="${CSS.escape(selected)}"]`) : undefined;
      (card ?? document.querySelector<HTMLElement>(".hb-dock-toggle"))?.focus();
    }
    wasOpen.current = dock;
  }, [dock, selected]);
  const show = useCallback((id: string) => {
    if (phone) return navigate(threadPath(id));
    setParams(previous => { const next = new URLSearchParams(previous); next.set("job", id); return next; }, { replace: true });
    onDock(true);
  }, [phone, navigate, setParams, onDock]);
  const hobOptions = [{ id: "", label: "All hobs" }, ...bots.filter(bot => bot.enabled).map(bot => ({ id: bot.id, label: bot.display_name || bot.id }))];
  return <div className={`hb-board-layout${dock ? " docked" : ""}`}>
    <section className="hb-board" aria-labelledby="board-title">
      <div className="hb-board-head">
        <h1 id="board-title">Board</h1>
        <ChoiceMenu label="Time" value={time} options={BOARD_TIMES} onChange={setTime} className="hb-board-time-filter" />
        <span className="hb-board-spacer" />
        <ChoiceMenu label="Hob" value={hob} options={hobOptions} onChange={setHob} className="hb-btn hb-board-filter" />
        <button type="button" className="hb-btn primary hb-board-new" aria-haspopup="dialog" onClick={() => newJob()}>New job</button>
      </div>
      <div className="hb-board-columns" ref={grid}>
        {BOARD_COLUMNS.map(({ id, title, empty }) => <BoardList key={id} column={id} title={title} empty={empty} cards={columns[id].map(card => cardView(card, { bots, taskRecords, demo: state.demo, now }))} open={dock ? openCard?.thread.id : undefined} onOpen={show} />)}
      </div>
    </section>
    {dock && <ChatDock thread={open} label={label} onClose={() => onDock(false)} />}
  </div>;
}

const BoardList = memo(function BoardList({ column, title, empty, cards, open, onOpen }: {
  column: BoardColumn; title: string; empty: string; cards: CardView[]; open?: string; onOpen: (id: string) => void;
}) {
  const id = useId();
  return <section className={`hb-board-column is-${column}`} aria-labelledby={`${id}-head`}>
    <h2 className="hb-board-column-head" id={`${id}-head`} aria-label={`${title}, ${cards.length}`}>
      <span className="hb-board-marker" aria-hidden="true" />{title}<span className="hb-board-count">{cards.length}</span>
    </h2>
    {cards.length ? <div className="hb-board-cards">
      {cards.map(view => <Card key={view.id} view={view} open={view.id === open} onOpen={onOpen} />)}
    </div> : <p className="hb-board-empty">{empty}</p>}
  </section>;
}, (a, b) => a.column === b.column && a.title === b.title && a.empty === b.empty && a.open === b.open && a.onOpen === b.onOpen
  && a.cards.length === b.cards.length && a.cards.every((view, index) => sameView(view, b.cards[index])));
