import type { ReactNode } from "react";
import { Scenery, useScenerySettings } from "../features/scenery";
import { useHearthTheme } from "../hearth/hearthTheme";

/** The scenery and theme behind every screen. */
export function Stage({ className = "", children }: { className?: string; children: ReactNode }) {
  const { theme } = useHearthTheme();
  const { moving } = useScenerySettings();
  return <div className={`hb ${className}`.trim()} data-theme={theme} data-still={!moving || undefined}><Scenery />{children}</div>;
}
