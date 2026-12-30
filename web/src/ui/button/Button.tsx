import type { ReactNode, Ref } from "react";
import { Icon, type IconName } from "../../hearth/Icon";
import "./button.css";

type Props = {
  children: ReactNode; onClick: () => void; tone?: string; pressed?: boolean; disabled?: boolean;
  icon?: IconName; iconOnly?: boolean; expanded?: boolean; controls?: string; describedBy?: string; ref?: Ref<HTMLButtonElement>;
};

export function Button({ children, onClick, tone = "", pressed, disabled, icon, iconOnly, expanded, controls, describedBy, ref }: Props) {
  return <button ref={ref} className={`hb-btn ${tone}${iconOnly ? " icon-only" : ""}`} type="button" aria-pressed={pressed} aria-expanded={expanded}
    aria-controls={controls} aria-describedby={describedBy} title={iconOnly && typeof children === "string" ? children : undefined} disabled={disabled} onClick={onClick}>
    {icon ? <><Icon name={icon} size={16} /><span className={iconOnly ? "sr-only" : "hb-btn-text"}>{children}</span></> : children}
  </button>;
}
