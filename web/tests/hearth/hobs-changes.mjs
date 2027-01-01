// The hob pages after a change that failed, was lost or overtaken.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";
import { fakeRoster, hobs } from "./helpers/hobs-roster.mjs";

const only = process.env.ONLY?.split(",");
await workshop(async ({ browser, origin, post, snapshot }) => {
  const failed = [];
  const open = async (options, path = "/hobs/hazel", viewport = { width: 1440, height: 950 }, before) => {
    const page = await browser.newPage({ viewport, serviceWorkers: "block", timezoneId: "UTC" });
    page.setDefaultTimeout(6000);
    const fake = await fakeRoster(page, options);
    await before?.(page, fake);
    await page.goto(origin + path);
    await page.locator("h1").waitFor();
    return { page, fake };
  };
  const step = async (name, run) => {
    if (only && !only.includes(name.split(" ")[0])) return;
    try { await run(); console.log("ok  ", name); }
    catch (error) { failed.push(name); console.log("FAIL", name, "|", error.message.split("\n").slice(0, 3).join(" / ")); }
  };
  const see = (page, text) => expect(page.getByText(text).first()).toBeVisible();
  const may = page => page.getByRole("region", { name: /may do$/ });
  const about = page => page.getByRole("region", { name: "Hazel now" });
  const rest = page => page.getByRole("button", { name: "Rest for now" });
  const notes = page => page.getByRole("textbox", { name: "Standing notes" });
  const hazel = (fake, change) => { fake.bots = fake.bots.map(b => b.id === "hazel" ? { ...b, ...change } : b); };
  const ready = page => expect(may(page).getByRole("listitem").first()).toBeVisible();
  const comeBack = page => page.evaluate(() => dispatchEvent(new Event("focus")));
  const note = async text => { await post("/v1/hearth/notes", { bot: "hazel", team: "hollow", text }); };
  const saved = async () => (await snapshot()).notes.hazel;

  await step("A1 a conflict is read again, and the next press works", async () => {
    const { page, fake } = await open({});
    await rest(page).waitFor();
    await page.waitForTimeout(600);
    hazel(fake, { revision: 2, description: "Theirs" });
    await rest(page).click();
    await see(page, "They had changed meanwhile");
    await rest(page).click();
    await see(page, "Hazel is resting");
    assert.equal(fake.writes.at(-1).body.revision, 2);
    await page.close();
  });
  await step("A2 a lost reply is looked up before it is called a failure", async () => {
    const { page, fake } = await open({});
    await rest(page).waitFor();
    await page.waitForTimeout(600);
    fake.lost = true;
    await rest(page).click();
    await see(page, "Hazel is resting");
    await expect(page.getByRole("button", { name: "Wake up" })).toBeVisible();
    await page.close();
  });
  await step("A3 when it cannot look, it says it could not tell", async () => {
    const { page, fake } = await open({});
    await rest(page).waitFor();
    await page.waitForTimeout(600);
    fake.lost = true; fake.unread = true;
    await rest(page).click();
    await see(page, "Could not tell whether the change to Hazel was saved.");
    await page.close();
  });
  await step("A4 a note whose reply was lost is not called unsaved", async () => {
    await note("");
    const { page } = await open({});
    await page.route("**/v1/hearth/notes", async route => { await route.fetch(); await route.abort(); });
    await notes(page).fill("Kept despite the reply.");
    await page.getByRole("button", { name: "Save notes" }).click();
    await see(page, "Notes for Hazel saved");
    await expect(notes(page)).toHaveValue("Kept despite the reply.");
    await page.close();
  });

  await step("B a list read landing mid-delete does not bring the hob back", async () => {
    const { page, fake } = await open({});
    let release; fake.hold = new Promise(r => { release = r; });
    await page.getByRole("button", { name: "Delete hob…" }).click();
    await page.getByRole("button", { name: "Delete hob", exact: true }).click();
    await expect(page).toHaveURL(origin + "/hobs");
    const read = page.waitForResponse(r => new URL(r.url()).pathname === "/v1/bots");
    await page.evaluate(() => dispatchEvent(new CustomEvent("lobslaw:chat-completed")));
    await read;
    await page.waitForTimeout(500);
    await expect(page.locator(".hb-hob-card")).toHaveCount(2);
    release();
    await see(page, "Hazel deleted");
    await expect(page.locator(".hb-hob-card")).toHaveCount(2);
    await page.close();
  });
  const remove = async page => {
    await page.getByRole("button", { name: "Delete hob…" }).click();
    await page.getByRole("button", { name: "Delete hob", exact: true }).click();
  };
  await step("C1 deleted with an error afterwards is not called undeleted", async () => {
    const { page, fake } = await open({});
    fake.partial = true;
    await remove(page);
    await see(page, /Hazel deleted, but some of their work may not be cancelled/);
    await expect(page.locator(".hb-hob-card")).toHaveCount(2);
    await page.close();
  });
  await step("C2 already deleted elsewhere says so", async () => {
    const { page, fake } = await open({});
    await page.getByRole("button", { name: "Delete hob…" }).click();
    await expect(page.getByRole("button", { name: "Delete hob", exact: true })).toBeEnabled();
    fake.bots = fake.bots.filter(b => b.id !== "hazel");
    await page.getByRole("button", { name: "Delete hob", exact: true }).click();
    await see(page, "Hazel had already been deleted.");
    await expect(page.locator(".hb-hob-card")).toHaveCount(2);
    await page.close();
  });

  await step("M a list read before a change and landing after it undoes nothing", async () => {
    const groups = [{ id: "hollow", name: "Hollow", is_default: true }];
    const { page, fake } = await open({ groups });
    await rest(page).waitFor();
    // Holds one read; the workshop's new name shows it has landed.
    const holdRead = async name => {
      let release, taken;
      const held = new Promise(resolve => { release = resolve; }), asked = new Promise(resolve => { taken = resolve; });
      const older = structuredClone(fake.bots);
      await page.route(url => url.pathname === "/v1/bots", async route => {
        taken();
        await held;
        await route.fulfill({ json: { bots: older } });
      }, { times: 1 });
      groups[0].name = name;
      await page.evaluate(() => dispatchEvent(new Event("lobslaw:chat-completed")));
      await asked;
      return async () => {
        const landed = page.waitForResponse(answer => new URL(answer.url()).pathname === "/v1/bots");
        release();
        await landed;
        await page.locator(".hb-workshop-name").filter({ hasText: name }).waitFor();
        await page.waitForTimeout(300);
      };
    };
    const landRest = await holdRead("Hollow after rest");
    // Reads after the change fail, and say nothing about it either.
    fake.unread = true;
    await rest(page).click();
    await see(page, "Hazel is resting");
    await landRest();
    const wake = page.getByRole("button", { name: "Wake up" });
    await expect(wake).toBeVisible();
    fake.unread = false;
    await wake.click();
    await see(page, "Hazel is back at work");
    assert.deepEqual(fake.writes.map(write => write.body.revision), [1, 2], "waking sent an old revision");
    const landDelete = await holdRead("Hollow after delete");
    await remove(page);
    await see(page, "Hazel deleted");
    await landDelete();
    await expect(page.locator(".hb-hob-card")).toHaveCount(2);
    await page.goBack();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("No hob here");
    await page.close();
  });

  const asking = async page => {
    const turn = { id: "held", created_at: new Date().toISOString(), updated_at: new Date().toISOString(), state: "waiting", event: "needs_confirmation", message: "Read it", data: { promptId: "pp", reason: "Read the notebook?" } };
    await page.route(url => url.pathname === "/v1/chat-turns" && url.searchParams.get("bot") === "hazel", route => route.fulfill({ json: { turn } }));
    await page.route(url => url.pathname === "/v1/chat-turns/held", route => route.fulfill({ json: turn }));
    await page.route(url => url.pathname.startsWith("/v1/prompts/"), route => route.fulfill({ json: {} }));
  };
  await step("D a chat question shows, with a way to answer", async () => {
    const { page } = await open({}, "/hobs/hazel", undefined, asking);
    await expect(about(page)).toContainText("Hazel has a question");
    await expect(about(page)).toContainText("Read the notebook?");
    await expect(about(page)).not.toContainText("Ready for a job");
    await expect(about(page).getByRole("link", { name: "Answer" })).toHaveAttribute("href", "/bots/hazel");
    await page.close();
  });

  await step("E1 a newer note is shown, and kept until you choose", async () => {
    await note("first");
    const { page } = await open({});
    await expect(notes(page)).toHaveValue("first");
    await notes(page).fill("mine");
    await note("theirs");
    await page.getByRole("button", { name: "Save notes" }).click();
    const newer = page.getByRole("group", { name: "The saved note changed" });
    await expect(newer).toContainText("theirs");
    assert.equal(await saved(), "theirs");
    await expect(notes(page)).toHaveValue("mine");
    await newer.getByRole("button", { name: "Keep mine" }).click();
    await expect(notes(page)).toBeFocused();
    await page.getByRole("button", { name: "Save notes" }).click();
    await see(page, "Notes for Hazel saved");
    assert.equal(await saved(), "mine");
    await page.close();
  });
  await step("E3 a note saved elsewhere while this one is on its way is not lost", async () => {
    await note("first");
    const { page } = await open({});
    await page.route("**/v1/hearth/notes", async route => { await note("theirs"); await route.continue(); }, { times: 1 });
    await notes(page).fill("mine");
    await page.getByRole("button", { name: "Save notes" }).click();
    await see(page, "The saved note changed elsewhere.");
    assert.equal(await saved(), "theirs");
    await expect(page.getByRole("group", { name: "The saved note changed" })).toContainText("theirs");
    await expect(notes(page)).toHaveValue("mine");
    await page.close();
  });
  for (const numbered of [true, false]) await step(`E4 its own save is never taken for someone else's, though the page can't refresh${numbered ? "" : " and it has no number"}`, async () => {
    await note("original");
    const { page } = await open({});
    await expect(notes(page)).toHaveValue("original");
    let land;
    const held = new Promise(resolve => { land = resolve; });
    await page.route("**/v1/hearth/notes", async route => {
      await held;
      await page.route(url => url.pathname === "/v1/hearth", other => other.abort(), { times: 1 });
      const response = await route.fetch(), { revision, ...answer } = await response.json();
      await route.fulfill({ response, json: numbered ? { ...answer, revision } : answer });
    }, { times: 1 });
    // Counts the choice even if it only flashes up.
    await page.evaluate(() => {
      window.clashes = 0;
      new MutationObserver(() => { if (document.querySelector(".hb-hob-notes-newer")) window.clashes++; }).observe(document.body, { childList: true, subtree: true });
    });
    const save = page.getByRole("button", { name: "Save notes" });
    await notes(page).fill("first");
    await save.click();
    await notes(page).fill("second");
    land();
    await see(page, "Notes for Hazel saved");
    const sent = page.waitForRequest("**/v1/hearth/notes");
    await save.click();
    assert.equal((await sent).postDataJSON().from, "first");
    await expect.poll(saved).toBe("second");
    assert.equal(await page.evaluate(() => window.clashes), 0);
    await page.close();
  });
  for (const theirs of ["theirs", "original"]) await step(`E5 a slow reply to a save never hides a newer note already shown (${theirs})`, async () => {
    await note("original");
    const { page } = await open({});
    await expect(notes(page)).toHaveValue("original");
    let land, overtake;
    const held = new Promise(resolve => { land = resolve; }), shown = new Promise(resolve => { overtake = resolve; });
    await page.route("**/v1/hearth/notes", async route => {
      const response = await route.fetch();
      await shown;
      await note(theirs);
      await held;
      await page.route(url => url.pathname === "/v1/hearth", other => other.abort());
      await route.fulfill({ response });
    }, { times: 1 });
    await notes(page).fill("first");
    await page.getByRole("button", { name: "Save notes" }).click();
    await notes(page).fill("second");
    await expect.poll(saved).toBe("first");
    // The page reads its own note, then the one that replaced it.
    await Promise.all([page.waitForResponse(response => new URL(response.url()).pathname === "/v1/hearth"), comeBack(page)]);
    overtake();
    await expect.poll(saved).toBe(theirs);
    await comeBack(page);
    const newer = page.getByRole("group", { name: "The saved note changed" });
    await expect(newer).toContainText(theirs);
    land();
    await see(page, "Notes for Hazel saved");
    await expect(newer).toContainText(theirs);
    await expect(notes(page)).toHaveValue("second");
    await page.close();
  });
  await step("E6 its own save, read before the reply, is not a clash, and later typing stays", async () => {
    await note("original");
    const { page } = await open({});
    await expect(notes(page)).toHaveValue("original");
    let land;
    const held = new Promise(resolve => { land = resolve; });
    await page.route("**/v1/hearth/notes", async route => { const response = await route.fetch(); await held; await route.fulfill({ response }); }, { times: 1 });
    await notes(page).fill("first");
    await page.getByRole("button", { name: "Save notes" }).click();
    await expect.poll(saved).toBe("first");
    await notes(page).fill("original");
    const read = page.waitForResponse(response => new URL(response.url()).pathname === "/v1/hearth");
    await comeBack(page);
    await read;
    await see(page, "Not saved yet.");
    await expect(page.getByRole("group", { name: "The saved note changed" })).toHaveCount(0);
    land();
    await see(page, "Notes for Hazel saved");
    await expect(notes(page)).toHaveValue("original");
    await page.close();
  });
  await step("E2 the newer note can be taken instead", async () => {
    await note("first");
    const { page } = await open({});
    await notes(page).fill("mine");
    await note("theirs");
    await page.getByRole("button", { name: "Save notes" }).click();
    await page.getByRole("button", { name: "Use the newer one" }).click();
    await expect(notes(page)).toHaveValue("theirs");
    await page.close();
  });

  const down = async page => { await page.route(url => /^\/v1\/(task-approvals|activity)/.test(url.pathname), route => route.fulfill({ status: 503, json: { error: "down" } })); };
  await step("F failed reads are not called all free", async () => {
    const { page } = await open({}, "/hobs", undefined, down);
    await see(page, /Some records did not load/);
    const card = page.locator(".hb-hob-card", { hasText: "Quill" });
    await expect(card).toContainText("Couldn’t check if they’re free");
    await expect(card).not.toContainText("Ready for a job");
    await page.close();
  });

  await step("G a resting hob says it is finishing its job", async () => {
    const bots = hobs(3); bots[1].enabled = false;
    const { page } = await open({ bots }, "/hobs/hazel", undefined, async page => {
      await page.route(url => url.pathname === "/v1/hearth", async route => {
        const data = await (await route.fetch()).json();
        data.demo = false;
        data.jobs = [{ id: "run", bot: "hazel", team: "hollow", state: "working", title: "Price scan", created: data.now, formats: [], context: "", outcome: "" }];
        await route.fulfill({ json: data }).catch(() => {});
      });
    });
    await expect(about(page)).toContainText("Resting");
    await expect(about(page)).toContainText("Still finishing Price scan");
    await expect(about(page).getByRole("link", { name: "Price scan" })).toHaveAttribute("href", "/jobs/run");
    await page.close();
  });

  await step("H a very long name stays inside its cards", async () => {
    const long = "Bartholomewthebrieferandsorterofeverythingthatarrivesonamonday";
    const bots = hobs(3); bots[1].display_name = long; bots[1].description = long;
    const { page } = await open({ bots }, "/hobs/hazel", { width: 1440, height: 950 });
    await expect(page.locator(".hb-hob-about")).toBeVisible();
    await page.waitForTimeout(800);
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      const out = await page.evaluate(() => [...document.querySelectorAll(".hb-hob-profile :is(a, button, p, h2, label, .hb-btn-text)")].filter(e => {
        const card = e.closest("section")?.getBoundingClientRect(), box = e.getBoundingClientRect();
        return card && box.width && (box.right > card.right + 1 || e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).display !== "inline");
      }).map(e => `${e.tagName} ${e.textContent.slice(0, 20)}`));
      assert.deepEqual(out, [], `at ${width}`);
    }
    await page.close();
  });

  await step("I an unsaved note is still there on coming back", async () => {
    await note("");
    const { page } = await open({});
    await notes(page).fill("Half written");
    await page.getByRole("link", { name: "Hobs", exact: true }).first().click();
    await expect(page).toHaveURL(origin + "/hobs");
    await page.getByRole("link", { name: "Tools and notes for Hazel" }).click();
    await expect(notes(page)).toHaveValue("Half written");
    await page.close();
  });

  await step("J ten hobs: each large picture is the small face's own character", async () => {
    const { page } = await open({ bots: hobs(10) }, "/hobs");
    await expect(page.locator(".hb-hob-card")).toHaveCount(10);
    const art = await page.locator(".hb-hob-art").evaluateAll(all => all.map(a => a.querySelector("img")?.getAttribute("src") ?? a.querySelector("svg").innerHTML));
    assert.equal(new Set(art).size, 10);
    assert.equal(await page.locator(".hb-hob-art svg").count(), 7);
    await page.close();
  });

  await step("K a job leads to its hob's page", async () => {
    const { page } = await open({}, "/jobs/pricing-scan");
    await page.getByRole("link", { name: "About Hazel", exact: true }).click();
    await expect(page).toHaveURL(origin + "/hobs/hazel");
    await page.close();
  });

  await step("L name links are 44px on a phone", async () => {
    const context = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, serviceWorkers: "block", timezoneId: "UTC" });
    const page = await context.newPage();
    await fakeRoster(page, { bots: hobs(10) });
    for (const path of ["/hobs", "/hobs/hazel"]) {
      await page.goto(origin + path);
      await page.locator("h1").waitFor();
      await page.waitForTimeout(500);
      const small = await page.evaluate(() => [...document.querySelectorAll("main a, main button")].filter(e => e.checkVisibility())
        .map(e => [e.textContent.trim().slice(0, 20), Math.round(e.getBoundingClientRect().height)]).filter(x => x[1] < 44));
      assert.deepEqual(small, [], path);
    }
    await context.close();
  });

  await step("T1 the list is read on opening, not taken from an old roster", async () => {
    const { page } = await open({}, "/hobs/hazel", undefined, async (page, fake) => {
      await page.route(url => url.pathname === "/v1/bots/hazel", route => route.fulfill({ json: { ...fake.bots[1], tools: ["github_merge ", "read_file"], revision: 2 } }));
    });
    await expect(may(page)).toContainText("Merge a pull request");
    await expect(may(page).getByRole("listitem")).toHaveCount(2);
    await page.close();
  });
  await step("T2 the list is read again when the window comes back", async () => {
    const { page, fake } = await open({});
    await ready(page);
    hazel(fake, { tools: ["read_file", "tidy-notes", "gone-thing"], revision: 2 });
    await comeBack(page);
    await expect(may(page)).toContainText("Only the tools named here.");
    await expect(may(page)).toContainText("not available just now or a learned guide: gone-thing.");
    await expect(may(page)).toContainText("tidy-notes can only be read once Skill view is named too.");
    await expect(may(page)).not.toContainText("installed");
    await page.close();
  });
  await step("T3 a list that could not be read says so", async () => {
    const { page, fake } = await open({});
    await ready(page);
    fake.unread = true;
    await comeBack(page);
    await expect(may(page)).toContainText("Could not read what Hazel may do.");
    await expect(may(page).getByRole("listitem")).toHaveCount(0);
    fake.unread = false;
    await may(page).getByRole("button", { name: "Try again" }).click();
    await ready(page);
    await page.close();
  });

  assert.deepEqual(failed, []);
});
