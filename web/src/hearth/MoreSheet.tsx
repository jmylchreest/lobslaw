import { useEffect, useId, useRef, useState } from "react";
import { NavLink, useMatch } from "react-router-dom";
import { Icon, type IconName } from "./Icon";
import { HEARTH_GUIDE } from "./presentation";

const places: { to: string; icon: IconName; label: string }[] = [
  { to: "/hobs", icon: "hobs", label: "Team" },
  { to: "/artifacts", icon: "files", label: "Files" },
  { to: "/threads", icon: "chat", label: "All jobs" },
  { to: "/settings/delivery", icon: "settings", label: "Settings" },
];

/** The bottom bar's More tab and its sheet: Team, Files, All jobs, Settings, Search and Help, which phones have no other way to open. */
export function MoreTab({ name, demo, onSearch }: { name: string; demo: boolean; onSearch: () => void }) {
  const [open, setOpen] = useState(false);
  const elsewhere = [useMatch("/hobs/*"), useMatch("/artifacts/*"), useMatch("/threads"), useMatch("/settings/*")].some(Boolean);
  return <>
    <button type="button" className={elsewhere ? "active" : undefined} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}>
      <Icon name="more" />
      <span>More</span>
    </button>
    {open && <MoreSheet name={name} demo={demo} onClose={() => setOpen(false)} onSearch={onSearch} />}
  </>;
}

export function MoreSheet({ name, demo, onClose, onSearch }: { name: string; demo: boolean; onClose: () => void; onSearch: () => void }) {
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
    <h2 id={heading} className="sr-only">More</h2>
    <ul>
      {places.map(({ to, icon, label }) => <li key={to}>
        <NavLink to={to} end={to === "/threads"} onClick={close}>
          <Icon name={icon} size={20} />
          <span>{label}</span>
        </NavLink>
      </li>)}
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
    <button type="button" className="hb-btn hb-more-close" onClick={close}>Close</button>
  </dialog>;
}
