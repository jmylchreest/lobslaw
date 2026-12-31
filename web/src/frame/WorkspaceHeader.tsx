import { useSyncExternalStore, type ReactNode } from "react";
import type { Group } from "../api";
import { HomeWordmark, WorkspaceIdentity } from "./WorkspaceIdentity";

/** Matches the phone breakpoint in workshop.css, where the header tabs become a bottom tab bar. */
export const PHONE_LAYOUT = "(max-width: 660px)";

function watchPhoneLayout(change: () => void) {
  const query = window.matchMedia(PHONE_LAYOUT);
  query.addEventListener("change", change);
  return () => query.removeEventListener("change", change);
}

/** Whether the phone layout applies. Server rendering assumes desktop. */
export function usePhoneLayout() {
  return useSyncExternalStore(watchPhoneLayout, () => window.matchMedia(PHONE_LAYOUT).matches, () => false);
}

/** Phone header only; the bottom bar carries the main pages. */
export function WorkspaceHeader({ groups, team, onGroupChange, actionsRef, children }: {
  groups: Group[]; team?: Group; onGroupChange: (id: string) => void; actionsRef?: (slot: HTMLDivElement | null) => void; children: ReactNode;
}) {
  return <header className="hb-top">
    <div className="hb-top-row">
      <HomeWordmark />
      <WorkspaceIdentity groups={groups} team={team} onGroupChange={onGroupChange} />
      <div className="hb-top-actions" ref={actionsRef} />
    </div>
    {children}
  </header>;
}
