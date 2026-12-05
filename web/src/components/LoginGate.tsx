import { useActionState, useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { ApiError, api, isUnavailable } from "../api";
import { Err, Spinner, SubmitButton } from "./ui";
import { clearLocalPush } from "../pushBinding";

export function LoginGate({ children }: { children: ReactNode }) {
  const [userId, setUserId] = useState<string | null>(null);
  const [needLogin, setNeedLogin] = useState(false);
  const [error, setError] = useState<Error | null>(null);

  const refresh = useCallback(() => {
    api.session()
      .then((s) => { setUserId(s.user_id); setNeedLogin(false); setError(null); })
      .catch((e: Error) => {
        if (e instanceof ApiError && e.status === 401) {
          setNeedLogin(true);
          setUserId(null);
          setError(null);
          return;
        }
        setError(e);
      });
  }, []);
  useEffect(refresh, [refresh]);
  useEffect(() => {
    window.addEventListener("online", refresh);
    return () => window.removeEventListener("online", refresh);
  }, [refresh]);
  useEffect(() => {
    function bounce() { void clearLocalPush().catch(() => {}); setNeedLogin(true); setUserId(null); setError(null); }
    window.addEventListener("lobslaw:unauthorized", bounce);
    return () => window.removeEventListener("lobslaw:unauthorized", bounce);
  }, []);

  if (needLogin) return <SignIn onIn={refresh} error={error} onClearError={() => setError(null)} />;
  if (!userId && error) return <div className="center"><div className="empty" role="status">
    <b>{navigator.onLine ? "Node did not answer" : "You’re offline"}</b>
    <span>Reconnect to load your conversations. Your sign-in will be checked when the node is reachable.</span>
    <button className="btn" onClick={refresh}>Retry connection</button>
  </div></div>;
  if (!userId) return <div className="center"><Spinner /></div>;
  return <>{children}</>;
}

export function SignIn({ onIn, error, onClearError }: {
  onIn: () => void;
  error: Error | null;
  onClearError: () => void;
}) {
  const [code, setCode] = useState("");
  const [dismissedError, setDismissedError] = useState(false);
  const [showJwt, setShowJwt] = useState(false);
  const [jwt, setJwt] = useState("");
  const submitting = useRef(false);
  const codeInput = useRef<HTMLInputElement>(null);
  const tokenInput = useRef<HTMLTextAreaElement>(null);
  const tokenToggle = useRef<HTMLButtonElement>(null);
  const normalizedCode = code.replace(/\s/g, "");
  const codeReady = /^\d{6}$/.test(normalizedCode);
  const [formError, signIn, busy] = useActionState<Error | null, FormData>(async (_previous, data) => {
    try {
      if (data.has("code")) {
        await api.loginCode(String(data.get("code")).replace(/\s/g, ""));
      } else {
        await api.login(String(data.get("jwt")));
      }
      onIn();
      return null;
    } catch (e) {
      return e as Error;
    } finally {
      submitting.current = false;
    }
  }, null);
  const shown = (!busy && !dismissedError ? formError : null) || error;

  useEffect(() => {
    if (showJwt) tokenInput.current?.focus();
  }, [showJwt]);

  function beginSignIn(event: FormEvent<HTMLFormElement>) {
    const ready = event.currentTarget.id === "token-sign-in" ? !!jwt : codeReady;
    // Both forms share a lock so React cannot queue a second sign-in action.
    if (submitting.current || !ready) {
      event.preventDefault();
      return;
    }
    submitting.current = true;
    setDismissedError(false);
    onClearError();
  }

  function retry() {
    setDismissedError(true);
    onClearError();
    (showJwt ? tokenInput.current : codeInput.current)?.focus();
  }

  function handleTokenKeyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (event.key === "Escape") {
      setShowJwt(false);
      tokenToggle.current?.focus();
    }
  }

  return (
    <div className="hb hb-signin login">
      <section className="login-card" aria-labelledby="login-title">
        <div className="login-brand">
          <img src="/hob/wordmark-hob.webp" width={74} alt="Hob" />
          <div className="login-kicker">The Hearth</div>
        </div>
        <div className="login-intro">
          <h1 id="login-title">Welcome back</h1>
          <p className="sub">Sign in to pick up where you left off with your hobs.</p>
        </div>

        <form className="login-form" aria-busy={busy} action={signIn} onSubmit={beginSignIn}>
          <div className="field">
            <label htmlFor="code">One-time code</label>
            <input
              id="code"
              name="code"
              ref={codeInput}
              className="in login-code"
              inputMode="numeric"
              autoComplete="one-time-code"
              autoFocus
              disabled={busy}
              aria-describedby="code-hint"
              placeholder="000 000"
              value={code}
              onChange={(e) => setCode(e.target.value)}
            />
            <div className="hint" id="code-hint">Enter your six-digit sign-in code. It works once.</div>
          </div>
          <SubmitButton
            className="btn primary login-wide"
            busy={busy}
            disabled={!codeReady}
            pendingLabel={<><span className="btn-spinner" aria-hidden="true" />Signing in…</>}
          >
            Sign in with code <span aria-hidden="true">→</span>
          </SubmitButton>
        </form>

        <details className="login-help">
          <summary>Need a code?</summary>
          <div className="hint">
            Ask your workshop operator for a sign-in code, or generate one using the CLI:
            <pre className="login-cmd">lobslaw login --config /path/to/config.toml</pre>
            Set <code>LOBSLAW_LOGIN_TOKEN</code> before running this command, then enter the code it prints.
          </div>
        </details>

        {shown && (
          <div className="login-error" role="alert">
            {isUnavailable(shown)
              ? <div className="empty"><b>Node did not answer</b><span>Try again when it is reachable.</span></div>
              : <Err error={shown} />}
            <button className="btn ghost login-wide" type="button" onClick={retry}>
              Try again
            </button>
          </div>
        )}

        <div className="login-alternative">
          <button ref={tokenToggle} className="btn ghost login-wide" type="button" disabled={busy} aria-expanded={showJwt} aria-controls="token-sign-in" onClick={() => setShowJwt((v) => !v)}>
            {showJwt ? "Hide token sign-in" : "I have a JWT"}
          </button>
          {showJwt && (
            <form id="token-sign-in" className="field login-token" aria-busy={busy} action={signIn} onSubmit={beginSignIn} onKeyDown={handleTokenKeyDown}>
              <label htmlFor="jwt">JWT</label>
              <textarea
                id="jwt"
                name="jwt"
                ref={tokenInput}
                className="ta"
                rows={3}
                value={jwt}
                autoComplete="off"
                spellCheck={false}
                disabled={busy}
                onChange={(e) => setJwt(e.target.value.trim())}
              />
              <div className="hint">
                A Bearer token whose sub matches an enrolled [[user]]. Prefer the code above.
              </div>
              <SubmitButton
                className="btn login-wide"
                busy={busy}
                disabled={!jwt}
                pendingLabel="Signing in…"
              >
                Sign in with JWT
              </SubmitButton>
            </form>
          )}
        </div>
      </section>
    </div>
  );
}
