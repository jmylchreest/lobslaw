// Schedules: the examples, the builder, monitors and pausing.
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
    await firstPage.waitForURL(url => url.pathname === "/schedules/new");
    await expect(firstPage.locator("#hb-title")).toHaveValue("Weekly GitHub summary");
    await expect(firstPage.locator("#hb-outcome")).toHaveValue(/^Summarise this week's pull requests/);
    await expect(firstPage.getByRole("radio", { name: "Weekly", exact: true })).toBeChecked();
    let savedSchedule;
    await firstPage.route("**/v1/hearth/schedules", route => {
      if (route.request().method() !== "POST") return route.continue();
      savedSchedule = route.request().postDataJSON();
      return route.fulfill({ status: 409, json: { error: "not saved in this test" } });
    });
    await firstPage.getByRole("button", { name: "Create schedule", exact: true }).click();
    await expect.poll(() => savedSchedule?.cadence).toBe("weekly");
    assert.equal(savedSchedule.title, "Weekly GitHub summary");
    // A chip under the job field changes only the text, so a chosen cadence and its days stay.
    await firstPage.getByRole("radio", { name: "Custom", exact: true }).check();
    await firstPage.getByRole("button", { name: "Tuesday", exact: true }).click();
    await firstPage.getByRole("button", { name: "Support queue digest", exact: true }).click();
    await expect(firstPage.locator("#hb-title")).toHaveValue("Support queue digest");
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
  await button("Test read-only check").click();
  await page.getByText("Read-only check succeeded: healthy").waitFor();
  await page.getByLabel("Apply a specific fix on a match").check();
  await page.getByLabel("On a match, run this exact action once and check the result.").check();
  await button("Save standing brief").click();
  const watched = page.getByRole("listitem").filter({ has: page.getByRole("switch", { name: "Provisioning watch", exact: true }) });
  await watched.getByText(/Checked: healthy/).first().waitFor();
  await watched.getByRole("button", { expanded: false }).click();
  await button("Simulate a failure").click();
  await page.getByText("Sample source now reports failure.").waitFor();
  await button("Check now").click();
  await watched.getByText(/Fix verified\. Observed: healthy/).first().waitFor();
  await link("New schedule").click();
  assert.equal(await page.getByRole("navigation", { name: "Breadcrumb", exact: true }).getByRole("link", { name: "Schedules", exact: true }).getAttribute("href"), "/schedules");
  await page.getByText("Sample jobs",{exact:true}).click();
  await button("Use sample brief").click();
  await page.getByRole("radio", { name: "Every 30 seconds · test" }).check();
  await button("Create schedule").click();
  await page.getByRole("button", { name: /Every 30 seconds/, expanded: false }).click();
  await button("Run now").click();
  await link("Last job").click();
  await page.getByRole("main").getByRole("link", { name: /^Read / }).waitFor();

  // The schedule builder, from a browser in Chicago: its zone, Once and Custom cadences, and the live Summary.
  {
    const scheduler = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "America/Chicago" });
    // The sample reviewer has saved no zone, so the builder offers the browser's.
    await scheduler.context().addCookies([{ name: "hob_sample_account", value: "reviewer", url: origin }]);
    const chicagoDay = days => new Intl.DateTimeFormat("en-CA", { timeZone: "America/Chicago", year: "numeric", month: "2-digit", day: "2-digit" }).format(Date.now() + days * 86_400_000);
    const openBuilder = async () => {
      await scheduler.goto(origin + "/schedules/new");
      await scheduler.getByRole("heading", { name: "What should be ready when you return?", exact: true }).waitFor();
    };
    const summary = scheduler.getByRole("complementary", { name: "Summary", exact: true });
    const sentence = summary.locator(".hb-sb-sentence");
    const runs = summary.getByRole("listitem");
    const previewRun = scheduler.getByRole("button", { name: "Preview first run", exact: true }), create = scheduler.getByRole("button", { name: "Create schedule", exact: true });
    // The zone is always a real one: the browser's by default, and the picker offers no empty choice.
    await openBuilder();
    await scheduler.locator(".hb-sb-zone").getByText("America/Chicago", { exact: true }).waitFor();
    await scheduler.getByRole("button", { name: "Change time zone", exact: true }).click();
    const zone = scheduler.getByLabel("Time zone", { exact: true });
    assert.equal(await zone.inputValue(), "America/Chicago");
    assert.equal(await zone.locator('option[value=""]').count(), 0, "the zone picker offers no zone");
    for (const cadence of ["Daily", "Once", "Custom"]) {
      await scheduler.getByRole("radio", { name: cadence, exact: true }).check();
      if (cadence === "Custom") await scheduler.getByRole("button", { name: "Wednesday", exact: true }).click();
      await assertHobAccessibility(scheduler);
    }
    // A schedule in another zone than the workspace's says so in the list.
    await scheduler.getByRole("radio", { name: "Daily", exact: true }).check();
    await scheduler.getByLabel("The job", { exact: true }).fill("Send the morning digest for Tokyo.");
    await zone.selectOption("Asia/Tokyo");
    await expect(sentence).toContainText("Asia/Tokyo time");
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await scheduler.getByRole("listitem").filter({ hasText: "Send the morning digest for Tokyo." }).getByText("Every day at 06:30 · Asia/Tokyo", { exact: true }).waitFor();
    // Custom days: the Summary waits for a day, then lists the next four runs on the chosen days.
    await openBuilder();
    await scheduler.getByLabel("The job", { exact: true }).fill("Summarise the support queue for the team.");
    await scheduler.getByText("Job title (optional)", { exact: true }).click();
    await scheduler.getByLabel("Title", { exact: true }).fill("Custom day digest");
    await scheduler.getByRole("radio", { name: /^Fern/ }).check();
    await scheduler.getByRole("radio", { name: "Custom", exact: true }).check();
    await summary.getByText("Choose at least one day.", { exact: true }).waitFor();
    for (const action of [previewRun, create]) {
      assert.ok(await action.isDisabled(), "a custom schedule with no days could be previewed or created");
      await expect(action).toHaveAccessibleDescription("Choose at least one day.");
    }
    for (const day of ["Monday", "Thursday"]) await scheduler.getByRole("button", { name: day, exact: true }).click();
    assert.deepEqual(await Promise.all(["Monday", "Tuesday", "Thursday"].map(day => scheduler.getByRole("button", { name: day, exact: true }).getAttribute("aria-pressed"))), ["true", "false", "true"]);
    await scheduler.getByLabel("Time", { exact: true }).fill("07:15");
    await expect(sentence).toContainText("on Mondays and Thursdays at 07:15 America/Chicago time");
    await expect(runs).toHaveCount(4);
    for (const run of await runs.allInnerTexts()) assert.match(run, /^(Mon|Thu) /);
    await previewRun.click();
    await summary.getByRole("status").filter({ hasText: /^First run: (Mon|Thu) .* at 07:15, America\/Chicago time\.$/ }).waitFor();
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await scheduler.getByRole("listitem").filter({ hasText: "Custom day digest" }).getByText("On Mondays and Thursdays at 07:15", { exact: true }).waitFor();
    // Once: the date starts tomorrow in the schedule's zone, and the Summary shows the single run.
    await openBuilder();
    await scheduler.getByLabel("The job", { exact: true }).fill("Check the orchard notebook once.");
    await scheduler.getByRole("radio", { name: "Once", exact: true }).check();
    const onceDate = scheduler.getByLabel("Date", { exact: true });
    assert.equal(await onceDate.inputValue(), chicagoDay(1));
    assert.equal(await onceDate.getAttribute("max"), chicagoDay(365));
    const once = chicagoDay(40), [year, month, day] = once.split("-").map(Number), onceDay = new Date(Date.UTC(year, month - 1, day, 12));
    const named = options => onceDay.toLocaleDateString("en-GB", { timeZone: "UTC", ...options });
    await onceDate.fill(once);
    await scheduler.getByLabel("Time", { exact: true }).fill("09:00");
    await expect(sentence).toContainText(`once, on ${named({ weekday: "long" })} ${day} ${named({ month: "long" })} ${year}, at 09:00 America/Chicago time`);
    const onceLabel = named({ weekday: "short", day: "numeric", month: "short" });
    await expect(runs).toHaveText([onceLabel]);
    await create.click();
    await scheduler.waitForURL(origin + "/schedules");
    await scheduler.getByRole("listitem").filter({ hasText: "Check the orchard notebook once." }).getByText(`Once, on ${named({ weekday: "long" })} ${day} ${named({ month: "long" })} ${year}, at 09:00`, { exact: true }).waitFor();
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
  await page.goto(origin + "/schedules/new");
  await page.locator(".hb-paused-note").waitFor({ state: "visible" });
  await page.goto(origin);
  await page.locator(".hb-paused-note").filter({ hasText: "Automatic source checks paused." }).waitFor({ state: "visible" });
  await page.goto(origin + "/schedules");
  await button("Start watching again").click();
  await button("Pause all watches").waitFor();
});
