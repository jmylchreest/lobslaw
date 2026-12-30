import type { ReactNode } from "react";

type Props = { children: ReactNode; onClick: () => void; tone?: string; pressed?: boolean; disabled?: boolean };

export function Button({ children, onClick, tone = "", pressed, disabled }: Props) {
  return <button className={`hb-btn ${tone}`} type="button" aria-pressed={pressed} disabled={disabled} onClick={onClick}>{children}</button>;
}
