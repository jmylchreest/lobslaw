import type { ReactNode } from "react";
import { Scenery } from "../features/scenery";
import { useHearthTheme } from "../hearth/hearthTheme";

/** The scenery and theme behind every screen. */
export function Stage({ className = "", children }: { className?: string; children: ReactNode }) {
  const { theme } = useHearthTheme();
  return <div className={`hb ${className}`.trim()} data-theme={theme}><Scenery />{children}</div>;
}
