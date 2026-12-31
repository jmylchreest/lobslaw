import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { IDBFactory } from "fake-indexeddb";
import { api, belongsTo } from "./api";
import { clearLocalPush, pushBindingEpoch, savePushBinding } from "./pushBinding";

const marks = new Map<string, string>(), close = vi.fn(), unsubscribe = vi.fn(async () => { subscribed = ""; return true; });
let subscribed = "";

/** A browser whose tabs share one subscription and take turns at its lock. */
beforeEach(() => {
  marks.clear(); close.mockClear(); unsubscribe.mockClear();
  subscribed = "one";
  let turn: Promise<unknown> = Promise.resolve();
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => marks.get(key) ?? null, setItem: (key: string, value: string) => marks.set(key, value),
    removeItem: (key: string) => marks.delete(key),
  });
  vi.stubGlobal("navigator", {
    locks: { request: (_name: string, work: () => Promise<unknown>) => { const mine = turn.then(work); turn = mine.catch(() => {}); return mine; } },
    serviceWorker: { getRegistration: vi.fn(async () => ({
      getNotifications: async () => [{ close }],
      pushManager: { getSubscription: async () => subscribed ? { endpoint: subscribed, unsubscribe } : null },
    })) },
  });
});
afterEach(() => vi.unstubAllGlobals());

async function binding() {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open("lobslaw-push", 1);
    request.onsuccess = () => resolve(request.result); request.onerror = () => reject(request.error);
  });
  try {
    return await new Promise<{ id: string; epoch: number }>((resolve, reject) => {
      const request = db.transaction("state", "readonly").objectStore("state").get("audience");
      request.onsuccess = () => resolve(request.result); request.onerror = () => reject(request.error);
    });
  } finally { db.close(); }
}

describe("push audience isolation", () => {
  const expires = new Date(Date.now() + 3600000).toISOString();
  const save = async (id: string, owner = id, epoch?: number) => savePushBinding(id, expires, epoch ?? await pushBindingEpoch(), owner, "one");

  it("rejects an old tab's delayed renewal after an account switch", async () => {
    const oldEpoch = await pushBindingEpoch();
    expect(await save("alice")).toBe(true);
    await clearLocalPush();
    subscribed = "one";
    expect(await save("bob")).toBe(true);
    expect(await save("alice-late-response", "alice", oldEpoch)).toBe(false);
    expect((await binding()).id).toBe("bob");
    expect(marks.get("lobslaw:push-owner")).toBe("bob");
  });

  it("leaves no audience after a renewal and logout race", async () => {
    await Promise.all([save("late", "alice", await pushBindingEpoch()), clearLocalPush()]);
    expect((await binding()).id).toBe("");
  });

  it("clears the audience even when browser unsubscription fails", async () => {
    unsubscribe.mockRejectedValueOnce(new Error("offline"));
    await save("alice");
    await clearLocalPush();
    expect((await binding()).id).toBe("");
    expect(close).toHaveBeenCalledOnce();
  });

  it("never calls alerts on when a clear under way ends their subscription", async () => {
    await save("alice");
    let resume = () => {};
    const paused = new Promise<void>(resolve => { resume = resolve; });
    const getRegistration = vi.mocked(navigator.serviceWorker.getRegistration), registration = await getRegistration();
    const reached = new Promise<void>(resolve => getRegistration.mockImplementationOnce(async () => { resolve(); await paused; return registration; }));
    const clearing = clearLocalPush("alice");
    await reached;
    const saving = save("bob");
    await new Promise(resolve => setTimeout(resolve, 20));
    resume();
    await clearing;
    expect(await saving).toBe(false);
    expect([(await binding()).id, marks.get("lobslaw:push-owner"), subscribed]).toEqual(["", undefined, ""]);

    subscribed = "one";
    expect(await save("bob")).toBe(true);
    await clearLocalPush("alice");
    expect([(await binding()).id, marks.get("lobslaw:push-owner"), subscribed]).toEqual(["bob", "bob", "one"]);
  });

  describe("with bob's alerts on", () => {
    beforeEach(async () => { await save("bob"); });
    const left = async () => [(await binding()).id, marks.get("lobslaw:push-owner"), close.mock.calls.length, unsubscribe.mock.calls.length];

    it("keeps them when an old page of alice's clears its own", async () => {
      await clearLocalPush("alice");
      expect(await left()).toEqual(["bob", "bob", 0, 0]);
      // The record says whose, even with no mark.
      marks.clear();
      await clearLocalPush("alice");
      expect((await left())[0]).toBe("bob");
    });

    it("keeps them when the server refuses that page's sign-out", async () => {
      vi.stubGlobal("fetch", vi.fn(async () => new Response('{"error":"another account is signed in here now"}', { status: 412 })));
      vi.stubGlobal("window", new EventTarget());
      belongsTo("alice");
      await expect(api.logout()).rejects.toMatchObject({ status: 412 });
      belongsTo("");
      expect(await left()).toEqual(["bob", "bob", 0, 0]);
    });

    it("goes by the mark for a record saved before owners were kept", async () => {
      await save("bob", "");
      marks.set("lobslaw:push-owner", "bob");
      await clearLocalPush("alice");
      expect((await left())[0]).toBe("bob");
    });

    it.each(["bob", undefined])("clears them for %s", async account => {
      await clearLocalPush(account);
      expect(await left()).toEqual(["", undefined, 1, 1]);
    });
  });
});
