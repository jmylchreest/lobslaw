import { useEffect, useId, useRef, type KeyboardEvent } from "react";
import { Link } from "react-router-dom";
import { useDesk } from "../frame/DeskProvider";
import { ThreadRoom } from "./JobThread";
import { threadPath, type JobThread } from "./jobThreads";
import { botName } from "./presentation";
import { Icon } from "./Icon";

/** The Board's chat dock: the open card's job thread beside the columns, with Open job and Close. It pushes the Board narrower rather than covering it. */
export function ChatDock({ thread, label, onClose }: { thread?: JobThread; label?: string; onClose: () => void }) {
  const { bots, coordinator } = useDesk();
  const root = useRef<HTMLElement>(null);
  const headingId = useId();
  useEffect(() => {
    const box = root.current?.querySelector<HTMLElement>("textarea") ?? root.current?.querySelector<HTMLElement>(".hb-dock-close");
    box?.focus();
  }, [thread?.id]);
  const escape = (event: KeyboardEvent) => {
    if (event.key !== "Escape" || event.defaultPrevented) return;
    event.preventDefault();
    onClose();
  };
  const hobs = thread ? [...new Set([coordinator?.id, thread.bot, ...(thread.live?.steps.map(step => step.item.recipient) ?? [])].filter((id): id is string => !!id))] : [];
  const head = <>
    <header className="hb-dock-head">
      {label && <span className={`hb-thread-id ${thread?.tone ?? ""}`}>{label}</span>}
      <h2 id={headingId}>Thread</h2>
      {thread && <Link className="hb-btn hb-dock-open" to={threadPath(thread.id)}>Open job</Link>}
      <button type="button" className="hb-dock-close" aria-label="Close chat" onClick={onClose}><Icon name="close" size={16} /></button>
    </header>
    {thread && <ul className="hb-dock-chips" aria-label="In this job">
      {hobs.slice(0, 1).map(id => <li key={id}><Link className="hb-dock-chip" to={id === coordinator?.id ? "/" : `/bots/${encodeURIComponent(id)}`}>{botName(bots, id)}</Link></li>)}
      <li><span className="hb-dock-chip current" aria-current="true"><bdi>{label ?? thread.title}</bdi></span></li>
      {hobs.slice(1).map(id => <li key={id}><Link className="hb-dock-chip" to={`/bots/${encodeURIComponent(id)}`}>{botName(bots, id)}</Link></li>)}
    </ul>}
  </>;
  return <aside ref={root} className="hb-dock" aria-label="Chat" onKeyDown={escape}>
    {thread ? <ThreadRoom key={thread.id} thread={thread} head={head} /> : <div className="hb-dock-empty">
      {head}
      <p>Pick a card to talk about its job here.</p>
    </div>}
  </aside>;
}
