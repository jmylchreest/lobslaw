import { useEffect, useId, useRef, useState, useTransition } from "react";
import { Link } from "react-router-dom";
import { api, type Group, type SessionInfo } from "../api";
import { personName } from "../lib/personName";
import { Icon } from "../ui/icon";
import { HEARTH_GUIDE } from "../lib/presentation";

/** The Hob wordmark linking home. */
export function HomeWordmark() {
  return <Link to="/" aria-label="Hob home" className="hb-wordmark">
    <img src="/hob/wordmark-hob.webp" alt="" />
  </Link>;
}

export { personName } from "../lib/personName";
/** The name to show for a session: the operator's display name as written, else the id tidied. */
export const sessionName = (session: SessionInfo) => session.display_name || personName(session.user_id, session.user_id);

/** The workshop switcher. The header shows it on desktop, the account menu on narrow desktops, the phone header on phones. */
export function WorkspaceIdentity({ groups, team, onGroupChange }: {
  groups: Group[]; team?: Group; onGroupChange: (id: string) => void;
}) {
  return <div className="hb-workspace-id">
    <div className="hb-workshop">
      {groups.length > 1 ? (
        <select aria-label="Workshop" value={team?.id} onChange={e => onGroupChange(e.target.value)}>
          {groups.map(g => <option key={g.id} value={g.id}>{g.name}</option>)}
        </select>
      ) : <span className="hb-workshop-name">{team?.name || "Your workshop"}</span>}
    </div>
  </div>;
}

/** Who is signed in, with Settings, help, the sample label and signing out. */
export function AccountMenu({ name, demo, groups, team, onGroupChange, settled }: {
  name: string; demo: boolean; groups: Group[]; team?: Group; onGroupChange: (id: string) => void;
  /** Waits for preferences still being saved. */
  settled: () => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [signingOut, startSignOut] = useTransition();
  const root = useRef<HTMLDivElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  const menuId = useId();

  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => { if (!root.current?.contains(event.target as Node)) setOpen(false); };
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      setOpen(false);
      toggle.current?.focus();
    };
    document.addEventListener("pointerdown", outside);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("keydown", escape);
    };
  }, [open]);

  // Same as Sign out in Settings: a failed logout leaves the session as it was.
  const signOut = () => startSignOut(async () => {
    try {
      await settled();
      await api.logout();
      window.location.reload();
    } catch (error) {
      console.error(error);
    }
  });
  const close = () => setOpen(false);

  return <div className="hb-account" ref={root}>
    {/* A disclosure, not a menu: there is no arrow-key handling. */}
    <button ref={toggle} type="button" className="hb-account-toggle" aria-expanded={open} aria-controls={open ? menuId : undefined}
      aria-label={name ? `${name}, account menu` : "Account menu"} onClick={() => setOpen(value => !value)}>
      <span className="hb-user" aria-hidden="true">{name.slice(0, 1)}</span>
    </button>
    {open && <ul className="hb-account-menu" id={menuId}>
      {name && <li className="hb-account-name">{name}</li>}
      <li><Link to="/approvals" onClick={close}><Icon name="inbox" size={16} /> Requests</Link></li>
      <li><Link to="/settings/delivery" onClick={close}><Icon name="settings" size={16} /> Settings</Link></li>
      <li><a href={HEARTH_GUIDE} target="_blank" rel="noopener noreferrer" onClick={close}><Icon name="question" size={16} /> Help<span className="sr-only"> (opens in a new tab)</span></a></li>
      <li className="hb-account-workshop"><WorkspaceIdentity groups={groups} team={team} onGroupChange={onGroupChange} /></li>
      {demo && <li className="hb-account-demo">Sample workshop</li>}
      {!demo && <li className="hb-account-signout">
        <button type="button" onClick={signOut} disabled={signingOut} aria-busy={signingOut || undefined}>
          {signingOut ? <span className="hb-spinner" aria-hidden="true" /> : <Icon name="signOut" size={16} />} {signingOut ? "Signing out…" : "Sign out"}
        </button>
      </li>}
    </ul>}
  </div>;
}
