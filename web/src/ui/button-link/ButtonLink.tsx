import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { Icon, type IconName } from "../../hearth/Icon";

type Props = { children: ReactNode; icon?: IconName; iconOnly?: boolean; label?: string; tone?: string; onClick?: () => void } &
  ({ to: string; href?: never; download?: never } | { href: string; download: string; to?: never });

/** A link that looks like a button. */
export function ButtonLink({ children, icon, iconOnly, label, tone, to, href, download, onClick }: Props) {
  const content = <>{icon && <Icon name={icon} size={16} />}<span className={iconOnly ? "sr-only" : "hb-btn-text"}>{children}</span></>;
  const shared = { className: `hb-btn${tone ? ` ${tone}` : ""}${iconOnly ? " icon-only" : ""}`, "aria-label": label, title: label, onClick };
  return to !== undefined ? <Link {...shared} to={to}>{content}</Link> : <a {...shared} href={href} download={download}>{content}</a>;
}
