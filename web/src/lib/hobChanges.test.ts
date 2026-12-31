import { describe, expect, it, vi } from "vitest";
import { ApiError, type Bot } from "../api";
import { changeHob, impactText, keepNote, keptNote, latestOnly, noteLanded, noteView, readHob, removeHob, saveNote, stillHere } from "./hobChanges";

const fern = { id: "fern", display_name: "Fern", enabled: true, revision: 3, created_at: "one" } as Bot;
const roster = () => {
  let bots = [fern];
  return { get: () => bots, set: vi.fn((update: (now: Bot[]) => Bot[]) => { bots = update(bots); }) };
};
const words = { done: "Fern is resting", refused: "Fern is still at work." };

describe("latestOnly", () => {
  it("ignores every read but the newest, and cancels drop the pending one", () => {
    const reads = latestOnly();
    const first = reads.start();
    reads.cancel();
    const second = reads.start();
    expect(first.current()).toBe(false);
    expect(second.current()).toBe(true);
    reads.start();
    expect(second.current()).toBe(false);
  });
});

const changing = (server: () => Bot, updateBot: (id: string, patch: Partial<Bot>) => Promise<Bot>) => {
  const bots = roster(), setMessage = vi.fn(), reload = vi.fn(async () => {}), getBot = vi.fn(async () => server());
  return { bots, setMessage, reload, getBot, deps: { updateBot, getBot, setRoster: bots.set, setMessage, reload } };
};
const fails = (error: Error) => vi.fn(async (): Promise<never> => { throw error; });
const conflict = new ApiError(409, "revision conflict: bot changed; reload before saving");
const lost = new TypeError("Failed to fetch");

describe("changeHob", () => {
  it("shows the change at once, sends the revision, then takes the saved hob", async () => {
    let answer!: (bot: Bot) => void;
    const updateBot = vi.fn(() => new Promise<Bot>(resolve => { answer = resolve; }));
    const { bots, setMessage, deps } = changing(() => fern, updateBot);
    const sent = changeHob(fern, false, deps, words);
    expect(bots.get()[0].enabled).toBe(false);
    expect(setMessage).not.toHaveBeenCalledWith(words.done);
    // A second press waits for this one's revision.
    await changeHob(fern, true, deps, words);
    expect(updateBot).toHaveBeenCalledTimes(1);
    expect(updateBot).toHaveBeenCalledWith("fern", { revision: 3, enabled: false });
    answer({ ...fern, enabled: false, revision: 4 });
    await sent;
    expect(bots.get()[0].revision).toBe(4);
    expect(setMessage).toHaveBeenLastCalledWith(words.done);
  });

  it("shows what the server holds after a conflict, newer revision and all", async () => {
    const { bots, setMessage, deps } = changing(() => ({ ...fern, revision: 5, description: "Theirs" }), fails(conflict));
    await changeHob(fern, false, deps, words);
    expect(bots.get()[0]).toMatchObject({ enabled: true, revision: 5, description: "Theirs" });
    expect(setMessage).toHaveBeenLastCalledWith("Fern is still at work. They had changed meanwhile, so try again.");
  });

  it("looks before saying a lost write failed", async () => {
    const landed = changing(() => ({ ...fern, enabled: false, revision: 4 }), fails(lost));
    await changeHob(fern, false, landed.deps, words);
    expect(landed.bots.get()[0]).toMatchObject({ enabled: false, revision: 4 });
    expect(landed.setMessage).toHaveBeenLastCalledWith(words.done);
    const not = changing(() => fern, fails(lost));
    await changeHob(fern, false, not.deps, words);
    expect(not.bots.get()[0].enabled).toBe(true);
    expect(not.setMessage).toHaveBeenLastCalledWith("Fern is still at work. No answer from the server.");
  });

  it("says it could not tell, and takes back only its own change", async () => {
    const { bots, setMessage, reload, deps } = changing(() => { throw lost; }, fails(lost));
    await changeHob(fern, false, deps, words);
    expect(bots.get()[0]).toMatchObject({ enabled: true, revision: 3 });
    expect(setMessage).toHaveBeenLastCalledWith("Could not tell whether the change to Fern was saved.");
    expect(reload).toHaveBeenCalled();
    // A newer copy that arrived meanwhile is left alone.
    const newer = changing(() => { throw lost; }, vi.fn(async (): Promise<Bot> => {
      newer.bots.set(all => all.map(bot => ({ ...bot, enabled: false, revision: 7 })));
      throw conflict;
    }));
    await changeHob(fern, false, newer.deps, words);
    expect(newer.bots.get()[0]).toMatchObject({ enabled: false, revision: 7 });
  });
});

