import type { ReactNode, Ref } from "react";
import { Icon, type IconName } from "../icon";
import "./button.css";

type Props = {
  children: ReactNode; id?: string; onClick?: () => void; submit?: boolean; busy?: boolean; label?: string; tone?: string; pressed?: boolean; disabled?: boolean;
  icon?: IconName; iconOnly?: boolean; expanded?: boolean; controls?: string; describedBy?: string; ref?: Ref<HTMLButtonElement>;
};

/** A busy button stays focusable and ignores presses. */
export function Button({ children, onClick, tone = "", pressed, disabled, icon, iconOnly, expanded, controls, describedBy, ref, submit, busy, label, id }: Props) {
  return <button id={id} ref={ref} className={`hb-btn ${tone}${iconOnly ? " icon-only" : ""}`} type={submit ? "submit" : "button"} aria-label={label} aria-disabled={busy || undefined} aria-pressed={pressed} aria-expanded={expanded}
    aria-controls={controls} aria-describedby={describedBy} title={iconOnly && typeof children === "string" ? children : undefined} disabled={disabled} onClick={busy ? e => e.preventDefault() : onClick}>
    {icon ? <><Icon name={icon} size={16} /><span className={iconOnly ? "sr-only" : "hb-btn-text"}>{children}</span></> : children}
  </button>;
}
