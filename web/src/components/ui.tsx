import { useCallback, useEffect, useLayoutEffect, useRef, useState, useTransition, type ComponentProps, type ReactNode } from "react";
import { useFormStatus } from "react-dom";
import { ApiError, type BotStatus } from "../api";
import { moveFocus } from "../lib/focus";
import { botVars, initials } from "../theme";
import { StateText, StatusMark } from "./Motion";

/** Keep the lock synchronous: another click can arrive before pending renders. */
// pollSerially runs load now and again `ms` after each run settles, so reads never overlap; load handles its own errors.
export function pollSerially(load: () => Promise<void>, ms: number) {
  let stopped = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const run = () => {
    void load().catch(() => undefined).then(() => {
      if (!stopped) timer = setTimeout(run, ms);
    });
  };
  run();
  return () => {
    stopped = true;
    clearTimeout(timer);
  };
}

export function useAsyncAction() {
  const [pending, startTransition] = useTransition();
  const running = useRef(false);

  function run(action: () => Promise<void>) {
    if (running.current) return;
    running.current = true;
    startTransition(async () => {
      try {
        await action();
      } finally {
        running.current = false;
      }
    });
  }

  return { pending, run };
}

/** Read status inside the form, including when another sign-in form is busy. */
export function SubmitButton({ children, pendingLabel, busy = false, disabled, ...props }: Omit<ComponentProps<"button">, "type" | "ref"> & {
  pendingLabel: ReactNode;
  busy?: boolean;
}) {
  const { pending } = useFormStatus();
  const waiting = pending || busy;
  const button = useRef<HTMLButtonElement>(null);
  const focused = useRef(false);
  // Disabling the button drops its focus, so it is given back after.
  useLayoutEffect(() => {
    if (waiting) focused.current = document.activeElement === button.current;
    else if (focused.current) {
      focused.current = false;
      moveFocus(null, button.current);
    }
  }, [waiting]);

  return (
    <button {...props} ref={button} type="submit" disabled={waiting || disabled} aria-busy={waiting}>
      {waiting ? pendingLabel : children}
    </button>
  );
}

/** useLoad wraps the three states every screen has: loading, an error
 * worth showing, and data.
 *
 * A hook rather than a per-screen effect because getting the third one
 * wrong renders an empty list when the node is unreachable — and "no
 * bots yet" and "the API is down" need different responses from the
 * person reading it. */
export function useLoad<T>(fn: () => Promise<T>, deps: unknown[] = []) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [loading, setLoading] = useState(true);
  const live = useRef(false);
  const generation = useRef(0);

  const reload = useCallback(async () => {
    const request = ++generation.current;
    setLoading(true);
    try {
      const value = await fn();
      if (live.current && request === generation.current) { setData(value); setError(null); }
    } catch (e) {
      if (live.current && request === generation.current) setError(e as Error);
    } finally {
      if (live.current && request === generation.current) setLoading(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  useEffect(() => {
    live.current = true; void reload();
    return () => { live.current = false; generation.current++; };
  }, [reload]);
  return { data, error, loading, reload };
}

export function Avatar({ id, name, size = 30, dim }: {
  id: string; name?: string; size?: number; dim?: boolean;
}) {
  return (
    <div
      className={dim ? "av dim" : "av"}
      style={{ ...botVars(id), width: size, height: size, fontSize: Math.round(size * 0.37) }}
    >
      {initials(name || id)}
    </div>
  );
}

const LABEL: Record<BotStatus, string> = {
  pending: "Queued", claimed: "Working", waiting: "Tracked task", done: "Done",
  failed: "Failed", cancelled: "Cancelled",
};

/** A dot plus a word. The dot is scannable down a column in a way a
 * pill is not, and the word means the colour never carries the meaning
 * alone — which matters for the people who see red and green the
 * same. */
export function Status({ status }: { status: BotStatus }) {
  return <span className={`st ${status}`}><StatusMark status={status} /><StateText value={status}>{LABEL[status] ?? status}</StateText></span>;
}

export function Spinner() { return <div className="spin" role="status"><span className="sr-only">Loading…</span></div>; }

export function Switch({ checked, onChange, ...props }: Omit<ComponentProps<"button">, "onChange" | "onClick" | "className" | "role" | "aria-checked" | "type"> & {
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <button {...props} className="switch" type="button" role="switch" aria-checked={checked} onClick={() => onChange(!checked)}>
      <span aria-hidden="true" />
    </button>
  );
}

const statusSentences: Record<number, string> = {
  401: "You’ve been signed out. Sign in to continue.",
  403: "You’re not allowed to do that.",
  404: "We couldn’t find that.",
  409: "This has changed since you opened it.",
  429: "Too many tries. Give it a moment.",
  502: "The server didn’t answer. Try again shortly.",
  503: "This is switched off or isn’t available on this server.",
  504: "The server didn’t answer. Try again shortly.",
};

const unreachable = "We can’t reach the server.";
const badCode = "That code didn’t work. Codes work once and expire after five minutes.";
const badToken = "That token wasn’t accepted. Check it’s complete and hasn’t expired.";

/** Leads with a plain sentence, then keeps the node's own words: they are written for a person and are often the useful part. */
export function Err({ error, signIn }: { error: Error; signIn?: "code" | "token" }) {
  const status = error instanceof ApiError ? error.status : undefined;
  if (error instanceof TypeError || status === 0) return <div className="err"><p>{unreachable}</p></div>;
  // A code failure's server text is CLI advice; a token's may say why, such as that it expired.
  if (signIn === "code" && status === 401) return <div className="err"><p>{badCode}</p></div>;
  const sentence = status === undefined ? undefined : signIn === "token" && status === 401 ? badToken : statusSentences[status];
  return (
    <div className="err">
      <p>{sentence ?? (error.message || "Something went wrong. Please try again.")}</p>
      {sentence && error.message && <p className="err-detail">{error.message}</p>}
    </div>
  );
}

export function Empty({ title, hint }: { title: string; hint?: string }) {
  return <div className="empty"><b>{title}</b>{hint && <span>{hint}</span>}</div>;
}

/** Relative time, because "4 minutes ago" is the question somebody
 * actually asks of a queue. Falls back to a date once that stops
 * being useful. */
export function when(ts?: string): string {
  if (!ts) return "";
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return ts;
  const s = Math.floor((Date.now() - d.getTime()) / 1000);
  if (s < 0) return d.toLocaleString();
  if (s < 10) return "just now";
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 604800) return `${Math.floor(s / 86400)}d ago`;
  return d.toLocaleDateString();
}
