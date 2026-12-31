import { useEffect } from "react";
import { useDesk } from "../../frame/DeskProvider";

/** Preferences with the latest choice on top, saved as they change. */
export function usePreferences() {
  const { state, prefSaving: { pending, status, save, watch } } = useDesk();
  useEffect(watch, [watch]);
  return { prefs: { ...state.prefs, ...pending }, saved: state.prefs, status, save };
}
