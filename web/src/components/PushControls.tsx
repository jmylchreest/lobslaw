import { useEffect, useOptimistic, useRef, useState } from "react";
import { api } from "../api";
import { setRoster } from "../theme";
import { mascotSVG } from "./Mascot";
import { clearLocalPush, pushBindingEpoch, savePushBinding } from "../pushBinding";
import { Switch, useAsyncAction } from "./ui";
import "./pwa.css";

async function cacheAgentIcons() {
  const bots = await api.listBots();
  setRoster(bots.map((b) => b.id));
  const cache = await caches.open("lobslaw-agent-icons");
  for (const bot of bots) {
    const image = new Image();
    image.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(mascotSVG(bot.id));
    await image.decode();
    const canvas = document.createElement("canvas"); canvas.width = 192; canvas.height = 192;
    canvas.getContext("2d")?.drawImage(image, 0, 0);
    await cache.put(`/__agent-icons/${encodeURIComponent(bot.id)}`, new Response(canvas.toDataURL("image/png")));
  }
}

/** labelledBy names an existing visible label; without it the switch carries its own. */
export function PushControls({ userId, labelledBy }: { userId: string; labelledBy?: string }) {
  const supported = window.isSecureContext && "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
  const [enabled, setEnabled] = useState(false);
  const [shownEnabled, setShownEnabled] = useOptimistic(enabled);
  const { pending: busy, run } = useAsyncAction();
  const [message, setMessage] = useState("");
  const operation = useRef(0);
  useEffect(() => {
    if (!supported || !userId || userId === "anon") return;
    let live = true;
    const version = ++operation.current;
    async function renew() {
      const reg = await navigator.serviceWorker.ready;
      const sub = await reg.pushManager.getSubscription();
      if (localStorage.getItem("lobslaw:push-owner") !== userId) return;
      if (!sub) return;
      const epoch = await pushBindingEpoch();
      const binding = await api.subscribePush(sub.toJSON());
      if (!live || version !== operation.current) return;
      if (binding.user_id !== userId) throw new Error("Your sign-in changed; reload Lobslaw.");
      if (!await savePushBinding(binding.binding_id, binding.expires_at, epoch, userId, sub.endpoint)) return;
      setEnabled(true);
      void cacheAgentIcons().catch(() => {});
    }
    void renew().catch((error) => { if (live) setMessage(error.message); });
    return () => { live = false; operation.current++; };
  }, [supported, userId]);
  if (!userId || userId === "anon") return null;

  function toggle() {
    run(async () => {
      setShownEnabled(!enabled);
      await updateSubscription();
    });
  }

  async function updateSubscription() {
    setMessage("");
    const version = ++operation.current;
    try {
      if (!enabled && await Notification.requestPermission() !== "granted") throw new Error("Notifications are blocked. You can change this in your browser or device settings.");
      const reg = await navigator.serviceWorker.ready;
      let sub = await reg.pushManager.getSubscription();
      if (enabled) {
        await clearLocalPush(userId);
        setEnabled(false);
        if (sub) await api.unsubscribePush(sub.endpoint);
      } else {
        const epoch = await pushBindingEpoch();
        const config = await api.pushConfig();
        const key = Uint8Array.from(atob(config.public_key.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
        sub ??= await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
        const binding = await api.subscribePush(sub.toJSON());
        if (version !== operation.current) return;
        if (binding.user_id !== userId) throw new Error("Your sign-in changed; reload Lobslaw.");
        if (!await savePushBinding(binding.binding_id, binding.expires_at, epoch, userId, sub.endpoint)) {
          throw new Error("Notifications were turned off meanwhile. Try again.");
        }
        setEnabled(true);
        void cacheAgentIcons().catch(() => {});
      }
    } catch (error) {
      setMessage((error as Error).message);
    }
  }

  return <div className="pwa-install">
    {!supported ? <p className="hint">{window.isSecureContext
      ? "Notifications aren’t available in this browser. On a phone, add Hob to your Home Screen and open it there."
      : "Notifications need this page to be opened over HTTPS."}</p>
      : labelledBy ? <Switch aria-labelledby={labelledBy} checked={shownEnabled} disabled={busy} aria-busy={busy} onChange={toggle} />
      : <label className="switch-row">Notifications<Switch checked={shownEnabled} disabled={busy} aria-busy={busy} onChange={toggle} /></label>}
    {enabled && <p className="hint">Attention requests and outcomes you asked for. This device only.</p>}
    {message && <p className="hint" role="status">{message}</p>}
  </div>;
}
