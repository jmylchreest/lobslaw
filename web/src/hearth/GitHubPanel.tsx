import { useEffect, useRef, useState } from "react";
import { api, ApiError, type GitHubConnectInfo, type GitHubStatus } from "../api";
import { useAsyncAction } from "../components/ui";

const pollInterval = 2_000;
const flowMessages = {
  denied: "GitHub authorisation was denied. Connect again to retry.",
  expired: "GitHub authorisation expired. Connect again to retry.",
  failed: "GitHub authorisation failed. Connect again to retry.",
};

export function GitHubPanel({ demo }: { demo: boolean }) {
  if (demo) return <section className="hb-card stack" aria-label="GitHub connection">
    <h3>GitHub</h3><p>Not connected</p><p>Connect your own GitHub account in a live workshop.</p>
    <button type="button" className="hb-btn" disabled>Connect GitHub</button>
  </section>;
  return <GitHubConnection/>;
}

function GitHubConnection() {
  const [status, setStatus] = useState<GitHubStatus>();
  const [info, setInfo] = useState<GitHubConnectInfo>();
  const [hidden, setHidden] = useState(false);
  const { pending: busy, run } = useAsyncAction();
  const [error, setError] = useState("");
  const [checkError, setCheckError] = useState("");
  const [revision, setRevision] = useState(0);
  const action = useRef<AbortController | null>(null);

  useEffect(() => () => action.current?.abort(), []);
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      try {
        const next = await api.githubStatus(controller.signal);
        if (controller.signal.aborted) return;
        setStatus(next);
        setCheckError("");
        if (next.pending) timer = setTimeout(() => void refresh(), pollInterval);
        else setInfo(undefined);
      } catch (err) {
        if (controller.signal.aborted) return;
        if (err instanceof ApiError && err.status === 404) setHidden(true);
        else setCheckError("Could not check your GitHub connection. Retry to check its status.");
      }
    }
    if (!busy) void refresh();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [revision, busy]);

  function manage(connect: boolean) {
    if (action.current) return;
    setError("");
    run(() => updateConnection(connect));
  }

  async function updateConnection(connect: boolean) {
    if (action.current) return;
    const controller = new AbortController();
    action.current = controller;
    try {
      if (connect) {
        const result = await api.connectGitHub(controller.signal);
        if (controller.signal.aborted) return;
        setInfo(result);
        setStatus((current) => ({
          connected: current?.connected ?? false,
          login: current?.login,
          pending: true,
          flow: "pending",
        }));
      } else {
        await api.disconnectGitHub(controller.signal);
        if (controller.signal.aborted) return;
        setInfo(undefined);
        setStatus({ connected: false, pending: false });
      }
    } catch (err) {
      if (!controller.signal.aborted)
        setError(err instanceof Error ? err.message : "Could not update your GitHub connection.");
    } finally {
      action.current = null;
    }
  }

  if (hidden || (!status && !checkError)) return null;
  const message =
    status?.flow && status.flow in flowMessages ? flowMessages[status.flow as keyof typeof flowMessages] : "";
  return (
    <section className="hb-card stack" aria-label="GitHub connection" aria-busy={busy}>
      <h3>GitHub</h3>
      {status && <p>{status.connected ? `Connected as ${status.login}` : "Not connected"}</p>}
      <p>Install the GitHub App on your chosen repositories, then connect your account for your Hobs.</p>
      {status?.pending && (
        <div role="status">
          <p>Waiting for GitHub authorisation.</p>
          {info ? (
            <p>
              Open{" "}
              <a href={info.url} target="_blank" rel="noopener noreferrer">
                {info.url}
              </a>{" "}
              and enter <strong>{info.code}</strong>.
            </p>
          ) : (
            <p>Complete the device flow you already started, or disconnect to cancel it.</p>
          )}
        </div>
      )}
      {message && <p role="status">{message}</p>}
      {error && <p role="alert">{error}</p>}
      {checkError && (
        <p role="alert">
          {checkError}{" "}
          <button
            type="button"
            className="hb-text-btn"
            disabled={busy}
            onClick={() => setRevision((value) => value + 1)}
          >
            Retry status
          </button>
        </p>
      )}
      <div className="hb-actions">
        <button
          type="button"
          className="hb-btn"
          disabled={busy || !status || status.pending}
          onClick={() => manage(true)}
        >
          Connect GitHub
        </button>
        {(status?.connected || status?.pending) && (
          <button type="button" className="hb-btn" disabled={busy} onClick={() => manage(false)}>
            Disconnect
          </button>
        )}
      </div>
    </section>
  );
}
