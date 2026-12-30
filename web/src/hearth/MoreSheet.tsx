import { useEffect, useId, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { currentPath, litPath, type MenuPage, type Page } from "../frame/page";
import { Icon } from "./Icon";
import { HEARTH_GUIDE } from "./presentation";
import type { Group } from "../api";
import { WorkspaceIdentity } from "./WorkspaceIdentity";

type Props = {
  name: string; demo: boolean; places: readonly MenuPage[]; page?: Page; onSearch: () => void;
  groups?: Group[]; team?: Group; onGroupChange?: (id: string) => void;
};

/** The phone's More tab: pages the bar has no room for, then Search and Help. */
export function MoreTab({ page, places, ...rest }: Props) {
  const [open, setOpen] = useState(false);
  const elsewhere = places.some(place => place.path === litPath(page));
  return <>
    <button type="button" className={elsewhere ? "active" : undefined} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}>
      <span>More</span>
    </button>
    {open && <MoreSheet {...rest} places={places} page={page} onClose={() => setOpen(false)} />}
  </>;
}

export function MoreSheet({ name, demo, places, page, onClose, onSearch, groups = [], team, onGroupChange }: Props & { onClose: () => void }) {
  const current = currentPath(page);
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    return () => { if (element.open) element.close(); };
  }, []);
  const close = () => dialog.current?.close();
  // The sheet closes first, so the command bar returns focus to More when it closes.
  const search = () => {
    close();
    onSearch();
  };
  return <dialog ref={dialog} className="hb-more-sheet" aria-labelledby={heading} onClose={onClose}
    onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <div className="hb-more-head">
      <h2 id={heading}>More</h2>
      <button type="button" className="hb-icon-btn hb-more-close" aria-label="Close" onClick={close}><Icon name="close" size={20} /></button>
    </div>
    <ul>
      {places.map(({ path, menu: { icon, label } }) => <li key={path}>
        <Link to={path} className={path === current ? "active" : ""} aria-current={path === current ? "page" : undefined} onClick={close}>
          <Icon name={icon} size={20} />
          <span>{label}</span>
        </Link>
      </li>)}
      {onGroupChange && groups.length > 1 && <li className="hb-more-workshop">
        <WorkspaceIdentity groups={groups} team={team} onGroupChange={onGroupChange} />
      </li>}
      <li>
        <button type="button" onClick={search}>
          <Icon name="search" size={20} />
          <span>Search</span>
        </button>
      </li>
      <li>
        <a href={HEARTH_GUIDE} target="_blank" rel="noopener noreferrer" onClick={close}>
          <Icon name="question" size={20} />
          <span>Help<span className="sr-only"> (opens in a new tab)</span></span>
        </a>
      </li>
    </ul>
    {(name || demo) && <p className="hb-more-who">{demo ? "Sample workshop" : `Signed in as ${name}`}</p>}
  </dialog>;
}
