// New job: every cadence, a lost reply, a late preview, a kept draft, focus after errors, old addresses.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, snapshot }) => {
  const open = async (options = {}) => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    return context.newPage();
  };
  const parts = page => ({
    text: page.getByRole("textbox", { name: "What needs doing?", exact: true }),
    when: name => page.getByRole("radio", { name, exact: true }),
    who: name => page.getByRole("radio", { name, exact: true }),
    button: name => page.getByRole("button", { name, exact: true }),
    summary: page.getByRole("complementary", { name: "Summary", exact: true }),
  });
  const jobsAsked = async outcome => (await snapshot()).jobs.filter(job => job.outcome === outcome && !job.origin);

  // Looks and fits at each size in light and dark.
  for (const [width, height] of [[1440, 900], [1024, 768], [390, 844]]) {
    for (const colorScheme of ["light", "dark"]) {
      const page = await open({ viewport: { width, height }, colorScheme });
      await page.goto(origin + "/jobs/new");
      const { text, when, button } = parts(page);
      await page.getByRole("heading", { level: 1, name: "New job", exact: true }).waitFor();
      await assert.equal(await page.locator("h1").count(), 1);
      await expect(button("Start now")).toBeDisabled();
      await expect(button("Start now")).toHaveAccessibleDescription("Describe the job first.");
      await text.fill("Summarise the support queue for " + "averylongunbrokenword".repeat(8));
      await when("Custom").check();
      await button("Tuesday").click();
      await page.getByText("Name, files and links", { exact: true }).click();
      await page.getByRole("list", { name: "Next runs" }).waitFor();
      await assertHobAccessibility(page);
      const sideways = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      assert.ok(sideways <= 0, `New job scrolls sideways at ${width}px`);
      if (width === 390) {
        // The buttons stay on screen above the menu while the form scrolls.
        await page.evaluate(() => window.scrollTo(0, 0));
        const bar = await button("Start the schedule").boundingBox();
        assert.ok(bar.y > 0 && bar.y + bar.height < height, `the start button is off screen on phones: ${bar.y}`);
      }
      await page.context().close();
    }
  }

  // Now: a lost reply and a double press start it once.
  {
    const page = await open();
    const posts = [];
    let reply = "refused";
    await page.route("**/v1/hearth/jobs", async route => {
      posts.push(route.request().postDataJSON());
      if (reply === "refused") return route.fulfill({ status: 500, json: { error: "The workshop is busy" } });
      if (reply === "sent") return route.continue();
      await route.fetch();
      await route.abort();
    });
    await page.goto(origin + "/hobs/pip");
    await page.getByRole("button", { name: "Give a job", exact: true }).click();
    await page.waitForURL(origin + "/jobs/new");
    const { text, who, button } = parts(page);
    await expect(text).toBeFocused();
    await expect(who("Pip")).toBeChecked();
    await text.fill("Tidy the reading list\nKeep the newest ten");
    await button("Start now").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("alert")).toContainText("The workshop is busy");
    await expect(button("Start now")).toBeFocused();
    reply = "lost";
    await button("Start now").click();
    await expect.poll(() => posts.length).toBe(2);
    await expect(page.getByRole("alert")).toBeVisible();
    await expect(button("Start now")).toBeFocused();
    // Leaving and coming back keeps the draft, and the retry is the same job.
    await page.getByRole("link", { name: "Schedules", exact: true }).first().click();
    await page.waitForURL(origin + "/schedules");
    await page.keyboard.press("Control+k");
    await page.getByRole("combobox", { name: "Search or ask anything", exact: true }).fill("new job");
    await page.keyboard.press("Enter");
    await expect(text).toHaveValue("Tidy the reading list\nKeep the newest ten");
    await expect(who("Pip")).toBeChecked();
    await expect(text).toBeFocused();
    reply = "sent";
    await button("Start now").dblclick();
    await page.waitForURL(/\/threads\/[^/]+$/);
    assert.equal(posts.length, 3, "a double press started the job twice");
    assert.deepEqual(posts.map(p => p.request), Array(3).fill(posts[0].request));
    assert.equal(posts[2].bot, "pip");
    assert.equal((await jobsAsked("Tidy the reading list\nKeep the newest ten")).length, 1, "a lost reply started the job twice");
    await page.goto(origin + "/jobs/new");
    await expect(text).toHaveValue("");
    await page.context().close();
  }

  // Each cadence: its runs are previewed, it is tried once, then created.
  {
    const page = await open();
    const { text, when, who, button, summary } = parts(page);
    const saved = [];
    await page.route("**/v1/hearth/schedules", route => {
      if (route.request().method() === "POST") saved.push(route.request().postDataJSON());
      return route.continue();
    });
    for (const [label, cadence, sentence] of [
      ["Once", "once", /once, on \w+ \d+ \w+ \d{4}, at 06:30 UTC time/],
      ["Daily", "daily", /every day at 06:30 UTC time/],
      ["Weekdays", "weekdays", /every weekday at 06:30 UTC time/],
      ["Weekly", "weekly", /every Monday at 06:30 UTC time/],
      ["Custom", "custom", /on Mondays and Thursdays at 06:30 UTC time/],
      ["Every 30 seconds · test", "quick", /every 30 seconds, as a test/],
    ]) {
      const outcome = `Check the ${cadence} notebook`;
      await page.goto(origin + "/jobs/new");
      await text.fill(outcome);
      await who("Fern").check();
      await when(label).check();
      if (cadence === "custom") {
        await expect(button("Start the schedule")).toBeDisabled();
        await expect(button("Start the schedule")).toHaveAccessibleDescription("Choose at least one day.");
        for (const day of ["Monday", "Thursday"]) await button(day).click();
      }
      await expect(summary).toContainText(sentence);
      await expect(summary.getByRole("status").first()).toContainText(/^First run: /);
      const runs = summary.getByRole("listitem");
      await expect(runs).toHaveCount(cadence === "once" ? 1 : 4);
      await button("Try it once").click();
      await page.waitForURL(/\/threads\/[^/]+$/);
      assert.equal((await jobsAsked(outcome)).length, 1, `${cadence} was not tried once`);
      await page.goBack();
      // The draft is still there to be scheduled.
      await expect(text).toHaveValue(outcome);
      await expect(when(label)).toBeChecked();
      await button("Start the schedule").click();
      await page.waitForURL(origin + "/schedules");
      const made = (await snapshot()).schedules.filter(s => s.outcome === outcome);
      assert.equal(made.length, 1, `${cadence} was not saved once`);
      assert.equal(made[0].cadence, cadence);
      await page.goto(origin + "/jobs/new");
      await expect(text).toHaveValue("");
    }
    assert.equal(saved.length, 6);
    await page.context().close();
  }

  // A refused schedule keeps everything and the focus.
  {
    const page = await open();
    const { text, button } = parts(page);
    await page.route("**/v1/hearth/schedules", route => route.fulfill({ status: 409, json: { error: "not saved in this test" } }));
    await page.goto(origin + "/jobs/new?cadence=daily");
    await text.fill("Keep this");
    await button("Start the schedule").focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("alert")).toContainText("not saved in this test");
    await expect(button("Start the schedule")).toBeFocused();
    await expect(text).toHaveValue("Keep this");
    await page.context().close();
  }

  // Leaving while a schedule is being saved: it can't be sent again, and the draft clears when it lands.
  {
    const page = await open();
    const { text, button } = parts(page);
    let release, posts = 0;
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/v1/hearth/schedules", async route => {
      if (route.request().method() !== "POST") return route.continue();
      posts++;
      await held;
      await route.continue();
    });
    await page.goto(origin + "/jobs/new?cadence=daily");
    await text.fill("Sent while I looked away");
    await button("Start the schedule").click();
    await page.getByRole("link", { name: "Files", exact: true }).first().click();
    await page.waitForURL(origin + "/artifacts");
    await page.getByRole("heading", { level: 1, name: "Files", exact: true }).waitFor();
    await page.goBack();
    await expect(button("Start the schedule")).toHaveAttribute("aria-disabled", "true");
    await button("Start the schedule").click({ force: true });
    await page.getByRole("link", { name: "Files", exact: true }).first().click();
    release();
    await expect.poll(async () => (await snapshot()).schedules.filter(s => s.outcome === "Sent while I looked away").length).toBe(1);
    await expect(page.getByText("Schedule saved.")).toBeVisible();
    assert.equal(new URL(page.url()).pathname, "/artifacts", "a late save moved the page");
    assert.equal(posts, 1);
    await page.goBack();
    await expect(text).toHaveValue("");
    await page.context().close();
  }

  // A late preview never describes a newer form, and a failed one can be tried again.
  {
    const page = await open();
    const { text, when, summary, button } = parts(page);
    let release, asked = 0, failing = false;
    const held = new Promise(resolve => { release = resolve; });
    await page.route("**/v1/hearth/preview-schedule", async route => {
      asked++;
      if (failing) return route.fulfill({ status: 500, json: { error: "No runs today" } });
      if (route.request().postDataJSON().cadence !== "daily") return route.continue();
      const response = await route.fetch();
      await held;
      await route.fulfill({ response });
    });
    await page.goto(origin + "/jobs/new?cadence=daily");
    await text.fill("Slow preview");
    await expect.poll(() => asked).toBe(1);
    await when("Weekly").check();
    await expect(summary.getByRole("status").first()).toContainText(/^First run: Mon/);
    release();
    await page.waitForTimeout(400);
    for (const run of await summary.getByRole("listitem").allInnerTexts()) assert.match(run, /^Mon /, "a late preview replaced the newer one");
    failing = true;
    await when("Weekdays").check();
    await expect(summary.getByRole("status").first()).toHaveText("No runs today");
    failing = false;
    await button("Try the runs again").click();
    await expect(summary.getByRole("status").first()).toContainText(/^First run: /);
    await page.context().close();
  }

  // From a browser in Chicago: its zone, another zone, and a one-off date in that zone.
  {
    const page = await open({ timezoneId: "America/Chicago" });
    const { text, when, summary, button } = parts(page);
    await page.context().addCookies([{ name: "hob_sample_account", value: "reviewer", url: origin }]);
    const chicagoDay = days => new Intl.DateTimeFormat("en-CA", { timeZone: "America/Chicago", year: "numeric", month: "2-digit", day: "2-digit" }).format(Date.now() + days * 86_400_000);
    await page.goto(origin + "/jobs/new?cadence=once");
    const zone = page.getByRole("combobox", { name: "Time zone", exact: true }), date = page.getByLabel("Date", { exact: true });
    await expect(zone).toHaveValue("America/Chicago");
    assert.equal(await zone.locator('option[value=""]').count(), 0, "the zone picker offers no zone");
    assert.equal(await date.inputValue(), chicagoDay(1));
    assert.equal(await date.getAttribute("max"), chicagoDay(365));
    await text.fill("Send the morning digest for Tokyo.");
    await when("Daily").check();
    await zone.selectOption("Asia/Tokyo");
    await expect(summary).toContainText("Asia/Tokyo time");
    await button("Start the schedule").click();
    await page.waitForURL(origin + "/schedules");
    await page.getByText("Every day at 06:30 · Asia/Tokyo", { exact: true }).waitFor();
    await page.context().close();
  }

  // Old addresses fill the form, and Back keeps later edits.
  {
    const page = await open();
    const { text, when, who } = parts(page);
    await page.goto(origin + "/schedules/new?example=Weekly+GitHub+summary");
    await page.waitForURL(url => url.pathname === "/jobs/new");
    await expect(text).toHaveValue(/^Summarise this week's pull requests/);
    await expect(when("Weekly")).toBeChecked();
    await page.goto(origin + "/schedules/new?outcome=Count+the+stock&bot=fern");
    await page.waitForURL(url => url.pathname === "/jobs/new" && url.searchParams.get("cadence") === "daily");
    await expect(text).toHaveValue("Count the stock");
    await expect(who("Fern")).toBeChecked();
    await expect(when("Daily")).toBeChecked();
    await text.fill("Count the stock twice");
    await page.getByRole("link", { name: "Watch for a change", exact: true }).click();
    await page.waitForURL(url => url.pathname === "/schedules/monitor");
    await page.goBack();
    await expect(text).toHaveValue("Count the stock twice");
    // A finished job can be saved as a routine, as the job page links it.
    let done;
    await expect.poll(async () => (done = (await snapshot()).jobs.find(job => job.state === "delivered")), { timeout: 30_000 }).toBeTruthy();
    await page.goto(origin + `/schedules/new?from=${encodeURIComponent(done.id)}`);
    await page.getByRole("main").getByRole("link", { name: done.title, exact: true }).waitFor();
    await expect(text).toHaveValue(done.outcome);
    await expect(when("Daily")).toBeChecked();
    await page.context().close();
  }

  // Chat's /job and the Board's button both open the page; chat text never reaches the address.
  {
    const page = await open();
    const { text, who } = parts(page);
    await page.goto(origin + "/board");
    await page.getByRole("main").getByRole("button", { name: "New job", exact: true }).click();
    await page.waitForURL(origin + "/jobs/new");
    await expect(text).toBeFocused();
    const composer = page.getByPlaceholder("Message Bracken…");
    await composer.fill("/job private words about pay");
    await composer.press("Enter");
    await expect(text).toHaveValue("private words about pay");
    await expect(who("Anyone")).toBeChecked();
    assert.equal(page.url(), origin + "/jobs/new");
    await page.context().close();
  }

  // Sending is said once, beside the button that shows it.
  {
    const page = await open();
    const { text, button } = parts(page);
    await page.goto(origin + "/jobs/new");
    await text.fill("Say when this is sent");
    let send;
    const held = new Promise(resolve => { send = resolve; });
    await page.route("**/v1/hearth/jobs", async route => { await held; await route.continue(); });
    const regions = await page.getByRole("status").count();
    await button("Start now").click();
    const said = page.getByRole("status").filter({ hasText: "Starting the job…" });
    await expect(said).toHaveCount(1);
    assert.equal(await page.getByRole("status").count(), regions, "the message came with its own region, which may not be read out");
    send();
    await page.waitForURL(/\/(jobs|threads)\/(?!new)/);
    await page.context().close();
  }
});
