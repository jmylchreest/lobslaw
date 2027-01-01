// Schedules: the examples, days, dates and times, watches and pausing.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertNoBreadcrumb, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // With no schedules, three examples come first and the heartbeat explanation is one click away.
  {
    const firstContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const firstPage = await firstContext.newPage();
    await firstPage.goto(origin + "/schedules");
    const examples = firstPage.getByRole("region", { name: "Start with an example", exact: true });
    await expect(examples.getByRole("listitem")).toHaveCount(3);
    assert.equal(await firstPage.getByRole("switch").count(), 0, "an empty workshop shows a schedule or a watch");
    await firstPage.getByText("No sources to check yet").waitFor();
    await assertHobAccessibility(firstPage);
    // An example brings its cadence with it, so the weekly one saves as weekly.
    await examples.getByRole("link", { name: "Use Weekly GitHub summary", exact: true }).click();
    await firstPage.waitForURL(url => url.pathname === "/jobs/new");
    const words = firstPage.getByLabel("What needs doing?", { exact: true }), title = firstPage.getByLabel("Job title (optional)", { exact: true });
    await expect(title).toHaveValue("Weekly GitHub summary");
    await expect(words).toHaveValue(/^Summarise this week's pull requests/);
    await expect(firstPage.getByRole("radio", { name: "Weekly", exact: true })).toBeChecked();
    let savedSchedule;
    await firstPage.route("**/v1/hearth/schedules", route => {
      if (route.request().method() !== "POST") return route.continue();
      savedSchedule = route.request().postDataJSON();
      return route.fulfill({ status: 409, json: { error: "not saved in this test" } });
    });
    await firstPage.getByRole("button", { name: "Start the schedule", exact: true }).click();
    await expect.poll(() => savedSchedule?.cadence).toBe("weekly");
    assert.equal(savedSchedule.title, "Weekly GitHub summary");
    // A suggestion changes only the words; the chosen days stay.
    await firstPage.getByRole("radio", { name: "Custom", exact: true }).check();
    await firstPage.getByRole("button", { name: "Tuesday", exact: true }).click();
    await words.fill("");
    await firstPage.getByRole("button", { name: "Support queue digest", exact: true }).click();
    await expect(title).toHaveValue("Support queue digest");
    await expect(firstPage.getByRole("radio", { name: "Custom", exact: true })).toBeChecked();
    await expect(firstPage.getByRole("button", { name: "Tuesday", exact: true })).toHaveAttribute("aria-pressed", "true");
    await firstContext.close();
  }
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  await page.goto(origin+"/schedules");
  await link("Watch something").waitFor();
  await assertNoBreadcrumb(page, "Schedules");
  await link("Watch something").click();
  await button("Fill sample connection").click();
  await button("Try it now").click();
  await page.getByText(/^Tried just now\. It says “healthy”/).waitFor();
  await page.getByText("Needs a password or a fix?", { exact: true }).click();
  await page.getByLabel("Apply a specific fix on a match").check();
  await page.getByLabel("On a match, run this exact action once and check the result.").check();
  await button("Start watching").click();
  const watched = page.getByRole("listitem").filter({ has: page.getByRole("switch", { name: "Provisioning watch", exact: true }) });
  await watched.getByText(/Checked: healthy/).first().waitFor();
  await watched.getByRole("button", { expanded: false }).click();
  await button("Simulate a failure").click();
  await page.getByText("Sample source now reports failure.").waitFor();
  await button("Check now").click();
  await watched.getByText(/Fix verified\. Observed: healthy/).first().waitFor();
  await link("New schedule").click();
  // New schedule is New job, set to repeat.
  await expect(page.getByRole("radio", { name: "Daily", exact: true })).toBeChecked();
  await page.getByText("Sample jobs",{exact:true}).click();
  await button("Use sample brief").click();
  await page.getByRole("radio", { name: "Every 30 seconds · test" }).check();
  await button("Start the schedule").click();
  await page.getByRole("button", { name: /Every 30 seconds/, expanded: false }).click();
  await button("Run now").click();
  await link("Last job").click();
  await page.getByRole("main").getByRole("link", { name: /^Read / }).waitFor();

  // Days, dates and times from a browser in Chicago.
  {
    const scheduler = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "America/Chicago" });
    // The sample reviewer has saved no zone, so the browser's is used.
    await scheduler.context().addCookies([{ name: "hob_sample_account", value: "reviewer", url: origin }]);
    const field = name => scheduler.getByLabel(name, { exact: true });
    const when = name => scheduler.getByRole("radio", { name, exact: true });
    const day = name => scheduler.getByRole("button", { name, exact: true });
    const summary = scheduler.getByRole("complementary", { name: "Summary", exact: true });
    const runs = summary.getByRole("listitem");
    const create = scheduler.getByRole("button", { name: "Start the schedule", exact: true });
    const saved = (name, words) => scheduler.getByRole("listitem").filter({ hasText: name }).getByText(words, { exact: true }).waitFor();
    const open = async () => {
      await scheduler.goto(origin + "/jobs/new?cadence=daily");
      await scheduler.getByRole("heading", { name: "New job", level: 1, exact: true }).waitFor();
    };
    await open();
    for (const cadence of ["Daily", "Once", "Custom"]) {
      await when(cadence).check();
      if (cadence === "Custom") await day("Wednesday").click();
      await assertHobAccessibility(scheduler);
    }
    // The Summary waits for a day, then lists the next four runs.
    await open();
    await field("What needs doing?").fill("Summarise the support queue for the team.");
    await scheduler.getByText("Name, files and links", { exact: true }).click();
    await field("Job title (optional)").fill("Custom day digest");
    await when("Hazel").check();
    await when("Custom").check();
    await summary.getByText("Choose at least one day.", { exact: true }).waitFor();
    for (const name of ["Monday", "Thursday"]) await day(name).click();
    assert.deepEqual(await Promise.all(["Monday", "Tuesday", "Thursday"].map(name => day(name).getAttribute("aria-pressed"))), ["true", "false", "true"]);
    await field("At").fill("07:15");
    await expect(summary).toContainText("on Mondays and Thursdays at 07:15 America/Chicago time");
    await summary.getByRole("status").filter({ hasText: /^First run: (Mon|Thu) .* at 07:15, America\/Chicago time\.$/ }).waitFor();
    await expect(runs).toHaveCount(4);
    for (const run of await runs.allInnerTexts()) assert.match(run, /^(Mon|Thu) /);
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await saved("Custom day digest", "On Mondays and Thursdays at 07:15");
    // The Summary and the list both name the chosen day.
    await open();
    await field("What needs doing?").fill("Check the orchard notebook once.");
    await when("Once").check();
    const chosen = new Date(Date.now() + 40 * 86_400_000).toISOString().slice(0, 10), noon = new Date(chosen + "T12:00:00Z");
    const named = options => noon.toLocaleDateString("en-GB", { timeZone: "UTC", ...options });
    const inFull = `${named({ weekday: "long" })} ${named({ day: "numeric" })} ${named({ month: "long" })} ${named({ year: "numeric" })}`;
    await field("Date").fill(chosen);
    await field("At").fill("09:00");
    await expect(summary).toContainText(`once, on ${inFull}, at 09:00 America/Chicago time`);
    await expect(runs).toHaveText([named({ weekday: "short", day: "numeric", month: "short" })]);
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await saved("Check the orchard notebook once.", `Once, on ${inFull}, at 09:00`);
    await scheduler.close();
  }

  await page.setViewportSize({ width: 390, height: 844 });
  // Phones have no channel list heartbeat, so a pause is said above the page instead.
  await page.goto(origin + "/schedules");
  await button("Pause all watches").click();
  await button("Start watching again").waitFor();
  assert.equal(await page.locator(".hb-paused-note").count(), 0, "Schedules repeated its own pause notice");
  // The router treats these as Schedules too, so they mustn't repeat the notice either.
  for (const path of ["/schedules/", "/Schedules"]) {
    await page.goto(origin + path);
    await button("Start watching again").waitFor();
    assert.equal(await page.locator(".hb-paused-note").count(), 0, `${path} repeated the Schedules pause notice`);
  }
  await page.goto(origin + "/schedules/monitor");
  await page.locator(".hb-paused-note").waitFor({ state: "visible" });
  await page.goto(origin);
  await page.locator(".hb-paused-note").filter({ hasText: "Automatic source checks paused." }).waitFor({ state: "visible" });
  await page.goto(origin + "/schedules");
  await button("Start watching again").click();
  await button("Pause all watches").waitFor();
});
