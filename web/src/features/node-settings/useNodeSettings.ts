import { useCallback, useEffect, useRef, useState } from "react";
import { api, type SettingRow, type SettingsView } from "../../api";
import { moveFocus } from "../../lib/focus";
import { inTime } from "../../lib/inTime";
import { applyChange, failure, seen, underway, type Intent, type Written } from "./change";

const patience = 2_000;

/** The node's settings, read on arrival and after each change. */
export function useNodeSettings() {
  const [view, setView] = useState<SettingsView>();
  const [error, setError] = useState("");
  // An older answer must not replace a newer one.
  const asked = useRef(0);
  const latest = useRef(0);
  const reload = useCallback(async () => {
    const turn = ++asked.current;
    try {
      const next = await api.settings(inTime());
      if (turn < latest.current) return;
      latest.current = turn;
      if (!underway()) seen(next.settings);
      setView(next);
      setError("");
    } catch (e) {
      if (turn >= latest.current) setError(failure(e));
    }
  }, []);
  useEffect(() => {
    let here = true;
    const read = () => { if (here) void reload(); };
    // A write from another visit gets a moment to land first.
    const writing = underway();
    if (!writing) read();
    else {
      const timer = setTimeout(read, patience);
      void writing.then(() => { clearTimeout(timer); read(); });
    }
    return () => { here = false; };
  }, [reload]);

  // Shows an accepted write even if the read after it fails.
  const accept = useCallback((written: Written) => {
    latest.current = ++asked.current;
    setView(now => now && {
      ...now, settings: now.settings.map(row => row.key === written.key ? { ...row, ...written, updated_by: undefined, updated_at: undefined } : row),
    });
  }, []);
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
