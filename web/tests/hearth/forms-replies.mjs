// New job and Watch: what a lost reply may claim, and what the form keeps.
import assert from "node:assert/strict";
import { expect as base } from "playwright/test";
import { answeredOnLeaving } from "./helpers/leaving.mjs";
import { workshop } from "./workshop.mjs";

const expect = base.configure({ timeout: 4000 });

await workshop(async ({ browser, origin, post, snapshot }) => {
  const failed = [];
  async function check(name, run, size = { width: 1440, height: 900 }, options = {}) {
    const context = await browser.newContext({ viewport: size, serviceWorkers: "block", timezoneId: "UTC", ...options });
    context.setDefaultTimeout(5000);
    const page = await context.newPage();
    const text = page.getByRole("textbox", { name: "What needs doing?", exact: true });
    const button = name => page.getByRole("button", { name, exact: true });
    const radio = name => page.getByRole("radio", { name, exact: true });
    const nav = name => page.getByRole("link", { name, exact: true }).first();
    try {
      await run({ page, text, button, radio, nav });
      console.log(`ok   ${name}`);
    } catch (error) {
      failed.push(name);
      console.log(`FAIL ${name}: ${error.message.split("\n").slice(0, 3).join(" | ").slice(0, 260)}`);
    }
    await context.close();
  }
  // The server gets the first request, and its reply never arrives.
  const loseReply = async (page, path) => {
    let lost = 0;
    await page.route(`**/v1/hearth/${path}`, async route => {
      if (route.request().method() !== "POST" || lost++) return route.continue();
      await route.fetch();
      await route.abort();
    });
  };
  const jobs = async outcome => (await snapshot()).jobs.filter(job => job.outcome === outcome);
  const focused = page => page.evaluate(() => !!document.activeElement && document.activeElement !== document.body);

  const lose = async (page, path, { arrives = true, then } = {}) => {
    let lost = 0;
    await page.route(`**/v1/hearth/${path}`, async route => {
      if (route.request().method() !== "POST" || lost++) return route.continue();
      if (arrives) await route.fetch();
      await then?.(route.request().postDataJSON());
      await route.abort();
    });
  };
  // Lets a test stop the page reading anything back.
  const offlineSwitch = async page => {
    const line = { down: false };
    await page.route(/\/v1\/hearth$/, route => line.down ? route.abort() : route.continue());
    return line;
  };
  const alerts = page => page.getByRole("main").getByRole("alert");
  const list = async (kind, match) => ((await snapshot())[kind] ?? []).filter(match);
  const started = /\/(threads|jobs)\/(?!new)/;
  const csv = (name, body) => ({ name, mimeType: "text/plain", buffer: Buffer.from(body) });

  await check("A a space in a watch's name saves it once", async ({ page, button }) => {
    await page.goto(origin + "/schedules/monitor");
    const line = await offlineSwitch(page);
    await lose(page, "monitors", { then: () => { line.down = true; } });
    await button("Fill sample connection").click();
    await page.getByLabel("Name for this watch").fill("Spaced watch ");
    await button("Start watching").click();
    await expect(alerts(page)).toContainText("it may have saved");
    line.down = false;
    await button("Start watching").click();
    await page.waitForURL(origin + "/schedules");
    assert.equal((await list("monitors", m => m.name === "Spaced watch")).length, 1);
  });

  await check("B changed schedule settings are not called saved", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new?cadence=daily");
    const line = await offlineSwitch(page);
    await lose(page, "schedules", { then: () => { line.down = true; } });
    await text.fill("Change my time");
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("it may have saved");
    line.down = false;
    await page.getByLabel("At", { exact: true }).fill("09:15");
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("Your earlier try was saved with other settings");
    await expect(page.getByRole("link", { name: "Open Schedules" })).toBeVisible();
    await expect(text).toHaveValue("Change my time");
    assert.equal((await list("schedules", s => s.outcome === "Change my time")).length, 1);
  });

  await check("B changed watch settings are not called saved", async ({ page, button }) => {
    await page.goto(origin + "/schedules/monitor");
    const line = await offlineSwitch(page);
    await lose(page, "monitors", { then: () => { line.down = true; } });
    await button("Fill sample connection").click();
    await page.getByLabel("Name for this watch").fill("Changed watch");
    await button("Start watching").click();
    await expect(alerts(page)).toContainText("it may have saved");
    line.down = false;
    await page.getByLabel("Minutes between checks").fill("45");
    await button("Start watching").click();
    await expect(alerts(page)).toContainText("Your earlier try was saved with other settings");
    await expect(page.getByLabel("Name for this watch")).toHaveValue("Changed watch");
    assert.equal((await list("monitors", m => m.name === "Changed watch")).length, 1);
  });

  await check("H another tab's schedule isn't taken for yours", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new?cadence=daily");
    await lose(page, "schedules", { arrives: false, then: body => post("/v1/hearth/schedules", { ...body, request: "another-tab" }) });
    await text.fill("Two tabs");
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("it may have saved");
    await expect(text).toHaveValue("Two tabs");
    await button("Start the schedule").click();
    await page.waitForURL(origin + "/schedules");
    assert.equal((await list("schedules", s => s.outcome === "Two tabs")).length, 2);
  });

  for (const path of ["schedules", "monitors"]) await check(`N a first save in ${path} that lands after the second adds nothing`, async ({ page, text, button }) => {
    const watch = path === "monitors", name = `Late ${path}`, press = watch ? "Start watching" : "Start the schedule";
    let first;
    await page.goto(origin + (watch ? "/schedules/monitor" : "/jobs/new?cadence=daily"));
    await lose(page, path, { arrives: false, then: body => { first = body; } });
    if (watch) await button("Fill sample connection").click();
    await (watch ? page.getByLabel("Name for this watch") : text).fill(name);
    await button(press).click();
    await expect(alerts(page)).toContainText("it may have saved");
    await button(press).click();
    await page.waitForURL(origin + "/schedules");
    const saved = () => list(path, item => (watch ? item.name : item.outcome) === name);
    const [{ id }] = await saved();
    assert.equal((await post(`/v1/hearth/${path}`, first)).id, id);
    assert.equal((await saved()).length, 1);
  });

  await check("O leaving a half-saved watch keeps its draft, not its key, and saves it once", async ({ page, button, nav }) => {
    const name = page.getByLabel("Name for this watch"), secret = page.getByLabel("Key or token"), gone = page.getByText("The key isn't kept when you leave this page.");
    await page.goto(origin + "/schedules/monitor");
    const line = await offlineSwitch(page);
    await lose(page, "monitors", { then: () => { line.down = true; } });
    await button("Fill sample connection").click();
    await name.fill("Half saved");
    await page.getByText("Needs a password or a fix?", { exact: true }).click();
    await secret.fill("test-only-key");
    await button("Start watching").click();
    await expect(alerts(page)).toContainText("it may have saved");
    await nav("Files").click();
    await expect(name).toHaveCount(0);
    await page.goBack();
    await expect(name).toHaveValue("Half saved");
    await expect(gone).toBeVisible();
    await expect(secret).toHaveValue("");
    assert.ok(!(await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, history.state]))).includes("test-only-key"), "the key was stored");
    await secret.fill("test-only-key");
    await expect(gone).toHaveCount(0);
    line.down = false;
    await button("Start watching").click();
    await page.waitForURL(origin + "/schedules");
    assert.equal((await list("monitors", m => m.name === "Half saved")).length, 1);
    await page.goBack();
    await expect(name).toHaveValue("");
  });

  await check("P a watch saved while away leaves nothing to save again", async ({ page, button, nav }) => {
    const name = page.getByLabel("Name for this watch");
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/v1/hearth/monitors", async route => { await held; await route.continue(); });
    await page.goto(origin + "/schedules/monitor");
    await button("Fill sample connection").click();
    await name.fill("Saved while away");
    await button("Start watching").click();
    await expect(button("Saving…")).toBeVisible();
    await nav("Files").click();
    await expect(name).toHaveCount(0);
    await page.goBack();
    await expect(name).toHaveValue("Saved while away");
    await expect(button("Saving…")).toBeVisible();
    // Nothing typed now could be part of what is being saved.
    await name.pressSequentially("!");
    await expect(name).toHaveValue("Saved while away");
    release();
    await expect(name).toHaveValue("");
    await expect(button("Start watching")).toBeVisible();
    assert.equal((await list("monitors", m => m.name === "Saved while away")).length, 1);
  });

  await check("Q a save kept but answered as refused is not repeated", async ({ page, text, button }) => {
    for (const [address, path, press] of [["/schedules/monitor", "monitors", "Start watching"], ["/jobs/new?cadence=daily", "schedules", "Start the schedule"]]) {
      await page.route(`**/v1/hearth/${path}`, async route => { await route.fetch(); await route.fulfill({ status: 400, json: { error: "The store gave no answer" } }); }, { times: 1 });
      await page.goto(origin + address);
      if (path === "monitors") await button("Fill sample connection").click();
      await (path === "monitors" ? page.getByLabel("Name for this watch") : text).fill("Kept anyway");
      await button(press).click();
      await expect(alerts(page)).toContainText("The store gave no answer");
      await button(press).click();
      await page.waitForURL(origin + "/schedules");
      assert.equal((await list(path, item => (item.name ?? item.outcome) === "Kept anyway")).length, 1);
    }
  });

  await check("R new words after a lost reply don't hide the first schedule", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new?cadence=daily");
    const line = await offlineSwitch(page);
    await lose(page, "schedules", { then: () => { line.down = true; } });
    await text.fill("Scan the shelves");
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("it may have saved");
    line.down = false;
    await text.fill("Scan the shelves again");
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("Your earlier try was saved with other settings");
    assert.equal((await list("schedules", s => s.outcome.startsWith("Scan the shelves"))).length, 1);
    await button("Start the schedule").click();
    await page.waitForURL(origin + "/schedules");
    assert.equal((await list("schedules", s => s.outcome.startsWith("Scan the shelves"))).length, 2);
  });

  await check("S settings changed after a lost reply are still there on return", async ({ page, button, nav }) => {
    const name = page.getByLabel("Name for this watch"), minutes = page.getByLabel("Minutes between checks");
    const line = await offlineSwitch(page);
    let posts = 0;
    await page.route("**/v1/hearth/monitors", async route => {
      if (!posts++) await route.fetch();
      line.down = true;
      await route.abort();
    });
    await page.goto(origin + "/schedules/monitor");
    await button("Fill sample connection").click();
    await name.fill("Changed twice");
    await button("Start watching").click();
    await expect(alerts(page)).toContainText("it may have saved");
    await minutes.fill("45");
    await button("Start watching").click();
    await expect.poll(() => posts).toBe(2);
    await expect(alerts(page)).toContainText("it may have saved");
    line.down = false;
    const read = page.waitForResponse(/\/v1\/hearth$/);
    await page.evaluate(() => dispatchEvent(new Event("focus")));
    await nav("Files").click();
    await read;
    await page.goBack();
    await expect(name).toHaveValue("Changed twice");
    await expect(minutes).toHaveValue("45");
  });

  await check("T a hob chosen after a link stays chosen on Back", async ({ page, nav }) => {
    const name = page.getByLabel("Name for this watch"), hob = page.getByRole("combobox", { name: "Hob", exact: true });
    await page.goto(origin + "/schedules/monitor?bot=fern");
    await expect(hob).toHaveValue("fern");
    await hob.selectOption("pip");
    await name.fill("For Pip");
    await nav("Files").click();
    await expect(name).toHaveCount(0);
    await page.goBack();
    await expect(name).toHaveValue("For Pip");
    await expect(hob).toHaveValue("pip");
  });

  await check("U a page left open while the node goes back a version says to reload", async ({ page, text, button }) => {
    await page.route(/\/v1\/hearth$/, async route => {
      const response = await route.fetch(), { savesOnce, ...older } = await response.json();
      await route.fulfill({ response, json: older });
    });
    for (const path of ["monitors", "schedules"]) await page.route(`**/v1/hearth/${path}`, route => route.fulfill({ status: 400, json: { error: "invalid or oversized request" } }));
    for (const [address, press] of [["/schedules/monitor", "Start watching"], ["/jobs/new?cadence=daily", "Start the schedule"]]) {
      await page.goto(origin + address);
      if (press === "Start watching") await button("Fill sample connection").click();
      else await text.fill("After going back");
      await button(press).click();
      await expect(alerts(page)).toContainText("Not saved. This page and this node are on different versions. Reload the page and try again.");
    }
    await expect(text).toHaveValue("After going back");
    // One whose reply was lost first may be there already.
    await page.unroute("**/v1/hearth/schedules");
    await page.route("**/v1/hearth/schedules", route => route.abort(), { times: 1 });
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("it may have saved");
    await page.route("**/v1/hearth/schedules", route => route.fulfill({ status: 400, json: { error: "invalid or oversized request" } }));
    await button("Start the schedule").click();
    await expect(alerts(page)).toContainText("Your earlier try may have saved, so check Schedules first.");
  });

  await check("C Try it once keeps the schedule", async ({ page, text, button, radio }) => {
    await page.goto(origin + "/jobs/new?cadence=daily");
    await lose(page, "jobs");
    await text.fill("Trial run only");
    await button("Try it once").click();
    await expect(alerts(page).first()).toBeVisible();
    await button("CSV").click();
    await button("Try it once").click();
    await page.getByRole("link", { name: /^Open HOB-/ }).click();
    await page.waitForURL(started);
    await page.goBack();
    await expect(text).toHaveValue("Trial run only");
    await expect(radio("Daily")).toBeChecked();
  });

  await check("D the same words later start a new job", async ({ page, text, button, nav }) => {
    await page.goto(origin + "/jobs/new");
    await lose(page, "jobs");
    await text.fill("Same words later");
    await button("Start now").click();
    await expect(alerts(page).first()).toBeVisible();
    await nav("Jobs").click();
    await expect.poll(async () => (await list("jobs", j => j.outcome === "Same words later" && j.state === "delivered")).length, { timeout: 15000 }).toBe(1);
    await page.waitForTimeout(2500);
    await page.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await expect(alerts(page)).toContainText(/already started as HOB-\d+\./);
    await button("Start another").click();
    await page.waitForURL(started);
    assert.equal((await list("jobs", j => j.outcome === "Same words later")).length, 2);
  });

  await check("D coming back to a lost start opens the job it started", async ({ page, text, button, nav }) => {
    await page.goto(origin + "/jobs/new");
    await lose(page, "jobs");
    await text.fill("Come back to this");
    await button("Start now").click();
    await expect(alerts(page).filter({ hasText: "already started" })).toBeVisible({ timeout: 15000 });
    for (let visit = 0; visit < 2; visit++) {
      await nav("Schedules").click();
      await page.waitForURL("**/schedules");
      await page.goBack();
      await expect(alerts(page)).toContainText(/already started as HOB-\d+\./);
      await expect(button("Start another")).toBeVisible();
    }
    await button("Start now").click();
    await page.waitForURL(started);
    assert.equal((await list("jobs", j => j.outcome === "Come back to this")).length, 1);
  });

  await check("D clearing the form forgets the start it came from", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    await lose(page, "jobs");
    await text.fill("Clear and write again");
    await button("Start now").click();
    await expect(alerts(page).filter({ hasText: "already started" })).toBeVisible({ timeout: 15000 });
    await button("Clear").click();
    await text.fill("Clear and write again");
    await expect(button("Start another")).toHaveCount(0);
    await button("Start now").click();
    await page.waitForURL(started);
    assert.equal((await list("jobs", j => j.outcome === "Clear and write again")).length, 2);
  });

  await check("M a second file of the same name says it replaced the first", async ({ page, text }) => {
    await page.goto(origin + "/jobs/new");
    await text.fill("Read these notes");
    await page.locator("summary", { hasText: "Name, files and links" }).click();
    const file = page.getByLabel("Add a text or CSV file");
    await file.setInputFiles(csv("notes.txt", "one"));
    await file.setInputFiles(csv("notes.txt", "one"));
    await expect(page.getByText("notes.txt replaced the file of that name.")).toHaveCount(0);
    await file.setInputFiles(csv("notes.txt", "two"));
    await expect(page.getByText("notes.txt replaced the file of that name.")).toBeVisible();
    await expect(page.getByRole("button", { name: "Remove notes.txt" })).toHaveCount(1);
  });

  await check("E the lead by name is the same job", async ({ page, text, button, radio }) => {
    await page.goto(origin + "/jobs/new");
    await lose(page, "jobs");
    await text.fill("Anyone then Bracken");
    await button("Start now").click();
    await expect(alerts(page).first()).toBeVisible();
    await radio("Bracken").check();
    await button("Start now").click();
    await page.waitForURL(started);
    assert.equal((await list("jobs", j => j.outcome === "Anyone then Bracken")).length, 1);
  });

  await check("F words from chat don't inherit a schedule", async ({ page, text, button, radio, nav }) => {
    await page.goto(origin + "/schedules");
    await nav("New schedule").click();
    await text.fill("Unfinished daily");
    await button("CSV").click();
    const composer = page.getByPlaceholder("Message Bracken…");
    await composer.fill("/job Do this now");
    await composer.press("Enter");
    await expect(text).toHaveValue("Do this now");
    await expect(radio("Now")).toBeChecked();
    await expect(button("CSV")).toHaveAttribute("aria-pressed", "false");
  });

  await check("G a reload keeps a schedule a schedule", async ({ page, text, radio, nav }) => {
    await page.goto(origin + "/schedules");
    await nav("New schedule").click();
    await text.waitFor();
    await page.reload();
    await expect(radio("Daily")).toBeChecked();
    await radio("Weekly").check();
    await expect(radio("Weekly")).toBeFocused();
    await page.reload();
    await expect(radio("Weekly")).toBeChecked();
    await radio("Now").check();
    await page.reload();
    await expect(radio("Now")).toBeChecked();
    assert.equal(page.url(), origin + "/jobs/new");
  });

  for (const [width, height] of [[390, 844], [390, 420], [320, 568]]) {
    await check(`I Start now stays in reach at ${width}x${height}`, async ({ page, text, button }) => {
      await page.goto(origin + "/jobs/new");
      await text.tap();
      await page.keyboard.type("Typing");
      await expect(button("Start now")).toBeInViewport({ ratio: 1 });
      const covered = await text.evaluate(el => {
        const box = el.getBoundingClientRect();
        return [[box.left + 8, box.top + 4], [box.right - 8, box.top + 4], [box.left + 8, box.bottom - 4], [box.right - 8, box.bottom - 4]]
          .filter(([x, y]) => document.elementFromPoint(x, y) !== el).length;
      });
      assert.equal(covered, 0, `${covered} corners of the box are covered`);
    }, { width, height }, { hasTouch: true, isMobile: true });
  }

  await check("J a lost job reply says what to do", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    await lose(page, "jobs", { arrives: false });
    await text.fill("Never arrived");
    await button("Start now").click();
    await expect(alerts(page)).toContainText("it may have started. Pressing Start now again is safe");
  });

  await check("a job refused in between leaves the first its own request", async ({ page, text, button }) => {
    const sent = [];
    await page.route("**/v1/hearth/jobs", route => {
      sent.push(route.request().postDataJSON().request);
      if (sent.length === 1) return route.abort();
      return sent.length === 2 ? route.fulfill({ status: 500, json: { error: "The workshop is busy" } }) : route.continue();
    });
    await page.goto(origin + "/jobs/new");
    await text.fill("Sweep the path");
    await button("Start now").click();
    await expect(alerts(page)).toContainText("it may have started");
    await text.fill("Sweep the step");
    await button("Start now").click();
    await expect(alerts(page)).toContainText("The workshop is busy");
    await text.fill("Sweep the path");
    await button("Start now").click();
    await page.waitForURL(started);
    assert.equal(sent[2], sent[0], "a retry was sent as a different job");
    assert.notEqual(sent[1], sent[0], "a different job reused the first one's request");
  });

  await check("K Drawn from stays in its workshop", async ({ page }) => {
    await page.route("**/v1/groups", async route => {
      const response = await route.fetch();
      const { groups } = await response.json();
      await route.fulfill({ response, json: { groups: [...groups, { id: "other", name: "Other workshop", bots: 0 }] } });
    });
    const source = (await snapshot()).jobs.find(j => j.state === "delivered");
    await page.goto(`${origin}/jobs/new?from=${source.id}`);
    await expect(page.getByText("Drafted from")).toBeVisible();
    await page.getByLabel("Workshop", { exact: true }).selectOption("other");
    await expect(page.getByText("Drafted from")).toHaveCount(0);
  });

  await check("5 a send that finishes keeps focus off the page body", async ({ page, text, button, nav }) => {
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/v1/hearth/jobs", async route => { await held; await route.continue(); });
    await page.goto(origin + "/jobs/new");
    await text.fill("Focus on the button");
    await button("Start now").click();
    await nav("Jobs").click();
    await page.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await button("Starting…").or(button("Start now")).focus();
    release();
    await expect(text).toHaveValue("");
    await expect(text).toBeFocused();
  });

  await check("L and 7 files sit beside what was typed", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    const sent = [];
    await page.route("**/v1/hearth/jobs", route => { sent.push(route.request().postDataJSON()); return route.continue(); });
    await text.fill("Read both files");
    const section = page.locator("summary", { hasText: "Name, files and links" });
    await section.click();
    const context = page.getByRole("textbox", { name: "Context or reference links", exact: true });
    const file = page.getByLabel("Add a text or CSV file");
    const add = async (name, body) => {
      await file.setInputFiles(csv(name, body));
      await page.waitForTimeout(150);
    };
    await context.fill("Typed first");
    await add("a.txt", "AAA");
    await add("b.txt", "BBB");
    await add("c.txt", "C".repeat(12000));
    await add("d.txt", "D".repeat(17000));
    await expect(page.getByRole("main")).toContainText("d.txt would make this too long to send");
    await expect(context).toHaveValue("Typed first");
    await expect(section).toContainText("a.txt, b.txt, c.txt attached");
    await add("a-very-long-unbroken-file-name-that-has-to-wrap-on-a-narrow-phone.txt", "E");
    await page.setViewportSize({ width: 320, height: 568 });
    const long = await page.getByRole("button", { name: /^Remove a-very-long/ }).boundingBox();
    assert.ok(long.x >= 0 && long.x + long.width <= 320, `the long name's button spills to ${long.x + long.width}px`);
    await page.setViewportSize({ width: 1440, height: 900 });
    await button("Remove a-very-long-unbroken-file-name-that-has-to-wrap-on-a-narrow-phone.txt").click();
    await button("Remove c.txt").click();
    await context.fill("Replaced in one go");
    await button("Start now").click();
    await page.waitForURL(started);
    assert.equal(sent[0].context, "Replaced in one go\n\na.txt\nAAA\n\nb.txt\nBBB");
  });

  await check("M Clear empties what was kept", async ({ page, text, button, nav }) => {
    await page.goto(origin + "/jobs/new");
    await expect(button("Clear")).toHaveCount(0);
    await text.fill("Something");
    await page.getByText("Name, files and links").click();
    const title = page.getByLabel("Job title (optional)");
    await title.fill("Left over");
    await nav("Jobs").click();
    await page.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await button("Clear").click();
    await expect(text).toHaveValue("");
    await expect(text).toBeFocused();
    await expect(button("Clear")).toHaveCount(0);
    await page.getByText("Name, files and links").click();
    await expect(title).toHaveValue("");
  });

  for (const [where, leave] of [
    ["another page", ({ nav }) => nav("Home").click()],
    ["a new form", async ({ page }) => {
      await page.keyboard.press("Control+k");
      await page.keyboard.type("New job");
      await page.getByRole("option", { name: "New job", exact: true }).click();
    }],
  ]) await check(`a job answered as you leave for ${where} does not take you to it`, async found => {
    const { page, text, button } = found;
    await answeredOnLeaving(page, "/v1/hearth/jobs", "/v1/hearth");
    await page.goto(`${origin}/jobs/new`);
    await text.fill(`Left for ${where}`);
    await button("Start now").click();
    await page.waitForFunction(() => window.answered);
    await leave(found);
    await page.getByRole("status").filter({ hasText: "Job started." }).waitFor();
    assert.equal(new URL(page.url()).pathname, where === "a new form" ? "/jobs/new" : "/");
  });

  assert.deepEqual(failed, []);
});
