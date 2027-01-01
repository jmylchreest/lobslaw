import { useEffect, useRef, useState } from "react";
import { api, ApiError, type GitHubConnectInfo, type GitHubStatus } from "../../api";
import { moveFocus } from "../../lib/focus";
import { Button } from "../../ui/button";
import { Section } from "../../ui/section";
import { SettingRow } from "../../ui/setting-row";
import "./github-connection.css";

const pollInterval = 2_000;
const flowMessages = {
  denied: "GitHub authorisation was denied. Connect again to retry.",
  expired: "GitHub authorisation expired. Connect again to retry.",
  failed: "GitHub authorisation failed. Connect again to retry.",
};

export function GitHubPanel({ demo }: { demo: boolean }) {
  return demo ? <Unavailable>Available in a live workshop</Unavailable> : <GitHubConnection/>;
}

function Unavailable({ children }: { children: string }) {
  return <Section title="Connected to"><section className="hb-github" aria-label="GitHub connection">
    <SettingRow label="GitHub" hint="Not connected"><p>{children}</p></SettingRow>
  </section></Section>;
}

function GitHubConnection() {
  const [status, setStatus] = useState<GitHubStatus>();
  const [info, setInfo] = useState<GitHubConnectInfo>();
  const [absent, setAbsent] = useState(false);
  const [confirming, setConfirming] = useState(false);
  // Not a transition, which would hold back leaving the page.
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [checkError, setCheckError] = useState("");
  const [revision, setRevision] = useState(0);
  const action = useRef<AbortController | null>(null);
  const connect = useRef<HTMLButtonElement>(null);
  const pressed = useRef(false);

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
        if (err instanceof ApiError && err.status === 404) setAbsent(true);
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
    pressed.current = true;
    setError("");
    void updateConnection(connect);
  }

  async function updateConnection(connect: boolean) {
    if (action.current) return;
    const controller = new AbortController();
    action.current = controller;
    setBusy(true);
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
      setBusy(false);
    }
  }

  const linked = !!(status?.connected || status?.pending);
  // Buttons swap as the connection changes; focus follows to the one that replaced them.
  useEffect(() => { if (pressed.current) moveFocus(null, connect.current); }, [linked, status?.pending, confirming, checkError]);

  if (absent) return <Unavailable>GitHub is not set up on this node.</Unavailable>;
  const message =
    status?.flow && status.flow in flowMessages ? flowMessages[status.flow as keyof typeof flowMessages] : "";
  return (
    <Section title="Connected to"><section className="hb-github" aria-label="GitHub connection" aria-busy={busy}>
      <SettingRow label="GitHub" hint={status ? (status.connected ? `Connected as ${status.login}` : "Not connected") : !checkError && "Checking your connection…"}
        control={<div className="hb-github-actions">
          {!linked && <Button ref={connect} tone="primary" busy={busy || !status} onClick={() => manage(true)}>Connect GitHub</Button>}
          {status?.pending && <Button ref={connect} busy={busy} onClick={() => manage(false)}>Cancel</Button>}
          {status?.connected && !status.pending && (confirming
            ? <><Button ref={connect} tone="danger" busy={busy} onClick={() => { setConfirming(false); manage(false); }}>Disconnect</Button>
              <Button onClick={() => { setConfirming(false); pressed.current = true; }}>Keep connected</Button></>
            : <Button ref={connect} tone="danger" busy={busy} onClick={() => { setConfirming(true); pressed.current = true; }}>Disconnect</Button>)}
        </div>}>
        {!linked && <p>Install the GitHub App on your chosen repositories, then connect your account for your Hobs.</p>}
        {confirming && <p role="status">Your Hobs lose access to GitHub until you connect again.</p>}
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
        {checkError && <>
          <p role="alert">{checkError}</p>
          <Button busy={busy} onClick={() => { pressed.current = true; setRevision((value) => value + 1); }}>Retry status</Button>
        </>}
      </SettingRow>
    </section></Section>
  );
}
