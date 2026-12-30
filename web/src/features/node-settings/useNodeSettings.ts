import { useCallback, useEffect, useState } from "react";
import { api, type SettingsView } from "../../api";
import { failure } from "./change";

/** The node's settings, read on arrival and after each change. */
export function useNodeSettings() {
  const [view, setView] = useState<SettingsView>();
  const [error, setError] = useState("");
  const reload = useCallback(async () => {
    try {
      setView(await api.settings());
      setError("");
    } catch (e) {
      setError(failure(e));
    }
  }, []);
  useEffect(() => { void reload(); }, [reload]);
  return { view, error, reload };
}
