interface Binding { epoch: number; id: string; expires: string; owner?: string }

const ownerMark = "lobslaw:push-owner";

function openBindings(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open("lobslaw-push", 1);
    request.onupgradeneeded = () => { request.result.createObjectStore("state"); };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

// A read/write transaction serializes logout and late renewal callbacks across
// tabs. A component-local cancellation flag alone cannot protect another tab.
async function bindingTransaction(update?: (value: Binding) => Binding | undefined): Promise<Binding> {
  const db = await openBindings();
  try {
    return await new Promise((resolve, reject) => {
      const tx = db.transaction("state", update ? "readwrite" : "readonly");
      const store = tx.objectStore("state");
      const request = store.get("audience");
      let value: Binding = { epoch: 0, id: "", expires: "" };
      request.onsuccess = () => {
        value = request.result || value;
        const next = update?.(value);
        if (next) { value = next; store.put(value, "audience"); }
      };
      tx.oncomplete = () => resolve(value);
      tx.onabort = tx.onerror = () => reject(tx.error || new Error("Notification storage unavailable"));
    });
  } finally { db.close(); }
}

export async function pushBindingEpoch() { return (await bindingTransaction()).epoch; }

export async function savePushBinding(id: string, expires: string, epoch: number, owner: string): Promise<boolean> {
  if (!id || !Number.isFinite(Date.parse(expires))) throw new Error("Invalid notification binding");
  const value = await bindingTransaction((current) => current.epoch === epoch ? { id, expires, epoch, owner } : undefined);
  return value.epoch === epoch && value.id === id;
}

/** Clears this browser's alerts, even offline. Given an account, only its own. */
export async function clearLocalPush(account?: string) {
  const clear = () => clearPushState(account);
  if (typeof navigator !== "undefined" && navigator.locks) {
    await navigator.locks.request("lobslaw-push-audience", clear);
  } else await clear();
}

async function clearPushState(account?: string) {
  const marked = typeof localStorage !== "undefined" ? localStorage.getItem(ownerMark) : null;
  const other = (owner?: string | null) => !!account && !!owner && owner !== account;
  let kept = other(marked);
  if (typeof indexedDB !== "undefined") await bindingTransaction((value) => {
    // Older records name no owner, so only the mark says.
    if (value.owner) kept = other(value.owner);
    return kept ? undefined : { epoch: value.epoch + 1, id: "", expires: "" };
  });
  if (kept) return;
  if (typeof localStorage !== "undefined") localStorage.removeItem(ownerMark);
  if (typeof navigator === "undefined" || !("serviceWorker" in navigator)) return;
  let reg;
  try { reg = await navigator.serviceWorker.getRegistration(); } catch { return; }
  if (!reg) return;
  try { for (const notice of await reg.getNotifications()) notice.close(); } catch { /* permission may have been revoked */ }
  try { await (await reg.pushManager.getSubscription())?.unsubscribe(); } catch { /* audience already cleared */ }
}
