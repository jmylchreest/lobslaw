import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { IDBFactory } from "fake-indexeddb";
import { api, belongsTo } from "./api";
import { clearLocalPush, pushBindingEpoch, savePushBinding } from "./pushBinding";

beforeEach(() => {
  vi.stubGlobal("indexedDB", new IDBFactory());
  vi.stubGlobal("navigator", {});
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
  it("rejects an old tab's delayed renewal after an account switch", async () => {
    const expires = new Date(Date.now() + 3600000).toISOString();
    const oldEpoch = await pushBindingEpoch();
    expect(await savePushBinding("alice", expires, oldEpoch, "alice")).toBe(true);
    await clearLocalPush();
    expect(await savePushBinding("bob", expires, await pushBindingEpoch(), "bob")).toBe(true);
    expect(await savePushBinding("alice-late-response", expires, oldEpoch, "alice")).toBe(false);
    expect((await binding()).id).toBe("bob");
  });

  it("leaves no audience after a renewal and logout race", async () => {
    const epoch = await pushBindingEpoch();
    await Promise.all([
      savePushBinding("late", new Date(Date.now() + 3600000).toISOString(), epoch, "alice"),
      clearLocalPush(),
    ]);
    expect((await binding()).id).toBe("");
  });

  it("clears the audience even when browser unsubscription fails", async () => {
    const close = vi.fn();
    vi.stubGlobal("navigator", { serviceWorker: { getRegistration: async () => ({
      getNotifications: async () => [{ close }],
      pushManager: { getSubscription: async () => ({ unsubscribe: async () => { throw new Error("offline"); } }) },
    }) } });
    await savePushBinding("alice", new Date(Date.now() + 3600000).toISOString(), await pushBindingEpoch(), "alice");
    await clearLocalPush();
    expect((await binding()).id).toBe("");
    expect(close).toHaveBeenCalledOnce();
  });

  describe("with bob's alerts on", () => {
    const close = vi.fn(), unsubscribe = vi.fn(async () => true), mark = new Map<string, string>();
    beforeEach(async () => {
      close.mockClear();
      unsubscribe.mockClear();
      mark.clear();
      vi.stubGlobal("localStorage", { getItem: (key: string) => mark.get(key) ?? null, removeItem: (key: string) => mark.delete(key) });
      vi.stubGlobal("navigator", { serviceWorker: { getRegistration: async () => ({
        getNotifications: async () => [{ close }], pushManager: { getSubscription: async () => ({ unsubscribe }) },
      }) } });
      await savePushBinding("bob", new Date(Date.now() + 3600000).toISOString(), await pushBindingEpoch(), "bob");
      mark.set("lobslaw:push-owner", "bob");
    });
    const left = async () => [(await binding()).id, mark.get("lobslaw:push-owner"), close.mock.calls.length, unsubscribe.mock.calls.length];

    it("keeps them when an old page of alice's clears its own", async () => {
      await clearLocalPush("alice");
      expect(await left()).toEqual(["bob", "bob", 0, 0]);
      // Between saving the binding and the mark, the binding says whose.
      mark.clear();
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
      await savePushBinding("bob", new Date(Date.now() + 3600000).toISOString(), await pushBindingEpoch(), "");
      await clearLocalPush("alice");
      expect((await left())[0]).toBe("bob");
    });

    it.each(["bob", undefined])("clears them for %s", async account => {
      await clearLocalPush(account);
      expect(await left()).toEqual(["", undefined, 1, 1]);
    });
  });
});
