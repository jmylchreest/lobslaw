import { Fragment, useActionState, useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { ApiError, api } from "../api";
import { Opening, Unreachable } from "../frame/gates";
import { Stage } from "../frame/Stage";
import { GatePage } from "../templates/gate-page";
import { Err, SubmitButton } from "./ui";
import { accountLeft } from "../lib/account";
import { clearLocalPush } from "../pushBinding";

const signInFlag = "hob:signed-in:v1";
const tryHob = "https://github.com/jmylchreest/lobslaw#try-the-workshop";
const signInGuide = "https://github.com/jmylchreest/lobslaw/blob/main/docs/user/getting-started/sign-in.md";

function hasSignedIn() {
  try { return localStorage.getItem(signInFlag) === "true"; } catch { return false; }
}

function rememberSignIn() {
  try { localStorage.setItem(signInFlag, "true"); } catch {
    // Sign-in also works when browser storage is unavailable.
  }
}

export function LoginGate({ children }: { children: ReactNode }) {
  const [userId, setUserId] = useState<string | null>(null);
  const [needLogin, setNeedLogin] = useState(false);
  const [error, setError] = useState<Error | null>(null);

  const who = useRef<string>(undefined), asked = useRef(0);
  const otherTabs = useRef<BroadcastChannel>(undefined);

  const enter = useCallback((id?: string) => {
    // Nothing one account leaves behind is shown to the next.
    if (who.current && who.current !== id) {
      accountLeft();
      void clearLocalPush().catch(() => {});
    }
    who.current = id;
    setUserId(id ?? null);
    setNeedLogin(!id);
    setError(null);
  }, []);
  const refresh = useCallback(() => {
    const turn = ++asked.current;
    api.session().then(s => {
      if (turn !== asked.current) return;
      rememberSignIn();
      enter(s.user_id);
    }, (e: Error) => {
      if (turn !== asked.current) return;
      if (e instanceof ApiError && e.status === 401) enter();
      else setError(e);
    });
  }, [enter]);
  useEffect(() => {
    refresh();
    // Another tab shares this sign-in and may have changed it.
    const back = () => { if (!document.hidden) refresh(); };
    const bounce = () => enter();
    const channel = otherTabs.current = new BroadcastChannel("hob:account");
    channel.onmessage = refresh;
    window.addEventListener("online", refresh);
    window.addEventListener("focus", back);
    document.addEventListener("visibilitychange", back);
    window.addEventListener("lobslaw:unauthorized", bounce);
    return () => {
      channel.close();
      window.removeEventListener("online", refresh);
      window.removeEventListener("focus", back);
      document.removeEventListener("visibilitychange", back);
      window.removeEventListener("lobslaw:unauthorized", bounce);
    };
  }, [refresh, enter]);
  const signedIn = () => { refresh(); otherTabs.current?.postMessage("signed in"); };

  if (needLogin) return <SignIn onIn={signedIn} error={error} onClearError={() => setError(null)} />;
  if (!userId) return <Stage>{error ? <Unreachable onRetry={refresh} /> : <Opening />}</Stage>;
  // Keyed, so a change of account keeps nothing unsent.
  return <Fragment key={userId}>{children}</Fragment>;
}

export function SignIn({ onIn, error, onClearError }: {
  onIn: () => void;
  error: Error | null;
  onClearError: () => void;
}) {
  const [code, setCode] = useState("");
  const [returning] = useState(hasSignedIn);
  const [signInForm, setSignInForm] = useState<"code" | "token">("code");
  const [showJwt, setShowJwt] = useState(false);
  const [jwt, setJwt] = useState("");
  const submitting = useRef(false);
  const codeInput = useRef<HTMLInputElement>(null);
  const tokenInput = useRef<HTMLTextAreaElement>(null);
  const tokenToggle = useRef<HTMLButtonElement>(null);
  const normalizedCode = code.replace(/\s/g, "");
  const codeReady = /^\d{16}$/.test(normalizedCode);
  const [formError, signIn, busy] = useActionState<Error | null, FormData>(async (_previous, data) => {
    try {
      if (data.has("code")) {
        await api.loginCode(String(data.get("code")).replace(/\s/g, ""));
      } else {
        await api.login(String(data.get("jwt")));
      }
      rememberSignIn();
      onIn();
      return null;
    } catch (e) {
      return e as Error;
    } finally {
      submitting.current = false;
    }
  }, null);
  const shown = (!busy ? formError : null) || error;
  const errorAt = shown ? signInForm : undefined;
  const errorNote = shown && <div id={`${signInForm}-error`} role="alert"><Err error={shown} signIn={signInForm} /></div>;

  useEffect(() => {
    if (showJwt) tokenInput.current?.focus();
  }, [showJwt]);

  // A failed sign-in returns focus to the field its error sits under.
  useEffect(() => {
    if (formError && !busy) (signInForm === "token" ? tokenInput : codeInput).current?.focus();
  }, [formError, busy, signInForm]);

  function beginSignIn(event: FormEvent<HTMLFormElement>) {
    const ready = event.currentTarget.id === "token-sign-in" ? !!jwt : codeReady;
    // Both forms share a lock so React cannot queue a second sign-in action.
    if (submitting.current || !ready) {
      event.preventDefault();
      return;
    }
    submitting.current = true;
    setSignInForm(event.currentTarget.id === "token-sign-in" ? "token" : "code");
    onClearError();
  }

  function handleTokenKeyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (event.key === "Escape") {
      setShowJwt(false);
      tokenToggle.current?.focus();
    }
  }

  return (
    <Stage className="hb-signin">
      <title>Sign in · Hob</title>
      <GatePage title={returning ? "Welcome back" : "Come on in"}>
        {!returning && <p>Give a job to an AI team on your own server. It asks before it acts. <a href={tryHob}>See how Hob works</a></p>}
        <form className="hb-sign-in" aria-busy={busy} action={signIn} onSubmit={beginSignIn}>
          <label htmlFor="code">One-time code</label>
          <input
            id="code"
            name="code"
            ref={codeInput}
            inputMode="numeric"
            autoComplete="one-time-code"
            autoFocus
            disabled={busy}
            aria-describedby={errorAt === "code" ? "code-hint code-error" : "code-hint"}
            aria-invalid={errorAt === "code" || undefined}
            placeholder="0000 0000 0000 0000"
            value={code}
            onChange={(e) => setCode(e.target.value)}
          />
          <p id="code-hint">16 digits. It works once, for five minutes.</p>
          {errorAt === "code" && errorNote}
          <SubmitButton
            className="hb-btn primary wide"
            busy={busy}
            disabled={!codeReady}
            pendingLabel={<><span className="btn-spinner" aria-hidden="true" />Signing in…</>}
          >
            Sign in
          </SubmitButton>
        </form>
        <p>No code? On the server, run <code>lobslaw login --config &lt;path&gt;</code> with your login token.</p>
        <div className="hb-gate-links">
          <a href={signInGuide}>Get a login token</a>
          <button ref={tokenToggle} type="button" disabled={busy} aria-expanded={showJwt} aria-controls="token-sign-in" onClick={() => setShowJwt((v) => !v)}>
            {showJwt ? "Hide token sign-in" : "Sign in with a token"}
          </button>
        </div>
        {showJwt && (
          <form id="token-sign-in" className="hb-sign-in" aria-busy={busy} action={signIn} onSubmit={beginSignIn} onKeyDown={handleTokenKeyDown}>
            <label htmlFor="jwt">Login token</label>
            <textarea
              id="jwt"
              name="jwt"
              ref={tokenInput}
              aria-describedby={errorAt === "token" ? "token-hint token-error" : "token-hint"}
              aria-invalid={errorAt === "token" || undefined}
              rows={3}
              value={jwt}
              autoComplete="off"
              spellCheck={false}
              disabled={busy}
              onChange={(e) => setJwt(e.target.value.trim())}
            />
            <p id="token-hint">From whoever runs your server.</p>
            {errorAt === "token" && errorNote}
            <SubmitButton className="hb-btn wide" busy={busy} disabled={!jwt} pendingLabel="Signing in…">Sign in with token</SubmitButton>
          </form>
        )}
      </GatePage>
    </Stage>
  );
}
