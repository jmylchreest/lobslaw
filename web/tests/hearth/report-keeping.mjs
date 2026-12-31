// A report that changes while open, and what a lost reply may claim.
import assert from "node:assert/strict";
import { expect as base } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

const expect = base.configure({ timeout: 6000 });

await workshop(async ({ browser, origin, post, snapshot }) => {
  const failed = [];
  const date = new Date().toISOString();
  const version = number => ({ number, base: number - 1, text: `Findings, take ${number}.`, date, job: "", files: [] });

  async function check(name, run, size = { width: 1440, height: 900 }) {
    const context = await browser.newContext({ viewport: size, serviceWorkers: "block", timezoneId: "UTC" });
    context.setDefaultTimeout(6000);
    const page = await context.newPage();
    // A made-up report whose versions arrive when the test says so.
    const brief = { id: "brief", title: "Long brief", bot: "pip", team: "hollow", approved: 0, versions: [version(1)] }, kept = [];
    const entry = { id: "brief-1", kind: "result", title: "Long brief", text: "", artifact: "brief", version: 1, bot: "pip", team: "hollow", date, read: true, archived: false };
    await context.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch(), body = await response.json();
      await route.fulfill({ response, json: { ...body, artifacts: [brief, ...body.artifacts ?? []], deliveries: [entry, ...body.deliveries ?? []] } });
    });
    await context.route("**/v1/hearth/artifacts/brief", async route => {
      const body = route.request().postDataJSON();
      if (body.action === "approve") kept.push(brief.approved = body.version);
      await route.fulfill({ json: { saved: true } });
    });
    const main = page.getByRole("main");
    const button = name => main.getByRole("button", { name, exact: true });
    const picker = main.getByLabel("Version", { exact: true });
    const news = main.getByRole("status").filter({ hasText: " is here." });
    try {
      await run({ page, main, button, picker, news, brief, kept });
      console.log(`ok   ${name}`);
    } catch (error) {
      failed.push(name);
      console.log(`FAIL ${name}: ${error.message.split("\n").slice(0, 4).join(" | ").slice(0, 300)}`);
    }
    await context.close();
  }
  // Counts what a screen reader would be told of new versions.
  const countNews = page => page.evaluate(() => {
    window.told = [];
    new MutationObserver(() => {
      const said = document.querySelector("main [role=status]")?.textContent ?? "";
      if (said !== window.told.at(-1)) window.told.push(said);
    }).observe(document.querySelector("main"), { childList: true, characterData: true, subtree: true });
  });
  const polled = async page => { for (let i = 0; i < 2; i++) await page.waitForResponse(r => new URL(r.url()).pathname === "/v1/hearth"); };

  for (const [name, size] of [["a wide window", undefined], ["a phone", { width: 390, height: 844 }]]) await check(`a new version waits to be shown in ${name}`, async ({ page, main, button, picker, news, brief, kept }) => {
    await page.goto(origin + "/artifacts");
    await main.getByRole("link", { name: /Long brief/ }).first().click();
    await main.getByText("Findings, take 1.").waitFor();
    assert.equal(new URL(page.url()).search, "");
    await countNews(page);
    brief.versions.push(version(2));
    await expect(picker.getByRole("option")).toHaveCount(2);
    await polled(page);
    await expect(picker, "the page moved to a version nobody asked for").toHaveValue("1");
    await expect(main.getByText("Findings, take 1.")).toBeVisible();
    await expect(news).toHaveText("Version 2 is here.Show version 2");
    assert.equal((await page.evaluate(() => window.told)).length, 1, "the new version was said more than once");
    await assertHobAccessibility(page, ".hb-readpage-status");
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the news runs off the side");
    await button("Keep it").click();
    await expect.poll(() => kept, "the version kept is not the one on screen").toEqual([1]);
    await expect(picker).toHaveValue("1");
    await button("Show version 2").click();
    await main.getByText("Findings, take 2.").waitFor();
    await expect(picker).toBeFocused();
    await expect(news).toHaveCount(0);
    await button("Keep it").click();
    await expect.poll(() => kept).toEqual([1, 2]);
    // Going back shows the first again, and version 2 is not news twice.
    await page.goBack();
    await main.getByText("Findings, take 1.").waitFor();
    await polled(page);
    await expect(news).toHaveCount(0);
  }, size);

  await check("a chosen version and a comparison stay put too", async ({ page, main, button, picker, news, brief }) => {
    brief.versions.push(version(2));
    await page.goto(origin + "/artifacts/brief?version=1");
    await main.getByText("Findings, take 1.").waitFor();
    await polled(page);
    await expect(news, "a version there all along was called new").toHaveCount(0);
    await picker.selectOption("2");
    await button("Compare").click();
    brief.versions.push(version(3));
    await expect(news).toContainText("Version 3 is here.");
    await expect(button("Keep version 2")).toBeVisible();
    await button("Show version 3").click();
    await main.getByText("Findings, take 3.").waitFor();
    await expect(button("Close comparison")).toHaveCount(0);
    assert.ok(await page.evaluate(() => document.activeElement !== document.body), "focus was lost with the button");
  });

  await check("a version named before it is there doesn't take over the page", async ({ page, main, button, picker, news, brief }) => {
    await page.goto(origin + "/artifacts/brief?version=2");
    await main.getByText("Findings, take 1.").waitFor();
    brief.versions.push(version(2));
    await expect(news).toBeVisible();
    await expect(picker).toHaveValue("1");
    await button("Show version 2").click();
    await main.getByText("Findings, take 2.").waitFor();
  });

  // The server's own report from here on.
  const path = "/artifacts/support-report", posts = "**/v1/hearth/artifacts/support-report";
  const words = page => page.getByLabel("What would you like changed or reviewed?");
  const asked = async outcome => (await snapshot()).jobs.filter(job => job.outcome === outcome);
  const alert = main => main.locator("#hb-followup").getByRole("alert");
  const handOff = async (page, text) => {
    await words(page).fill(text);
    await page.getByLabel("Who should take it?").selectOption("fern");
  };
  // Loses replies and, while down, everything the page reads back.
  const breakLine = async (page, { arrives = true } = {}) => {
    const line = { down: false, sent: [], answer: undefined };
    await page.route(/\/v1\/hearth$/, route => line.down ? route.abort() : route.fallback());
    await page.route(posts, async route => {
      line.sent.push(route.request().postDataJSON());
      if (line.answer) return route.fulfill(line.answer);
      if (line.sent.length > 1) return route.continue();
      if (arrives) await route.fetch();
      line.down = true;
      await route.abort();
    });
    return line;
  };

  await check("a handoff whose reply is lost starts one job", async ({ page, main, button }) => {
    await page.goto(origin + path);
    const line = await breakLine(page);
    await handOff(page, "Check it once");
    await button("Hand off").click();
    await expect(alert(main)).toHaveText("No reply, so it may have started. Pressing Hand off again is safe.");
    await expect(words(page)).toHaveValue("Check it once");
    // The words and the request outlive the page.
    await page.getByRole("link", { name: "Schedules", exact: true }).first().click();
    await expect(words(page)).toHaveCount(0);
    await page.goBack();
    await expect(words(page)).toHaveValue("Check it once");
    await expect(alert(main)).toContainText("it may have started");
    await button("Hand off").click();
    await expect.poll(() => line.sent.length).toBe(2);
    await expect(words(page)).toHaveValue("");
    line.down = false;
    const [job, ...more] = await asked("Check it once");
    assert.equal(more.length, 0, "a second press started a second job");
    await expect(page.getByRole("status").filter({ hasText: `Your request has started as HOB-${job.number}.` })).toBeVisible();
    await expect(alert(main)).toHaveCount(0);
  });

  await check("a lost handoff is cleared once its job shows", async ({ page, main, button }) => {
    await page.goto(origin + path);
    const line = await breakLine(page);
    await handOff(page, "Found by itself");
    await button("Hand off").click();
    await expect(alert(main)).toContainText("it may have started");
    line.down = false;
    await expect(words(page)).toHaveValue("");
    await expect(page.getByRole("status").filter({ hasText: /has started as HOB-\d+\./ })).toBeVisible();
    await expect(alert(main)).toHaveCount(0);
    // The same words later are new work.
    await handOff(page, "Found by itself");
    await button("Hand off").click();
    await expect.poll(async () => (await asked("Found by itself")).length).toBe(2);
  });

  await check("a refused repeat doesn't settle the first try", async ({ page, main, button }) => {
    await page.goto(origin + path);
    const line = await breakLine(page, { arrives: false });
    await handOff(page, "Refused in between");
    await button("Hand off").click();
    await expect(alert(main)).toContainText("it may have started");
    line.answer = { status: 400, json: { error: "the selected hob is not available" } };
    await button("Hand off").click();
    await expect(alert(main)).toHaveText("Your earlier try may have started, so check Jobs first. This one was refused: the selected hob is not available.");
    await expect(words(page)).toHaveValue("Refused in between");
    line.answer = undefined;
    line.down = false;
    await button("Hand off").click();
    await expect(words(page)).toHaveValue("");
    assert.equal(new Set(line.sent.map(body => body.request)).size, 1);
    assert.equal((await asked("Refused in between")).length, 1);
  });

  for (const [change, edit] of [
    ["words", page => words(page).fill("Second thought")],
    ["hob", page => page.getByLabel("Who should take it?").selectOption("bracken")],
    ["page", page => page.getByRole("link", { name: "Schedules", exact: true }).first().click()],
  ]) await check(`a lost reply is still said after changing the ${change}`, async ({ page, main, button }) => {
    await page.goto(origin + path);
    let free;
    const held = new Promise(resolve => { free = resolve; });
    let posts = 0;
    await page.route("**/v1/hearth/artifacts/support-report", async route => { posts++; await held; await route.abort(); });
    const first = `First words, then another ${change}`;
    await handOff(page, first);
    await button("Hand off").click();
    await expect.poll(() => posts).toBe(1);
    await edit(page);
    // The address changes before this page is taken down.
    if (change === "page") await page.waitForURL("**/schedules");
    free();
    await expect(page.getByRole("status").filter({ hasText: `No clear answer to “${first}”, so check Jobs before sending it again.` })).toBeVisible();
    if (change === "page") {
      await expect(words(page)).toHaveCount(0);
      await page.goBack();
    }
    else await handOff(page, first);
    await expect(alert(main), "the note went with the edit").toHaveText("No reply, so it may have started. Pressing Hand off again is safe.");
  });

  await check("a lost reply is still said beside a comparison", async ({ page, button, brief }) => {
    brief.versions.push(version(2));
    await page.goto(origin + "/artifacts/brief?version=2");
    let free, sending = false;
    const held = new Promise(resolve => { free = resolve; });
    await page.route("**/v1/hearth/artifacts/brief", async route => { sending = true; await held; await route.abort(); });
    await handOff(page, "Said beside a comparison");
    await button("Hand off").click();
    await expect.poll(() => sending).toBe(true);
    await button("Compare").click();
    await button("Close comparison").waitFor();
    free();
    await expect(page.getByRole("status").filter({ hasText: "No clear answer to “Said beside a comparison”" })).toBeVisible();
  });

  await check("a lost handoff is named by its own job, not a copy", async ({ page, main, button }) => {
    await page.goto(origin + path);
    const line = await breakLine(page);
    await handOff(page, "Copied since");
    await button("Hand off").click();
    await expect(alert(main)).toContainText("it may have started");
    const [first] = await asked("Copied since");
    for (const action of ["cancel", "retry"]) await post(`/v1/hearth/jobs/${first.id}`, { action });
    line.down = false;
    await expect(page.getByRole("status").filter({ hasText: `Your request has started as HOB-${first.number}.` })).toBeVisible();
  });

  await check("an older server is sent no request and nothing is called safe", async ({ page, main, button }) => {
    await page.route(/\/v1\/hearth$/, async route => {
      const response = await route.fetch(), { followsOnce, ...older } = await response.json();
      await route.fulfill({ response, json: older });
    });
    const sent = [];
    await page.route(posts, route => { sent.push(route.request().postDataJSON()); return route.abort(); });
    await page.goto(origin + path);
    await handOff(page, "To an older one");
    await button("Hand off").click();
    await expect(alert(main)).toHaveText("No reply, so it may have started. Check Jobs before pressing Hand off again.");
    assert.ok(!("request" in sent[0]), "an older server was sent a field it refuses");
  });

  await check("keeping a version claims only what is known", async ({ page, main, button, picker }) => {
    await page.goto(origin + path);
    await button("Keep it").waitFor();
    let arrives = false, down = true;
    await page.route(/\/v1\/hearth$/, route => down ? route.abort() : route.fallback());
    await page.route(posts, async route => { if (arrives) await route.fetch(); await route.abort(); });
    await button("Keep it").click();
    await expect(page.getByText("No reply, so version 1 may have been kept. Keeping it again is safe.")).toBeVisible();
    arrives = true;
    down = false;
    await button("Keep it").click();
    await expect(page.getByRole("status").filter({ hasText: "Version 1 kept." })).toBeVisible();
    await expect(picker.getByRole("option", { name: "Version 1, kept" })).toBeAttached();
    // Sharing is checked the same way, both on and off.
    await button("Share").click();
    const account = page.getByLabel(/^Their Hob account/), status = text => page.getByRole("status").filter({ hasText: text });
    await account.fill("reviewer");
    arrives = false;
    await button("Give access").click();
    await expect(status("No reply, so access may have been given. Pressing Give access again is safe.")).toBeVisible();
    arrives = true;
    await button("Give access").click();
    await expect(status("Access granted. Send them the link.")).toBeVisible();
    arrives = false;
    await button("Stop sharing").click();
    await expect(status("No reply, so sharing may not have stopped. Pressing Stop sharing again is safe.")).toBeVisible();
    arrives = true;
    await button("Stop sharing").click();
    await expect(status("Sharing stopped.")).toBeVisible();
  });

  await check("a revision whose reply is lost starts one job", async ({ page, main, button }) => {
    await page.goto(origin + path);
    const line = await breakLine(page);
    await words(page).fill("Add an owner");
    await button("Ask for changes").click();
    await expect(alert(main)).toHaveText("No reply, so it may have started. Pressing Ask for changes again is safe.");
    await button("Ask for changes").click();
    await expect.poll(() => line.sent.length).toBe(2);
    await expect(words(page)).toHaveValue("");
    line.down = false;
    assert.equal((await asked("Add an owner")).length, 1);
    // What was asked for waits to be shown as well.
    await expect(button("Show version 2")).toBeVisible({ timeout: 20_000 });
    await expect(main.getByLabel("Version", { exact: true })).toHaveValue("1");
  });

  // Someone it is shared with reads and downloads it as before.
  {
    await post("/v1/hearth/artifacts/support-report", { action: "approve", version: 2, expected: 1 });
    await post("/v1/hearth/artifacts/support-report", { action: "share", version: 2, expected: 2, account: "user:reviewer" });
    const owned = (await snapshot()).artifacts.find(a => a.id === "support-report").versions[1];
    const context = await browser.newContext({ serviceWorkers: "block" }), page = await context.newPage();
    await page.goto(origin + "/settings");
    const reviewer = page.getByRole("button", { name: "Use sample reviewer", exact: true });
    // Settings first moves to its own address, which is not the reload.
    await reviewer.waitFor();
    const reloaded = page.waitForEvent("framenavigated", frame => frame === page.mainFrame());
    await reviewer.click();
    await reloaded;
    const [answer] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === "/v1/hearth/shared/support-report"),
      page.goto(origin + "/shared/support-report"),
    ]);
    await page.getByRole("heading", { name: "What people keep asking us", level: 1 }).waitFor();
    assert.match(await page.locator("main").innerText(), /Shared report · version 2/i);
    assert.deepEqual(Object.keys(await answer.json()).sort(), ["id", "title", "versions"]);
    const files = page.getByRole("main").getByRole("button", { name: "Download", exact: true });
    if (owned.files.length > 1) await files.click();
    for (const file of owned.files) {
      const downloading = page.waitForEvent("download");
      if (owned.files.length > 1 && !await page.getByRole("link", { name: file.name }).isVisible()) await files.click();
      await page.getByRole("main").getByRole("link", { name: file.name }).click();
      assert.equal((await downloading).suggestedFilename(), file.name);
    }
    await context.close();
  }

  assert.deepEqual(failed, []);
});
