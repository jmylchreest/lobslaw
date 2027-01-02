import { useEffect, useId, useRef, useState } from "react";
import { Icon, type IconName } from "../icon";
import { Button } from "../button";
import "./menu.css";

export type MenuItem = { label: string; detail?: string; icon?: IconName; disabled?: boolean } &
  ({ onSelect: () => void; href?: never; download?: never } | { href: string; download: string; onSelect?: never });

/** A button that shows a short list of actions or downloads. */
export function Menu({ label, icon, iconOnly, items, tone }: { label: string; icon: IconName; iconOnly?: boolean; tone?: string; items: readonly MenuItem[] }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const root = useRef<HTMLSpanElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => { if (!root.current?.contains(event.target as Node)) setOpen(false); };
    document.addEventListener("pointerdown", outside);
    return () => document.removeEventListener("pointerdown", outside);
  }, [open]);
  // Focus goes back first, so an action may move it on.
  const close = () => { setOpen(false); toggle.current?.focus(); };

  return <span className="hb-menu" ref={root}
    onKeyDown={e => { if (open && e.key === "Escape") { e.stopPropagation(); close(); } }}
    onBlur={e => { if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) setOpen(false); }}>
    <Button tone={tone} ref={toggle} icon={icon} iconOnly={iconOnly} expanded={open} controls={open ? id : undefined} onClick={() => setOpen(!open)}>{label}</Button>
    {open && <ul className="hb-menu-list" id={id}>
      {/* Keyed by place, as "Mark read" can change under someone's focus. */}
      {items.map((item, i) => <li key={i}>
        {item.href !== undefined
          ? <a href={item.href} download={item.download} onClick={close}><Content item={item} /></a>
          : <button type="button" disabled={item.disabled} onClick={() => { close(); item.onSelect(); }}><Content item={item} /></button>}
      </li>)}
    </ul>}
  </span>;
}

function Content({ item }: { item: MenuItem }) {
  return <>{item.icon && <Icon name={item.icon} size={16} />}<span>{item.label}</span>{item.detail && <small>{item.detail}</small>}</>;
}
