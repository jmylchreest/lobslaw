// New job and Watch: lost replies, what fills the form, focus, the phone bar and attached files.
import assert from "node:assert/strict";
import { expect as base } from "playwright/test";
import { workshop } from "./workshop.mjs";

const expect = base.configure({ timeout: 4000 });

await workshop(async ({ browser, origin, snapshot }) => {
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

  await check("1 an added space after a lost reply", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    await loseReply(page, "jobs");
    await text.fill("Count the space jars");
    await button("Start now").click();
    await expect(page.getByRole("alert")).toBeVisible();
    await text.fill("Count the space jars ");
    await button("Start now").click();
    await page.waitForURL(/\/(threads|jobs)\/(?!new)/);
    assert.equal((await jobs("Count the space jars")).length, 1, "the job started twice");
  });

  await check("2a words from chat stay out of history and reload", async ({ page, text }) => {
    await page.goto(origin + "/jobs/new");
    const composer = page.getByPlaceholder("Message Bracken…");
    await composer.fill("/job private words about pay");
    await composer.press("Enter");
    await expect(text).toHaveValue("private words about pay");
    assert.ok(!(await page.evaluate(() => JSON.stringify(history.state))).includes("private"), "the words are in history.state");
    await page.reload();
    await expect(text).toHaveValue("");
  });

  await check("2b Back after starting brings nothing back", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new?outcome=Only+once+please");
    await button("Start now").click();
    await page.waitForURL(/\/(threads|jobs)\/(?!new)/);
    await page.goBack();
    await expect(text).toHaveValue("");
    await page.reload();
    await expect(text).toHaveValue("");
  });

  await check("3 pressing the current kind keeps edits", async ({ page, text }) => {
    await page.goto(origin + "/jobs/new?example=Morning+brief");
    await text.fill("My own words");
    await page.getByRole("navigation", { name: "What to start" }).getByText("A job", { exact: true }).click();
    await page.waitForTimeout(300);
    await expect(text).toHaveValue("My own words");
  });

  await check("4a a schedule stays one through Watch and back", async ({ page, button, radio, nav }) => {
    await page.goto(origin + "/schedules");
    await nav("New schedule").click();
    await page.getByLabel("At", { exact: true }).fill("07:15");
    await nav("Watch for a change").click();
    await nav("A job").click();
    await expect(radio("Daily")).toBeChecked();
    await expect(page.getByLabel("At", { exact: true })).toHaveValue("07:15");
  });

  for (const query of ["cadence=hourly", "example=Gone"]) {
    await check(`4b /schedules/new?${query} is Daily`, async ({ page, radio }) => {
      await page.goto(`${origin}/schedules/new?${query}`);
      await expect(radio("Daily")).toBeChecked();
    });
  }

  await check("5a a suggestion keeps focus", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    await button("Morning brief").focus();
    await page.keyboard.press("Enter");
    await expect(text).toBeFocused();
  });

  await check("5b Try the runs again keeps focus", async ({ page, button }) => {
    let asked = 0;
    await page.route("**/v1/hearth/preview-schedule", route => asked++ ? route.continue() : route.fulfill({ status: 500, json: { error: "no runs" } }));
    await page.goto(origin + "/jobs/new?cadence=daily&outcome=Runs");
    await button("Try the runs again").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("list", { name: "Next runs" })).toBeVisible();
    assert.ok(await focused(page), "focus fell to the page");
  });

  await check("5c coming back mid-send keeps focus", async ({ page, text, button, nav }) => {
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/v1/hearth/jobs", async route => { await held; await route.continue(); });
    await page.goto(origin + "/jobs/new");
    await text.fill("Sent while away");
    await button("Start now").click();
    await nav("Jobs").click();
    await page.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await text.focus();
    release();
    await expect(text).toHaveValue("");
    await expect(text).toBeFocused();
  });

  for (const [width, height] of [[390, 844], [320, 568], [390, 420]]) {
    await check(`6 the bar leaves the context field clear at ${width}x${height}`, async ({ page, text }) => {
      await page.goto(origin + "/jobs/new");
      await text.fill("Phone words");
      await page.getByText("Name, files and links").click();
      const context = page.getByRole("textbox", { name: "Context or reference links", exact: true });
      await context.focus();
      await page.keyboard.type("A link");
      const covered = await context.evaluate(el => {
        const box = el.getBoundingClientRect();
        return [[box.left + 8, box.top + 4], [box.right - 8, box.top + 4], [box.left + 8, box.bottom - 4], [box.right - 8, box.bottom - 4]]
          .filter(([x, y]) => document.elementFromPoint(x, y) !== el).length;
      });
      assert.equal(covered, 0, `${covered} corners of the field are covered`);
    }, { width, height }, { hasTouch: true, isMobile: true });
  }

  await check("6b Start now still works straight from a field", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    await text.fill("Tapped from the keyboard");
    await page.getByText("Name, files and links").click();
    await page.getByRole("textbox", { name: "Context or reference links", exact: true }).fill("x");
    await button("Start now").tap();
    await page.waitForURL(/\/(threads|jobs)\/(?!new)/);
  }, { width: 390, height: 844 }, { hasTouch: true, isMobile: true });

  await check("7 an attached file is named until it is removed", async ({ page, text, button, nav }) => {
    await page.goto(origin + "/jobs/new");
    await text.fill("Read the file");
    const section = page.locator("summary", { hasText: "Name, files and links" });
    await section.click();
    await page.getByLabel("Add a text or CSV file").setInputFiles({ name: "prices.csv", mimeType: "text/csv", buffer: Buffer.from("a,b") });
    await expect(section).toContainText("prices.csv");
    await nav("Jobs").click();
    await page.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await expect(section).toContainText("prices.csv");
    await section.click();
    await button("Remove prices.csv").click();
    await expect(section).not.toContainText("prices.csv");
  });

  await check("8 a changed retry says it already started", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new");
    await loseReply(page, "jobs");
    await text.fill("Format the figures");
    await button("Start now").click();
    await expect(page.getByRole("alert")).toBeVisible();
    await button("CSV").click();
    await button("Start now").click();
    await expect(page.getByRole("alert")).toContainText(/This has already started as HOB-\d+/);
    assert.ok(!(await page.getByRole("alert").innerText()).includes("reload"));
    await page.getByRole("link", { name: /^Open HOB-\d+$/ }).click();
    await page.waitForURL(/\/(threads|jobs)\/(?!new)/);
    assert.equal((await jobs("Format the figures")).length, 1);
  });

  await check("9 a refused fix opens its section", async ({ page, button }) => {
    await page.goto(origin + "/schedules/monitor");
    await button("Fill sample connection").click();
    const section = page.getByText("Needs a password or a fix?", { exact: true });
    await section.click();
    await page.getByLabel("Apply a specific fix on a match").check();
    await page.getByLabel("JSON request").fill("not json");
    const consent = page.getByLabel("On a match, run this exact action once and check the result.");
    await consent.check();
    await section.click();
    await button("Start watching").click();
    await expect(page.getByRole("alert")).toBeVisible();
    await expect(page.getByLabel("JSON request")).toBeVisible();
  });

  await check("10 New job buttons announce no dialog", async ({ page }) => {
    await page.goto(origin + "/hobs/pip");
    await expect(page.getByRole("button", { name: "Give a job", exact: true })).toBeVisible();
    assert.equal(await page.getByRole("button", { name: /^(New job|Give a job)$/ }).and(page.locator("[aria-haspopup]")).count(), 0);
    await page.goto(origin + "/board");
    await expect(page.getByRole("button", { name: "New job", exact: true }).first()).toBeVisible();
    assert.equal(await page.getByRole("button", { name: "New job", exact: true }).and(page.locator("[aria-haspopup]")).count(), 0);
  });

  await check("11 a long Japanese line can be scheduled", async ({ page, text, button }) => {
    const words = "価格を比べて".repeat(20);
    await page.goto(origin + "/jobs/new?cadence=daily");
    await text.fill(words);
    await button("Start the schedule").click();
    await page.waitForURL(origin + "/schedules");
    assert.equal((await snapshot()).schedules.filter(s => s.outcome === words).length, 1);
  });

  const schedules = async outcome => (await snapshot()).schedules.filter(s => s.outcome === outcome).length;
  await check("12a a lost schedule reply saves once", async ({ page, text, button }) => {
    await page.goto(origin + "/jobs/new?cadence=daily");
    await loseReply(page, "schedules");
    await text.fill("Lost but saved");
    await button("Start the schedule").click();
    await page.waitForURL(origin + "/schedules", { timeout: 2500 }).catch(() => button("Start the schedule").click());
    await page.waitForURL(origin + "/schedules");
    assert.equal(await schedules("Lost but saved"), 1, "saved twice");
  });

  await check("12b when it can't look it says so, and sends nothing more", async ({ page, text, button }) => {
    let offline = false, posts = 0;
    await page.route(/\/v1\/hearth$/, route => offline ? route.abort() : route.continue());
    await page.route("**/v1/hearth/schedules", async route => {
      if (posts++) return route.continue();
      await route.fetch();
      offline = true;
      await route.abort();
    });
    await page.goto(origin + "/jobs/new?cadence=daily");
    await text.fill("Lost and unseen");
    await button("Start the schedule").click();
    await expect(page.getByRole("alert")).toContainText("Check Schedules before trying again");
    await button("Start the schedule").click();
    await expect(page.getByRole("alert")).toContainText("Check Schedules before trying again");
    offline = false;
    await button("Start the schedule").click();
    await page.waitForURL(origin + "/schedules");
    assert.equal(posts, 1);
    assert.equal(await schedules("Lost and unseen"), 1);
  });

  await check("12c a lost watch reply saves once", async ({ page, button }) => {
    await page.goto(origin + "/schedules/monitor");
    await loseReply(page, "monitors");
    await button("Fill sample connection").click();
    await page.getByLabel("Name for this watch").fill("Lost watch");
    await button("Start watching").click();
    await page.waitForURL(origin + "/schedules", { timeout: 2500 }).catch(() => button("Start watching").click());
    await page.waitForURL(origin + "/schedules");
    assert.equal((await snapshot()).monitors.filter(m => m.name === "Lost watch").length, 1, "saved twice");
  });

  await check("13 Save as a routine keeps its hob when hobs load late", async ({ page, radio }) => {
    const job = (await snapshot()).jobs.find(j => j.state === "delivered" && j.bot === "pip");
    await page.route("**/v1/bots", async route => {
      await new Promise(resolve => setTimeout(resolve, 1500));
      await route.continue();
    });
    await page.goto(`${origin}/schedules/new?from=${job.id}`);
    await expect(radio("Pip")).toBeChecked();
  });

  await check("14 the minutes can be cleared and retyped", async ({ page }) => {
    await page.goto(origin + "/schedules/monitor");
    const minutes = page.getByLabel("Minutes between checks");
    await minutes.fill("");
    await expect(minutes).toHaveValue("");
    await minutes.pressSequentially("30");
    await expect(minutes).toHaveValue("30");
  });

  await check("15 the minutes field is a 44px target", async ({ page }) => {
    await page.goto(origin + "/schedules/monitor");
    const box = await page.getByLabel("Minutes between checks").boundingBox();
    assert.ok(box.width >= 44 && box.height >= 44, `${box.width}x${box.height}`);
  }, { width: 390, height: 844 }, { hasTouch: true, isMobile: true });

  assert.deepEqual(failed, []);
});
