import { useActionState, useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent, type ReactNode } from "react";
import { ApiError, api } from "../api";
import { Err, Spinner, SubmitButton } from "./ui";
import { clearLocalPush } from "../pushBinding";
import { useHearthTheme } from "../hearth/hearthTheme";

const signInFlag = "hob:signed-in:v1";
const tryHob = "https://github.com/jmylchreest/lobslaw#try-the-workshop";
const signInGuide = "https://github.com/jmylchreest/lobslaw/blob/main/docs/docs/getting-started/sign-in.md";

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

  const refresh = useCallback(() => {
    api.session()
      .then((s) => { rememberSignIn(); setUserId(s.user_id); setNeedLogin(false); setError(null); })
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
  const { theme } = useHearthTheme();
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
  const codeReady = /^\d{6}$/.test(normalizedCode);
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
  const errorNote = shown && <div className="login-error" id={`${signInForm}-error`} role="alert"><Err error={shown} signIn={signInForm} /></div>;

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
    <div className="hb hb-signin login" data-theme={theme}>
      <title>Sign in · Hob</title>
      <div className="login-layout">
        <section className="login-card" aria-labelledby="login-title">
          <div className="login-brand">
            {/* Same wordmark as the Hearth header: the drawn mark in light, type in dark. */}
            <span className="hb-wordmark" role="img" aria-label="Hob"><img src="/hob/wordmark-hob.webp" width={74} alt="" /><span aria-hidden="true">hob</span></span>
            <div className="login-kicker">The Hearth</div>
          </div>
          <div className="login-intro">
            <h1 id="login-title">{returning ? "Welcome back" : "Sign in to Hob"}</h1>
            <p className="sub">Give a job to an AI team on your own server. It asks before it acts.</p>
            <a className="login-more" href={tryHob}>See how Hob works</a>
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
                aria-describedby={errorAt === "code" ? "code-hint code-error" : "code-hint"}
                aria-invalid={errorAt === "code" || undefined}
                placeholder="000 000"
                value={code}
                onChange={(e) => setCode(e.target.value)}
              />
              <div className="hint" id="code-hint">Enter your six-digit sign-in code. It works once.</div>
              {errorAt === "code" && errorNote}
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

          <div className="login-help">
            <ol>
              <li>Ask the server’s owner to add you and give you a login token.</li>
              <li>On the server, run <code>lobslaw login --config &lt;path&gt;</code> with your login token.</li>
              <li>Enter the code here within five minutes.</li>
            </ol>
            <a href={signInGuide}>How to get a login token</a>
          </div>

          <div className="login-alternative">
            <button ref={tokenToggle} className="btn ghost login-wide" type="button" disabled={busy} aria-expanded={showJwt} aria-controls="token-sign-in" onClick={() => setShowJwt((v) => !v)}>
              {showJwt ? "Hide token sign-in" : "Sign in with a token (advanced)"}
            </button>
            {showJwt && (
              <form id="token-sign-in" className="field login-token" aria-busy={busy} action={signIn} onSubmit={beginSignIn} onKeyDown={handleTokenKeyDown}>
                <label htmlFor="jwt">Token</label>
                <textarea
                  id="jwt"
                  name="jwt"
                  ref={tokenInput}
                  className="ta"
                  aria-describedby={errorAt === "token" ? "token-hint token-error" : "token-hint"}
                  aria-invalid={errorAt === "token" || undefined}
                  rows={3}
                  value={jwt}
                  autoComplete="off"
                  spellCheck={false}
                  disabled={busy}
                  onChange={(e) => setJwt(e.target.value.trim())}
                />
                <div className="hint" id="token-hint">
                  Use a login token from your server’s operator. The code above is the easiest way to sign in.
                </div>
                {errorAt === "token" && errorNote}
                <SubmitButton
                  className="btn login-wide"
                  busy={busy}
                  disabled={!jwt}
                  pendingLabel="Signing in…"
                >
                  Sign in with token
                </SubmitButton>
              </form>
            )}
          </div>
        </section>
        {/* Wide screens only: a phone keeps the code field in view. Lazy, so a hidden picture is never fetched. */}
        <figure className="login-showcase">
          <img src={`/hob/sign-in-${theme}.webp`} width={1200} height={750} loading="lazy" alt="The sample workshop: Bracken hands a job to Fern and Pip, and Fern asks before opening a notebook." />
          <figcaption>The sample workshop</figcaption>
        </figure>
      </div>
    </div>
  );
}
