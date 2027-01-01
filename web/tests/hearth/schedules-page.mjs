import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, assertNoBreadcrumb, assertTapArea, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const hob = { hazel: { bot: "hazel", team: "hollow" }, quill: { bot: "quill", team: "hollow" } };
  const job = (title, who) => ({ title, outcome: title, ...hob[who], context: "", formats: [] });
  const open = async (width, height, colorScheme = "light") => {
    const phone = width <= 660;
    const context = await browser.newContext({ viewport: { width, height }, colorScheme, timezoneId: "UTC", serviceWorkers: "block", hasTouch: phone, isMobile: phone });
    const page = await context.newPage();
    await page.goto(origin + "/schedules");
    await page.getByRole("heading", { level: 1, name: phone ? "Schedules" : "The week ahead", exact: true }).waitFor();
    return page;
  };
  const stored = async title => (await snapshot()).schedules.find(s => s.title === title);
  const monitorNamed = async name => (await snapshot()).monitors.find(m => m.name === name);
  const fits = async page => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, "the page scrolls sideways");

  // Empty: examples, and nothing claimed that isn't known.
  let page = await open(1440, 950);
  await page.getByRole("heading", { name: "Start with an example" }).waitFor();
  await page.getByRole("link", { name: "Use Morning brief" }).waitFor();
  await page.getByText("No upcoming runs", { exact: true }).waitFor();
  await page.getByText("Nothing being watched yet.").waitFor();
  await assertNoBreadcrumb(page, "Schedules");
  await assertHobAccessibility(page);
  await page.context().close();

  await post("/v1/hearth/schedules", { ...job("Morning brief", "quill"), cadence: "daily", time: "06:30", timezone: "UTC" });
  await post("/v1/hearth/schedules", { ...job("Tokyo digest", "hazel"), cadence: "daily", time: "08:00", timezone: "Asia/Tokyo" });
  for (const name of ["Alpha watch", "Status page"]) {
    await post("/v1/hearth/monitors", { name, ...hob.hazel, url: "sample://status", field: "status", match: "failure", interval: 15, header: "", key: "", identifier: "", fixUrl: "", fixBody: "", investigation: "" });
  }

  page = await open(1440, 950);
  // Placed early, so a later press can't slip past it.
  let hold = false, refuseHeld;
  await page.route("**/v1/hearth/schedules/**", async route => {
    if (!hold) return route.fallback();
    await new Promise(done => { refuseHeld = done; });
    await route.fulfill({ status: 409, json: { error: "Too late" } });
  });
  const week = page.getByRole("group", { name: "The next seven days" });
  const chips = week.getByRole("listitem").filter({ hasText: "Morning brief" });
  await chips.first().waitFor();
  assert.ok(await chips.count() >= 6, "a daily schedule should fill the week");
  // 08:00 in Tokyo is 23:00 the evening before here.
  await week.getByRole("listitem").filter({ hasText: "23:00" }).filter({ hasText: "Tokyo digest" }).first().waitFor();
  await page.getByText("Every day at 08:00 · Asia/Tokyo").waitFor();
  await page.getByRole("link", { name: "New schedule" }).waitFor();
  await page.getByRole("link", { name: "Watch something" }).waitFor();
  await page.getByRole("link", { name: "Change quiet hours" }).waitFor();

  // Run now keeps focus, queues one job and shows up in history.
  const row = title => page.getByRole("listitem").filter({ has: page.getByRole("switch", { name: title, exact: true }) });
  const opener = row("Morning brief").getByRole("button", { expanded: false });
  await opener.focus();
  await page.keyboard.press("Enter");
  const runNow = row("Morning brief").getByRole("button", { name: "Run now" });
  await runNow.focus();
  await page.keyboard.press("Enter");
  await page.getByRole("status").filter({ hasText: "Run queued" }).waitFor();
  await expect(runNow).toBeFocused();
  await expect.poll(async () => !!(await stored("Morning brief")).last).toBe(true);
  await row("Morning brief").getByRole("link", { name: "Last job" }).waitFor();

  // Pause by keyboard, then resume: focus stays and the week follows.
  const toggle = page.getByRole("switch", { name: "Morning brief", exact: true });
  await toggle.focus();
  await page.keyboard.press("Space");
  await expect(toggle).toHaveAttribute("aria-checked", "false");
  await expect(toggle).toBeFocused();
  await chips.first().getByText("Paused").waitFor();
  await expect.poll(async () => (await stored("Morning brief")).paused).toBe(true);
  await expect(toggle).not.toHaveAttribute("aria-disabled", "true");
  await page.keyboard.press("Space");
  await expect(toggle).toHaveAttribute("aria-checked", "true");
  await expect(toggle).toBeFocused();
  await expect(chips.getByText("Paused")).toHaveCount(0);
  await expect(toggle).not.toHaveAttribute("aria-disabled", "true");

  // A pause shows while the server answers, and reverts if refused.
  hold = true;
  await page.keyboard.press("Space");
  await expect(toggle).toHaveAttribute("aria-checked", "false");
  await chips.first().getByText("Paused").waitFor();
  await expect.poll(() => !!refuseHeld, { message: "the pause was never held" }).toBe(true);
  assert.equal((await stored("Morning brief")).paused, false);
  hold = false;
  refuseHeld();
  await page.getByRole("status").filter({ hasText: "Too late" }).waitFor();
  await expect(toggle).toHaveAttribute("aria-checked", "true");
  await expect(chips.getByText("Paused")).toHaveCount(0);
  await expect(toggle).toBeFocused();

  // A refused write changes nothing and says why.
  const refuse = route => route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "Not just now" }) });
  await page.route("**/v1/hearth/schedules/**", refuse);
  await page.keyboard.press("Space");
  await page.getByRole("status").filter({ hasText: /Not just now|changed since/ }).waitFor();
  await expect(toggle).toHaveAttribute("aria-checked", "true");
  await expect(toggle).toBeFocused();
  await page.getByRole("button", { name: "Dismiss message" }).click();
  await runNow.focus();
  // One action runs at a time, so let this one finish.
  await page.keyboard.press("Enter");
  await page.getByRole("status").filter({ hasText: "Not just now" }).waitFor();
  await expect(runNow).toBeFocused();
  assert.equal((await stored("Morning brief")).paused, false);
  await page.unroute("**/v1/hearth/schedules/**", refuse);

  // Pausing every watch moves focus to the way back, and returns it.
  const pauseAll = page.getByRole("button", { name: "Pause all watches" });
  const refuseChecks = route => route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "Checks are busy" }) });
  await page.route("**/v1/hearth/heartbeat", refuseChecks);
  await pauseAll.focus();
  await page.keyboard.press("Enter");
  await page.getByRole("status").filter({ hasText: /Checks are busy|switched off/ }).waitFor();
  await expect(pauseAll).toBeFocused();
  await expect(page.getByText("Watches are paused.")).toHaveCount(0);
  await page.unroute("**/v1/hearth/heartbeat", refuseChecks);
  await page.keyboard.press("Enter");
  await page.getByText("Watches are paused.").waitFor();
  const start = page.getByRole("button", { name: "Start watching again" });
  await expect(start).toBeFocused();
  assert.equal((await snapshot()).prefs.checksPaused, true);
  assert.equal(await page.locator(".hb-paused-note").count(), 0, "Schedules repeated its own pause notice");
  await assertHobAccessibility(page);
  await start.focus();
  await page.keyboard.press("Enter");
  await expect(pauseAll).toBeFocused();
  await expect(page.getByText("Watches are paused.")).toHaveCount(0);

  // A watch: check, pause, remove.
  const watched = row("Status page");
  await watched.getByRole("button", { expanded: false }).click();
  const checkNow = watched.getByRole("button", { name: "Check now" }), { id: watchId } = await monitorNamed("Status page");
  const checked = async () => {
    const answer = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname === `/v1/hearth/monitors/${watchId}`);
    await checkNow.click();
    const status = (await answer).status();
    await expect(checkNow).not.toHaveAttribute("aria-disabled", "true");
    return status;
  };
  let status = await checked();
  // Refused only while another check is running.
  for (let tries = 0; status === 409 && tries < 20; tries++) { await page.waitForTimeout(250); status = await checked(); }
  assert.equal(status, 200, "Check now was refused");
  await page.getByRole("status").filter({ hasText: "Check complete" }).waitFor();
  await watched.getByText("Saved procedure").click();
  await watched.getByText(/observe/).waitFor();
  await watched.getByText("Check history").click();
  await page.getByRole("switch", { name: "Status page" }).click();
  await expect(page.getByRole("switch", { name: "Status page" })).toHaveAttribute("aria-checked", "false");
  await expect.poll(async () => (await monitorNamed("Status page")).paused).toBe(true);
  page.once("dialog", dialog => dialog.dismiss());
  await watched.getByRole("button", { name: "Remove" }).click();
  assert.ok(await monitorNamed("Status page"), "a cancelled removal still removed the watch");
  page.once("dialog", dialog => dialog.accept());
  await watched.getByRole("button", { name: "Remove" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("switch", { name: "Status page" })).toHaveCount(0);
  await expect(row("Alpha watch").getByRole("button", { expanded: false })).toBeFocused();

  // History, read again on a fresh visit, links its job.
  await page.reload();
  await row("Morning brief").getByRole("button", { expanded: false }).click();
  await row("Morning brief").getByText("Run history").click();
  await row("Morning brief").getByText(/by hand/).waitFor();
  await row("Morning brief").getByRole("link", { name: "Job", exact: true }).click();
  await page.waitForURL(/\/jobs\//);
  await page.context().close();

  // Two rows act at once; a busy row's second press waits.
  page = await open(1440, 950);
  const brief = page.getByRole("switch", { name: "Morning brief", exact: true });
  const tokyo = page.getByRole("switch", { name: "Tokyo digest", exact: true });
  await brief.waitFor();
  const writes = [];
  let release;
  const held = new Promise(done => { release = done; });
  await page.route("**/v1/hearth/schedules/**", async route => { writes.push(route.request().url()); await held; await route.continue(); });
  await brief.click();
  await expect(brief).toHaveAttribute("aria-disabled", "true");
  await brief.click({ force: true });
  await tokyo.click();
  await expect.poll(() => writes.length).toBe(2);
  assert.equal(await brief.isEnabled() || await brief.evaluate(el => !el.disabled), true, "a busy switch was disabled");
  release();
  await expect(brief).toHaveAttribute("aria-checked", "false");
  await expect(tokyo).toHaveAttribute("aria-checked", "false");
  await expect(brief).not.toHaveAttribute("aria-disabled", "true");
  assert.equal(writes.length, 2);
  await page.context().close();
  for (const s of (await snapshot()).schedules) await post(`/v1/hearth/schedules/${s.id}`, { action: "resume" });

  // Removing a watch goes to the next row, else the heading.
  const watchRow = name => page.getByRole("button", { name: new RegExp(`^${name}`) });
  const watchFields = name => ({ name, ...hob.hazel, url: "sample://status", field: "status", match: "failure", interval: 1, header: "", key: "", identifier: "", fixUrl: "", fixBody: "", investigation: "" });
  await post("/v1/hearth/monitors", watchFields("Beta watch"));
  await post("/v1/hearth/monitors", watchFields("Gamma watch"));
  for (const m of (await snapshot()).monitors.filter(m => m.name === "Status page")) await post(`/v1/hearth/monitors/${m.id}`, { action: "delete" });
  page = await open(1440, 950);
  await watchRow("Alpha watch").click();
  page.once("dialog", dialog => { assert.match(dialog.message(), /this watch/); dialog.accept(); });
  await page.getByRole("button", { name: "Remove" }).first().focus();
  await page.keyboard.press("Enter");
  await expect(watchRow("Beta watch")).toBeFocused();

  // A watch removed elsewhere hands focus on, then the heading takes it.
  const remove = async name => post(`/v1/hearth/monitors/${(await monitorNamed(name)).id}`, { action: "delete" });
  await remove("Beta watch");
  await expect(watchRow("Gamma watch")).toBeFocused();
  await remove("Gamma watch");
  await expect(page.getByRole("heading", { name: "Keeping watch" })).toBeFocused();

  // Watches paused and started elsewhere.
  await page.getByRole("button", { name: "Pause all watches" }).focus();
  await post("/v1/hearth/heartbeat", { paused: true });
  const back = page.getByRole("button", { name: "Start watching again" });
  await expect(back).toBeFocused();
  await post("/v1/hearth/heartbeat", { paused: false });
  await expect(page.getByRole("button", { name: "Pause all watches" })).toBeFocused();

  // A one-off finishes while its switch has focus.
  let finished = false;
  await page.route(/\/v1\/hearth$/, async route => {
    const json = await (await route.fetch()).json();
    if (finished) Object.assign(json.schedules.find(s => s.title === "Morning brief"), { completed: new Date().toISOString() });
    await route.fulfill({ json });
  });
  await page.getByRole("switch", { name: "Morning brief", exact: true }).focus();
  finished = true;
  await expect(watchRow("Morning brief")).toBeFocused();
  await page.unrouteAll({ behavior: "ignoreErrors" });
  await page.context().close();

  // Timings the browser can't read never blank the page.
  await post("/v1/hearth/schedules", { ...job("Short clock", "quill"), cadence: "daily", time: "9:00", timezone: "UTC" });
  await post("/v1/hearth/schedules", { ...job("Odd zone", "quill"), cadence: "daily", time: "09:00", timezone: "posixrules" });
  page = await open(1440, 950);
  await page.getByRole("switch", { name: "Odd zone" }).waitFor();
  await page.getByText(/zones this browser can’t read show their next run only\./).waitFor();
  await expect(page.getByRole("group", { name: "The next seven days" }).getByRole("listitem").filter({ hasText: "Odd zone" })).toHaveCount(1);
  await page.context().close();

  // Phone targets, and plain lists inside rows.
  await post("/v1/hearth/monitors", watchFields("Status page"));
  await post(`/v1/hearth/monitors/${(await monitorNamed("Status page")).id}`, { action: "check" });
  for (const width of [320, 390]) {
    page = await open(width, 800);
    await page.getByRole("button", { name: /^Status page/ }).click();
    // Neighbours touch at 320, so measure the box itself.
    const day = await page.getByRole("group", { name: "Day" }).getByRole("button").nth(3).boundingBox();
    assert.ok(day.width >= 44 && day.height >= 44, `a day is ${day.width}px wide at ${width}`);
    for (const name of ["Saved procedure", "Check history"]) await assertTapArea(name, page.getByText(name, { exact: true }));
    await page.getByText("Check history").click();
    assert.equal(await page.locator(".hb-row-more details[open] ul").evaluate(el => getComputedStyle(el).listStyleType), "none", "check history shows bullets");
    await assert.doesNotReject(() => fits(page));
    await page.context().close();
  }

  // Whatever leaves hands focus to the nearest row still there.
  {
    const id = {};
    for (const name of ["C", "D", "E", "F", "G"]) {
      await post("/v1/hearth/schedules", { ...job(`Noon ${name}`, "quill"), cadence: "daily", time: "12:00", timezone: "UTC" });
      id[name] = (await stored(`Noon ${name}`)).id;
    }
    page = await open(1440, 950);
    const control = name => page.getByRole("switch", { name: `Noon ${name}`, exact: true });
    const leave = async name => {
      await post(`/v1/hearth/schedules/${id[name]}`, { action: "delete" });
      await control(name).waitFor({ state: "detached" });
    };
    await control("E").focus();
    await leave("C");
    await expect(control("E")).toBeFocused();
    await leave("E");
    await expect(page.getByRole("button", { name: /^Noon F/ }), "focus skipped a row").toBeFocused();

    for (const name of ["D", "G"]) {
      await post(`/v1/hearth/schedules/${id[name]}`, { action: "run" });
      await page.getByRole("button", { name: new RegExp(`^Noon ${name}`) }).click();
    }
    const lastJob = page.getByRole("link", { name: "Last job", exact: true });
    await expect(lastJob).toHaveCount(2);
    await lastJob.first().focus();
    await leave("D");
    await expect(page.getByRole("button", { name: /^Noon F/ }), "focus went to another row's job").toBeFocused();
    await page.context().close();
    for (const name of ["F", "G"]) await post(`/v1/hearth/schedules/${id[name]}`, { action: "delete" });
  }

  // Pausing every watch leaves a phone's page where it was.
  {
    page = await open(390, 844);
    const pause = page.getByRole("button", { name: "Pause all watches", exact: true });
    await pause.scrollIntoViewIfNeeded();
    const down = () => page.evaluate(() => Math.max(scrollY, ...[...document.querySelectorAll("*")].map(el => el.scrollTop)));
    const before = await down();
    assert.ok(before > 0, "the page is too short to tell");
    await pause.tap();
    await expect(page.getByRole("button", { name: "Start watching again" })).toBeFocused();
    assert.ok(await down() >= before, "pausing the watches threw the page to the top");
    await page.context().close();
    await post("/v1/hearth/heartbeat", { paused: false });
  }

  for (const scheme of ["light", "dark"]) for (const [width, height] of [[1440, 900], [1024, 768], [390, 844]]) {
    page = await open(width, height, scheme);
    await page.getByRole("switch", { name: "Morning brief" }).waitFor();
    await assert.doesNotReject(() => fits(page));
    assert.equal(await page.getByRole("heading", { level: 1 }).count(), 1);
    if (width === 390) {
      const days = page.getByRole("group", { name: "Day" }).getByRole("button");
      assert.equal(await days.count(), 7);
      await days.nth(2).click();
      await expect(days.nth(2)).toHaveAttribute("aria-pressed", "true");
      await expect(days.nth(2)).toBeFocused();
      await page.getByRole("heading", { level: 2, name: await days.nth(2).getAttribute("aria-label") }).waitFor();
      await page.getByRole("listitem").filter({ hasText: "06:30" }).filter({ hasText: "Every day" }).first().waitFor();
      await assertTapArea("A day", days.first());
      await assertTapArea("A schedule's switch", page.getByRole("switch", { name: "Morning brief" }));
      await assertTapArea("New schedule", page.getByRole("link", { name: "New schedule" }));
      await assertTapArea("Watch something", page.getByRole("link", { name: "Watch something" }));
      await assertTapArea("A schedule's details", page.getByRole("button", { name: /^Morning brief/ }));
    }
    await assertHobAccessibility(page);
    await page.context().close();
  }
  for (const width of [320, 768, 1180, 1920]) {
    page = await open(width, 900);
    await page.getByRole("switch", { name: "Morning brief" }).waitFor();
    await assert.doesNotReject(() => fits(page));
    await page.context().close();
  }
});
