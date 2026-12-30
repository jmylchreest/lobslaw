import { useCallback, useEffect, useRef, useState } from "react";
import { api, type SettingRow, type SettingsView } from "../../api";
import { moveFocus } from "../../lib/focus";
import { applyChange, failure, inTurn, type Intent, type Written } from "./change";

/** The node's settings, read on arrival and after each change. */
export function useNodeSettings() {
  const [view, setView] = useState<SettingsView>();
  const [error, setError] = useState("");
  const reload = useCallback(async () => {
    try {
      // A read waits for any write still on its way.
      setView(await inTurn(() => api.settings()));
      setError("");
    } catch (e) {
      setError(failure(e));
    }
  }, []);
  useEffect(() => { void reload(); }, [reload]);

  // Shows an accepted write even if the read after it fails.
  const accept = useCallback((written: Written) => setView(now => now && {
    ...now, settings: now.settings.map(row => row.key === written.key ? { ...row, ...written, updated_by: undefined, updated_at: undefined } : row),
  }), []);
  const save = useCallback((row: SettingRow, intent: Intent, text: string) => applyChange(row, intent, text, accept, reload), [accept, reload]);

  // Retry goes once it works, so focus moves to what it loaded.
  const landing = useRef<HTMLElement>(null);
  const pressed = useRef(false);
  const retry = useCallback(() => { pressed.current = true; void reload(); }, [reload]);
  useEffect(() => {
    if (!pressed.current || error || !view) return;
    pressed.current = false;
    moveFocus(null, landing.current);
  }, [error, view]);

  return { view, error, retry, landing, save };
}