describe("readHob", () => {
  it("takes the fresh hob, unless a change was made meanwhile", async () => {
    const bots = roster();
    await readHob(fern, { getBot: async () => ({ ...fern, revision: 4 }), setRoster: bots.set }, () => true);
    expect(bots.get()[0].revision).toBe(4);
    let answer!: (bot: Bot) => void;
    const slow = readHob(bots.get()[0], { getBot: () => new Promise(resolve => { answer = resolve; }), setRoster: bots.set }, () => true);
    await changeHob(bots.get()[0], false, { updateBot: async () => ({ ...fern, enabled: false, revision: 5 }), getBot: async () => fern, setRoster: bots.set, setMessage: vi.fn(), reload: async () => {} }, words);
    answer({ ...fern, revision: 4 });
    await slow;
    expect(bots.get()[0]).toMatchObject({ enabled: false, revision: 5 });
  });
});

const removing = (hob: Bot, deleteBot: () => Promise<unknown>, list: () => Bot[] = () => [hob]) => {
  let bots = [hob];
  const setMessage = vi.fn(), reload = vi.fn(async () => {});
  return { get: () => bots, setMessage, reload, deps: { wait: async () => {}, deleteBot, listBots: async () => list(), setRoster: (update: (now: Bot[]) => Bot[]) => { bots = update(bots); }, reload, leave: vi.fn(), setMessage } };
};

describe("removeHob", () => {
  it("keeps the hob hidden from every list read, during and after", async () => {
    const hob = { ...fern, created_at: "hidden" } as Bot;
    let answer!: () => void;
    const run = removing(hob, () => new Promise<void>(resolve => { answer = resolve; }));
    const sent = removeHob(hob, run.deps);
    expect(run.get()).toEqual([]);
    expect(stillHere(hob)).toBe(false);
    answer();
    await sent;
    expect(stillHere(hob)).toBe(false);
    expect(run.setMessage).toHaveBeenLastCalledWith("Fern deleted");
    expect(run.reload).toHaveBeenCalled();
  });

  it("words a failure from what the list then says", async () => {
    const cases: [string, Error, boolean, string][] = [
      ["kept", new ApiError(409, "still leads"), true, "Fern was not deleted. still leads"],
      ["partial", new ApiError(400, "not fully cancelled"), false, "Fern deleted, but some of their work may not be cancelled. not fully cancelled"],
      ["elsewhere", new ApiError(403, "that bot is not owned by this account"), false, "Fern had already been deleted."],
      ["silent", lost, false, "Fern deleted"],
    ];
    for (const [made, error, there, message] of cases) {
      const hob = { ...fern, created_at: made } as Bot;
      const run = removing(hob, fails(error), () => there ? [hob] : []);
      await removeHob(hob, run.deps);
      expect(run.setMessage).toHaveBeenLastCalledWith(message);
      expect(run.get()).toEqual(there ? [hob] : []);
      expect(stillHere(hob)).toBe(there);
    }
  });

  it("says it could not tell when the list cannot be read", async () => {
    const hob = { ...fern, created_at: "unread" } as Bot;
    const run = removing(hob, fails(lost), () => { throw lost; });
    await removeHob(hob, run.deps);
    expect(run.setMessage).toHaveBeenLastCalledWith("Could not tell whether Fern was deleted.");
    expect(run.get()).toEqual([hob]);
  });
});

