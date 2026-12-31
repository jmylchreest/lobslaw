// Jobs: every group, filters, keyboard, old addresses, phone and themes.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const open = async (path = "/jobs", { width = 1440, height = 900, theme = "light", inject, ...options } = {}) => {
    const context = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    await context.addInitScript(value => { try { localStorage.setItem("hob-theme", value); } catch { /* a blank frame */ } }, theme);
    const page = await context.newPage();
    if (inject) await page.route(url => url.pathname === "/v1/hearth", async route => {
      if (route.request().method() !== "GET") return route.continue();
      const response = await route.fetch(), data = await response.json();
      await route.fulfill({ response, json: inject(data) });
    });
    await page.goto(origin + path);
    await page.locator("h1").first().waitFor();
    return page;
  };
  const at = page => { const url = new URL(page.url()); return url.pathname + url.search; };
  const section = (page, name) => page.getByRole("region", { name: new RegExp(`^${name}(, \\d+)?$`) });
  const hrefs = (page, name) => section(page, name).getByRole("link").evaluateAll(links => links.map(link => link.getAttribute("href")).filter(href => href.startsWith("/threads/")));
  const HEADING = { waiting: "Waiting for you", uncertain: "Waiting for you", queued: "Running", admitted: "Running", working: "Running", delivered: "Finished", failed: "Finished", cancelled: "Finished", denied: "Finished" };
  const give = (request, title, extra = {}) => post("/v1/hearth/jobs", { request, title, outcome: "Check it [sample approval]", bot: "fern", team: "hollow", context: "", formats: [], ...extra });

  const stopped = await give("stop-me", "Old broken link check");
  await post(`/v1/hearth/jobs/${stopped.id}`, { action: "cancel" });
  const denied = await give("deny-me", "Renewal reminders", { bot: "pip" });
  const state = async id => (await snapshot()).jobs.find(job => job.id === id).state;
  await expect.poll(() => state(denied.id), { timeout: 30_000 }).toBe("waiting");
  await post(`/v1/hearth/jobs/${denied.id}`, { action: "deny" });
  await expect.poll(() => state(stopped.id), { timeout: 30_000 }).toBe("cancelled");
  await post("/v1/hearth/schedules", { title: "Morning brief", outcome: "Sum up", context: "", bot: "bracken", team: "hollow", formats: [], cadence: "daily", time: "06:30", timezone: "UTC" });

  // Every job the workshop holds is under the heading the Board gave it.
  const desk = await open();
  await desk.getByRole("heading", { level: 1, name: "Jobs", exact: true }).waitFor();
  const jobs = (await snapshot()).jobs;
  assert.ok(jobs.length >= 4, "too few sample jobs");
  for (const job of jobs) {
    const name = HEADING[job.state];
    await expect(section(desk, name).locator(`a[href="/threads/${job.id}"]`), `${job.id} (${job.state}) is not under ${name}`).toBeVisible();
  }
  for (const name of ["Waiting for you", "Running", "Finished"]) {
    const count = (await hrefs(desk, name)).length;
    await expect(section(desk, name)).toHaveAccessibleName(`${name}, ${count}`);
    assert.equal(count, jobs.filter(job => HEADING[job.state] === name).length, `${name} lists something extra`);
  }
  const row = id => desk.locator(`a[href="/threads/${id}"]`).filter({ has: desk.locator("strong") }).and(desk.getByRole("main").getByRole("link"));
  await expect(row("pricing-scan")).toContainText("HOB-");
  await expect(row("pricing-scan")).toContainText("Fern wants to open Sample notebook");
  await expect(row("pricing-scan")).toHaveAccessibleName("Competitor pricing scan");
  await expect(row("support-report")).toContainText(/Done · Report, /);
  await expect(row(stopped.id)).toContainText("Stopped");
  await expect(row(denied.id)).toContainText("Denied");
  await expect(section(desk, "Coming up").getByRole("link", { name: "Morning brief" })).toHaveAttribute("href", "/schedules");
  await expect(section(desk, "Coming up")).toContainText("Every day");

  const tabs = desk.getByRole("navigation", { name: "Sections" });
  assert.deepEqual(await tabs.getByRole("link").evaluateAll(links => links.map(link => link.getAttribute("href"))), ["/", "/jobs", "/schedules", "/artifacts", "/hobs"]);
  await expect(tabs.getByRole("link", { name: "Jobs", exact: true })).toHaveAttribute("aria-current", "page");
  await assertHobAccessibility(desk);

  // Chat sits beside the page, and ⌘J has that one meaning.
  const panel = desk.locator(".hb-chat-panel");
  await panel.waitFor();
  assert.equal(await desk.locator(".hb-dock-toggle").count(), 0);
  await desk.keyboard.press("Control+j");
  await expect(panel).toHaveCount(0);
  await desk.keyboard.press("Control+j");
  await panel.waitFor();

  // Tab goes from New job through every row in reading order; Enter opens it, and Back keeps the filters.
  const rows = await desk.getByRole("main").locator(".hb-job-row a").evaluateAll(links => links.map(link => link.getAttribute("href")));
  const add = desk.getByRole("main").getByRole("button", { name: "New job", exact: true });
  await add.focus();
  for (const href of rows) {
    await desk.keyboard.press("Tab");
    assert.equal(await desk.evaluate(() => document.activeElement.getAttribute("href")), href, "Tab skipped a row");
  }
  await add.focus();
  await desk.keyboard.press("Enter");
  await desk.waitForURL(origin + "/jobs/new");
  await expect(desk.getByRole("textbox", { name: "What needs doing?", exact: true })).toBeFocused();
  await desk.goBack();
  await add.waitFor();

  const hob = desk.getByRole("combobox", { name: "Hob", exact: true });
  await hob.selectOption("pip");
  await expect.poll(() => at(desk)).toBe("/jobs?hob=pip");
  await expect(row("pricing-scan")).toHaveCount(0);
  await expect(section(desk, "Waiting for you")).toContainText("Nothing from Pip is waiting on you.");
  await expect(section(desk, "Coming up")).toContainText("Nothing is scheduled for Pip.");
  await desk.getByRole("combobox", { name: "Time", exact: true }).selectOption("all");
  await expect.poll(() => at(desk)).toBe("/jobs?hob=pip&time=all");
  await row("support-report").focus();
  await desk.keyboard.press("Enter");
  await desk.waitForURL(`${origin}/threads/support-report`);
  await desk.goBack();
  await expect(hob).toHaveValue("pip");
  await hob.selectOption("");
  await expect(row("pricing-scan")).toBeVisible();
  // A hob from another workshop, or nonsense, filters nothing.
  const other = await open("/jobs?hob=nobody&time=never&show=done");
  await expect(other.getByRole("combobox", { name: "Hob", exact: true })).toHaveValue("");
  await expect(other.getByRole("combobox", { name: "Time", exact: true })).toHaveValue("week");
  await other.locator('a[href="/threads/pricing-scan"]').first().waitFor();
  await other.context().close();

  // Old addresses still work.
  for (const [from, to] of [["/board", "/jobs"], ["/threads", "/jobs?time=all"], ["/board?job=pricing-scan", "/threads/pricing-scan"], ["/threads/pricing-scan", "/threads/pricing-scan"], ["/jobs/pricing-scan", "/jobs/pricing-scan"]]) {
    const page = await open(from);
    await expect.poll(() => at(page), { message: from }).toBe(to);
    await expect(page.getByRole("main")).toContainText(to === "/jobs" ? "Waiting for you" : "Competitor pricing scan");
    await page.context().close();
  }
  await desk.keyboard.press("Control+k");
  const search = desk.getByRole("dialog");
  await search.getByRole("option", { name: "Jobs", exact: true }).waitFor();
  assert.equal(await search.getByRole("option", { name: /^(Board|All jobs)$/ }).count(), 0);
  await desk.keyboard.press("Escape");

  // States the sample cannot hold still: running, failed, long words, many and none.
  const made = (id, state, extra = {}) => ({ id, title: `Job ${id}`, outcome: "", context: "", bot: "pip", team: "hollow", formats: [], created: new Date(Date.now() - 600_000).toISOString(), state, ...extra });
  const busy = await open("/jobs", { inject: data => ({ ...data,
    jobs: [...data.jobs, made("run", "working", { number: 90 }), made("wait", "queued"), made("bad", "failed", { ended: new Date().toISOString(), error: "The site did not answer" }),
      made("long", "working", { title: "Antidisestablishmentarianism".repeat(5) })],
    progress: [{ job: "run", bot: "pip", team: "hollow", step: "Grouping tickets by theme", percent: 62, updated: new Date().toISOString() }] }) });
  await expect(section(busy, "Running").getByRole("link", { name: "Job run" })).toContainText(/HOB-90 · Grouping tickets by theme · (now|\d+s ago)62%/);
  await expect(section(busy, "Running").getByRole("link", { name: "Job wait" })).toContainText("Queued");
  await expect(section(busy, "Finished").getByRole("link", { name: "Job bad" })).toContainText("The site did not answer");
  await expect(section(busy, "Finished").getByRole("link", { name: "Job bad" })).toContainText("Failed");
  await assertHobAccessibility(busy);
  for (const width of [320, 390, 768, 1024, 1180, 1440, 1920]) {
    await busy.setViewportSize({ width, height: 900 });
    await expect.poll(() => busy.evaluate(() => [document.documentElement.scrollWidth - document.documentElement.clientWidth,
      Math.max(...[...document.querySelectorAll("main, main *")].map(el => el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).overflowX !== "visible" && !el.matches(".hb-pills, .sr-only") ? 1 : 0))]), { message: `sideways scroll at ${width}px` }).toEqual([0, 0]);
    assert.equal(await busy.locator("h1").count(), 1);
  }
  await busy.context().close();
  const bare = await open("/jobs", { inject: data => ({ ...data, jobs: [], schedules: [] }) });
  for (const [name, words] of [["Waiting for you", "Nothing is waiting on you."], ["Running", "No jobs running. Start one with New job."], ["Finished", "Finished jobs land here."], ["Coming up", "Nothing is scheduled."]]) {
    await expect(section(bare, name)).toContainText(words);
  }
  await bare.context().close();

  // Phones: one group at a time, everything reachable by touch.
  const phone = await open("/jobs", { width: 390, height: 844, hasTouch: true, isMobile: true });
  const show = phone.getByRole("group", { name: "Show" });
  await expect(show.getByRole("button")).toHaveText(["All", "Waiting 1", "Running", "Finished"]);
  const main = phone.getByRole("main");
  for (const [name, target] of [["New job", main.getByRole("button", { name: "New job" })], ["Time", main.getByRole("combobox", { name: "Time" })], ["Hob", main.getByRole("combobox", { name: "Hob" })],
    ["Waiting", show.getByRole("button", { name: "Waiting 1" })], ["a row", main.locator(".hb-job-row a").first()], ["All schedules", main.getByRole("link", { name: "All schedules" })]]) await assertTapArea(name, target);
  await show.getByRole("button", { name: "Finished" }).tap();
  await expect.poll(() => at(phone)).toBe("/jobs?show=done");
  await expect(main.getByRole("region")).toHaveCount(1);
  await expect(section(phone, "Finished")).toBeVisible();
  await show.getByRole("button", { name: "Waiting 1" }).tap();
  await expect(main.getByRole("region")).toHaveCount(1);
  await expect(section(phone, "Waiting for you")).toBeVisible();
  await show.getByRole("button", { name: "Running" }).tap();
  await expect(section(phone, "Running")).toContainText("No jobs running.");
  await show.getByRole("button", { name: "All", exact: true }).tap();
  await expect(main.getByRole("region")).toHaveCount(4);
  const bar = phone.getByRole("navigation", { name: "Sections" });
  await expect(bar.getByRole("link", { name: "Jobs", exact: true })).toHaveAttribute("aria-current", "page");
  await bar.getByRole("button", { name: "More" }).tap();
  await phone.getByRole("link", { name: "Team", exact: true }).waitFor();
  assert.equal(await phone.getByRole("link", { name: "All jobs" }).count(), 0);
  await phone.keyboard.press("Escape");
  await assertHobAccessibility(phone);

  // Both themes at three widths, with pictures when asked.
  for (const [width, height] of [[1440, 900], [1024, 768], [390, 844]]) for (const theme of ["light", "dark"]) {
    const page = await open("/jobs", { width, height, theme, ...(width < 660 && { hasTouch: true, isMobile: true }) });
    await page.locator(".hb-job-row").first().waitFor();
    await assertHobAccessibility(page);
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/jobs-${width}-${theme}.png` });
    await page.context().close();
  }
});
