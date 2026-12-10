import { useSyncExternalStore } from "react";
import { Link } from "react-router-dom";
import type { Group } from "../api";
import { AccountMenu, WorkspaceIdentity } from "./WorkspaceIdentity";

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

/** The phone header. On desktop the same controls live in the header beside the section tabs. */
export function WorkspaceHeader({ groups, team, user, demo, onGroupChange }: {
  groups: Group[]; team?: Group; user: string; demo: boolean; onGroupChange: (id: string) => void;
}) {
  return <header className="hb-top">
    <Link to="/" aria-label="Hob home" className="hb-wordmark"><img src="/hob/wordmark-hob.webp" alt="Hob" /></Link>
    <WorkspaceIdentity groups={groups} team={team} onGroupChange={onGroupChange} />
    <AccountMenu user={user} demo={demo} groups={groups} team={team} onGroupChange={onGroupChange} />
  </header>;
}