describe("notes", () => {
  const kept = (key: string) => keptNote(key)!;
  /** A server that checks the note a save was written over, and the page's own copy. */
  const saving = (key: string, saved: string, server = saved, checksNotes = true) => {
    const at = { note: server }, page = { note: saved }, setMessage = vi.fn();
    const reload = vi.fn(async () => { page.note = at.note; });
    const post = vi.fn(async (text: string, from: string) => {
      if (at.note !== from && at.note !== text) throw new ApiError(409, "the saved note changed elsewhere");
      at.note = text;
    });
    const read = vi.fn(async () => ({ note: at.note, checksNotes })), show = vi.fn((change: (shown: string) => string) => { page.note = change(page.note); });
    return { at, page, setMessage, reload, post, read, save: () => saveNote(key, "Fern", page.note, { read, post, show, reload, setMessage }),
      type: (text: string) => { const { from } = noteView(kept(key), page.note); keepNote(key, { ...kept(key), from, text }); },
      view: () => noteView(kept(key), page.note) };
  };

  it("shows the draft, and the newer saved note beside it", () => {
    expect(noteView(undefined, "a")).toEqual({ text: "a", from: "a" });
    expect(noteView({ text: "mine", from: "a" }, "a")).toEqual({ text: "mine", from: "a" });
    expect(noteView({ text: "mine", from: "a" }, "theirs")).toEqual({ text: "mine", from: "a", newer: "theirs" });
    // Put back as it was, so the newer note is the one being changed.
    expect(noteView({ text: "a", from: "a" }, "theirs")).toEqual({ text: "theirs", from: "theirs" });
  });

  it("never saves over a newer note, however late it arrived", async () => {
    const run = saving("one", "a", "theirs");
    run.type("mine");
    await run.save();
    expect(run.at.note).toBe("theirs");
    expect(run.post).toHaveBeenCalledWith("mine", "a");
    expect(run.setMessage).toHaveBeenLastCalledWith("Notes for Fern were not saved. The saved note changed elsewhere.");
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Choose which note to keep first.");
    expect(run.post).toHaveBeenCalledTimes(1);
  });

  it("saves again over its own last save, though the page could not refresh", async () => {
    const run = saving("three", "original");
    // Still writing as the save finishes and the refresh fails.
    run.reload.mockImplementation(async () => run.type("second"));
    run.type("first");
    await run.save();
    expect(run.view()).toEqual({ text: "second", from: "first" });
    await run.save();
    expect(run.post).toHaveBeenLastCalledWith("second", "first");
    expect(run.at.note).toBe("second");
  });

  it("saves again after a lost reply was found to have landed, without a refresh", async () => {
    const run = saving("eight", "original");
    run.reload.mockImplementation(async () => run.type("second"));
    run.post.mockImplementationOnce(async text => { run.at.note = text; throw lost; });
    run.type("first");
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Notes for Fern saved");
    await run.save();
    expect(run.at.note).toBe("second");
  });

  it.each([["reply", undefined], ["read after a lost reply", lost]])("keeps a newer note the page has read when a slow %s settles an older one", async (_, failure) => {
    const key = `late ${!!failure}`, run = saving(key, "original");
    run.reload.mockImplementation(async () => {});
    // Saved elsewhere straight after, and read by the page, before this is answered.
    const overtaken = () => { run.type("second"); run.at.note = run.page.note = "theirs"; };
    run.post.mockImplementationOnce(async text => { run.at.note = text; if (failure) throw failure; overtaken(); });
    run.read.mockImplementationOnce(async () => { overtaken(); return { note: "first", checksNotes: true }; });
    run.type("first");
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Notes for Fern saved");
    expect(run.view()).toEqual({ text: "second", from: "first", newer: "theirs" });
  });

  it("knows its own text when the page reads it before the reply", async () => {
    const run = saving("ten", "original");
    run.type("first");
    let reply = () => {};
    run.post.mockImplementationOnce(text => { run.at.note = text; return new Promise<void>(resolve => { reply = resolve; }); });
    const saved = run.save();
    run.type("second");
    await run.reload();
    expect(run.view()).toEqual({ text: "second", from: "first" });
    reply();
    await saved;
    expect(run.view()).toEqual({ text: "second", from: "first" });
  });

  it("knows its own text when a lost save turns up later", async () => {
    const run = saving("eleven", "original");
    run.type("first");
    run.post.mockImplementationOnce(async () => { throw lost; });
    await run.save();
    run.type("second");
    run.at.note = "first";
    await run.reload();
    expect(run.view()).toEqual({ text: "second", from: "first" });
  });

  it("keeps the first text typed back in while another is on its way", async () => {
    const run = saving("twelve", "original");
    run.type("first");
    let reply = () => {};
    run.post.mockImplementationOnce(text => { run.at.note = text; return new Promise<void>(resolve => { reply = resolve; }); });
    const saved = run.save();
    run.type("original");
    expect(noteLanded(kept("twelve"), run.page.note)).toBe(false);
    reply();
    await saved;
    expect(run.view()).toEqual({ text: "original", from: "first" });
  });

  it("shows a note put back elsewhere after its own save", async () => {
    const run = saving("five", "original");
    run.type("first");
    await run.save();
    run.type("second");
    run.at.note = "original";
    await run.reload();
    expect(run.view()).toEqual({ text: "second", from: "first", newer: "original" });
  });

  it("offers the choice after a refusal, though the page could not refresh", async () => {
    const run = saving("six", "original");
    run.reload.mockImplementation(async () => {});
    run.type("first");
    await run.save();
    run.type("second");
    run.at.note = "original";
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Notes for Fern were not saved. The saved note changed elsewhere.");
    expect(run.view()).toEqual({ text: "second", from: "first", newer: "original" });
  });

  it("keeps a lost first save in doubt, whatever refuses the next", async () => {
    const refuse = (code: number, why: string) => async () => { throw new ApiError(code, why); };
    const run = saving("seven", "a", "a", false);
    run.type("mine");
    run.post.mockImplementationOnce(async () => { throw lost; });
    await run.save();
    run.post.mockImplementation(refuse(400, "invalid or oversized request"));
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Your earlier try may have saved, so check the note first. This one was refused: this page and this node are on different versions, so reload the page.");
    // The earlier try lands late.
    run.at.note = "earlier";
    run.post.mockImplementation(refuse(409, "the saved note changed elsewhere"));
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Notes for Fern were not saved. The saved note changed, perhaps by your earlier try.");
  });

  it("looks again before saying a save failed, and never calls a lost one unsaved", async () => {
    const run = saving("two", "a");
    run.type("mine");
    run.post.mockImplementationOnce(async () => { throw lost; });
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Could not tell whether notes for Fern were saved. Saving again is safe.");
    run.post.mockImplementationOnce(async text => { run.at.note = text; throw lost; });
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Notes for Fern saved");
    expect(run.reload).toHaveBeenCalled();
  });

  it("says to reload when the node was put back to an older version", async () => {
    const run = saving("four", "a", "a", false);
    run.type("mine");
    run.post.mockRejectedValue(new ApiError(400, "invalid or oversized request"));
    await run.save();
    expect(run.setMessage).toHaveBeenLastCalledWith("Not saved. This page and this node are on different versions. Reload the page and try again.");
  });
});

describe("impactText", () => {
  it("names only what the delete cancels when nothing is held", () => {
    expect(impactText("Fern", { queued_jobs: 2, schedules: 1, held_jobs: 0 }))
      .toEqual(["Delete Fern? 2 queued jobs and 1 schedule will be cancelled."]);
  });

  it("names the held jobs separately when the delete leaves them to finish", () => {
    expect(impactText("Fern", { queued_jobs: 2, schedules: 1, held_jobs: 1 }))
      .toEqual(["Delete Fern? 2 queued jobs and 1 schedule will be cancelled.", "1 job already under way is left to finish."]);
  });

  it("counts singular and plural", () => {
    expect(impactText("Fern", { queued_jobs: 1, schedules: 1, held_jobs: 2 }))
      .toEqual(["Delete Fern? 1 queued job and 1 schedule will be cancelled.", "2 jobs already under way are left to finish."]);
  });
});
