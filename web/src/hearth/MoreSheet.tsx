import { useEffect, useId, useRef, useState } from "react";
import { NavLink, useMatch } from "react-router-dom";
import { Icon, type IconName } from "./Icon";
import { personName } from "./WorkspaceIdentity";

const places: { to: string; icon: IconName; label: string }[] = [
  { to: "/hobs", icon: "hobs", label: "Team" },
  { to: "/artifacts", icon: "files", label: "Files" },
  { to: "/threads", icon: "chat", label: "All jobs" },
  { to: "/settings/delivery", icon: "settings", label: "Settings" },
];

/** The bottom bar's More tab and its sheet: Team, Files, All jobs, Settings and Search, which phones have no other way to open. */
export function MoreTab({ needsYou, user, demo, onSearch }: { needsYou: number; user: string; demo: boolean; onSearch: () => void }) {
  const [open, setOpen] = useState(false);
  const elsewhere = [useMatch("/hobs/*"), useMatch("/artifacts/*"), useMatch("/threads"), useMatch("/settings/*")].some(Boolean);
  return <>
    <button type="button" className={elsewhere ? "active" : undefined} aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}>
      <Icon name="more" />
      <span>More</span>
    </button>
    {open && <MoreSheet needsYou={needsYou} user={user} demo={demo} onClose={() => setOpen(false)} onSearch={onSearch} />}
  </>;
}

function MoreSheet({ needsYou, user, demo, onClose, onSearch }: { needsYou: number; user: string; demo: boolean; onClose: () => void; onSearch: () => void }) {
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
  const name = personName(user);
  return <dialog ref={dialog} className="hb-more-sheet" aria-labelledby={heading} onClose={onClose}
    onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <h2 id={heading} className="sr-only">More</h2>
    <ul>
      {places.map(({ to, icon, label }) => {
        // The count describes the link, so its name stays the place's name.
        const counted = to === "/hobs" && needsYou > 0;
        return <li key={to}>
          <NavLink to={to} end={to === "/threads"} onClick={close} aria-labelledby={counted ? `${heading}-team` : undefined} aria-describedby={counted ? `${heading}-needs` : undefined}>
            <Icon name={icon} size={20} />
            <span id={counted ? `${heading}-team` : undefined}>{label}</span>
            {counted && <span className="hb-count" id={`${heading}-needs`}>{needsYou}<span className="sr-only"> {needsYou === 1 ? "needs" : "need"} you</span></span>}
          </NavLink>
        </li>;
      })}
      <li>
        <button type="button" onClick={search}>
          <Icon name="search" size={20} />
          <span>Search</span>
        </button>
      </li>
    </ul>
    {(name || demo) && <p className="hb-more-who">{demo ? "Sample workshop" : `Signed in as ${name}`}</p>}
    <button type="button" className="hb-btn hb-more-close" onClick={close}>Close</button>
  </dialog>;
}
