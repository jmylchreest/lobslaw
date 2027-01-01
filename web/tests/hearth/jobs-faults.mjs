// Filters say what they hide; lists agree across pages.
import assert from "node:assert/strict";
import { expect as base } from "playwright/test";
import { workshop } from "./workshop.mjs";

const expect = base.configure({ timeout: 4000 });
const DAY = 86_400_000;

await workshop(async ({ browser, origin }) => {
  const ago = ms => new Date(Date.now() - ms).toISOString();
  const soon = ms => new Date(Date.now() + ms).toISOString();
  const job = (id, extra) => ({ id, number: 40, title: id, outcome: "Check", context: "", formats: [], bot: "hazel", team: "hollow", created: ago(10 * DAY), state: "working", ...extra });
  const open = async (path = "/jobs", { width = 1440, state, approvals = [], activity = [], routines, ...options } = {}) => {
    const context = await browser.newContext({ viewport: { width, height: 900 }, serviceWorkers: "block", timezoneId: "America/New_York", ...options });
    const page = await context.newPage();
    page.setDefaultTimeout(4000);
    const edit = (path, change) => page.route(url => url.pathname === path, async route => {
      if (route.request().method() !== "GET") return route.continue();
      const response = await route.fetch();
      await route.fulfill({ response, json: change(await response.json()) });
    });
    if (state) await edit("/v1/hearth", data => state({ ...data, prefs: { ...data.prefs, timezone: "UTC" } }));
    if (approvals.length) await edit("/v1/task-approvals", data => ({ ...data, records: [...data.records ?? [], ...approvals] }));
    if (activity.length) await edit("/v1/activity", data => ({ ...data, items: [...data.items ?? [], ...activity] }));
    if (routines) await edit("/v1/hearth/routine-history", () => routines);
    await page.goto(origin + path);
    await page.locator(".hb-job-row, main h1").first().waitFor();
    return page;
  };
  const at = page => { const url = new URL(page.url()); return url.pathname + url.search; };
  const section = (page, name) => page.getByRole("region", { name: new RegExp(`^${name}(, \\d+)?$`) });
  const failures = [];
  const step = async (name, check) => {
    try { await check(); console.log("ok  ", name); }
    catch (error) { failures.push(name); console.log("FAIL", name, "|", error.message.split("\n")[0]); }
    finally { for (const context of browser.contexts()) await context.close(); }
  };

  const schedule = (id, next, extra) => ({ id, title: id, outcome: "", context: "", formats: [], bot: "hazel", team: "hollow", cadence: "daily", time: "06:30", timezone: "UTC", paused: false, next, ...extra });
  const routine = { id: "digest", source: "bot", owner: "me", bot: "quill", team: "hollow", title: "Bot digest", timezone: "UTC", schedule: "", nextRun: soon(2 * DAY), paused: false, history: [] };

  await step("1, 5 and 7: coming up lists what will run, bot routines included, dated when far off", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, schedules: [schedule("Ran last month", ago(20 * DAY), { cadence: "once", completed: ago(20 * DAY) }), schedule("Far off", soon(20 * DAY))] }), routines: [routine] });
    const runs = section(page, "Coming up");
    await expect(runs.getByRole("link", { name: "Bot digest" })).toBeVisible();
    await expect(runs.getByRole("link", { name: "Ran last month" })).toHaveCount(0);
    await expect(runs.locator(".hb-job-row", { hasText: "Far off" }).locator(".hb-job-end")).toHaveText(/^\d{1,2} [A-Z][a-z]{2,3}( \d{4})? \d\d:\d\d$/);
  });

  await step("7: nothing is claimed when bot routines cannot be read", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, schedules: [] }) });
    await page.route(url => url.pathname === "/v1/hearth/routine-history", route => route.fulfill({ status: 503, json: { error: "no" } }));
    await page.reload();
    await expect(section(page, "Coming up")).toContainText("bot routines could not be read");
    await expect(section(page, "Coming up")).not.toContainText("Nothing is scheduled.");
  });

  await step("a routine history that never answers is given up on", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, schedules: [schedule("Known run", soon(DAY), { bot: "bracken" })] }) });
    await page.addInitScript(() => {
      const real = AbortSignal.timeout.bind(AbortSignal);
      AbortSignal.timeout = ms => real(Math.min(ms, 2500));
    });
    await page.route(url => url.pathname === "/v1/hearth/routine-history", () => {});
    await page.reload();
    const coming = section(page, "Coming up");
    await expect(coming.getByRole("link", { name: "Known run" })).toBeVisible();
    await expect(coming).toContainText("Checking bot routines.");
    await expect(coming).toContainText("Bot routines could not be read.");
    await page.getByRole("combobox", { name: "Hob" }).selectOption("quill");
    await expect(coming).toContainText("No known schedule is due for Quill, but bot routines could not be read.");
  });

  await step("a filter in the address holds while hobs load, and an unread group has no number", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [job("hazels"), job("quills", { bot: "quill" })] }) });
    let release;
    const held = new Promise(resolve => { release = resolve; });
    await page.route(url => url.pathname === "/v1/bots", async route => { await held; await route.continue(); });
    await page.goto(origin + "/jobs?hob=quill&time=all");
    await expect(page.locator('a[href="/threads/quills"]')).toBeVisible();
    await expect(page.locator('a[href="/threads/hazels"]')).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Waiting for you", exact: true })).toContainText("Checking");
    release();
    await expect(page.getByRole("combobox", { name: "Hob" })).toHaveValue("quill");
    await expect(page.getByRole("region", { name: "Waiting for you, 0" })).toBeVisible();
  });

  await step("8 and 10: one 24-hour clock in the workspace's zone, and a Note is a Note", async () => {
    const ended = ago(1000);
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [job("noted", { state: "delivered", ended, delivery: "n" })],
      deliveries: [{ id: "n", title: "noted", kind: "result", text: "", bot: "hazel", team: "hollow", date: ended, read: true, archived: false }] }) });
    const row = page.locator('a[href="/threads/noted"]');
    await expect(row.locator(".hb-job-end")).toHaveText(ended.slice(11, 16));
    await expect(row).toContainText("Done · Note");
  });

  await step("2: All jobs opens every job, from the old address and the thread page", async () => {
    const page = await open("/threads");
    await expect.poll(() => at(page)).toBe("/jobs?time=all");
    await page.goto(origin + "/Threads/");
    await expect.poll(() => at(page)).toBe("/jobs?time=all");
    await page.goto(origin + "/threads/nothing-here");
    await expect(page.getByRole("link", { name: "All jobs" }).last()).toHaveAttribute("href", "/jobs?time=all");
  });

  await step("2: the time filter says what it hides, and shows it", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [job("ancient", { state: "delivered", ended: ago(40 * DAY) })] }) });
    const done = section(page, "Finished");
    await expect(done).toContainText("Nothing finished this week.");
    await expect(done).toContainText("1 older finished job is hidden.");
    await done.getByRole("link", { name: "Show all time" }).focus();
    await page.keyboard.press("Enter");
    await expect.poll(() => at(page)).toBe("/jobs?time=all");
    await expect(done.getByRole("link", { name: "ancient" })).toBeVisible();
    assert.notEqual(await page.evaluate(() => document.activeElement.tagName), "BODY", "focus was dropped");
  });

  await step("3: a hob filter says what waits and runs elsewhere", async () => {
    const jobs = [job("asks", { state: "uncertain" }), job("runs", {})];
    const state = data => ({ ...data, jobs, schedules: [schedule("Hazel's run", soon(DAY))] });
    const page = await open("/jobs?hob=quill", { state, routines: [] });
    for (const [name, empty, hidden] of [["Waiting for you", "Nothing from Quill is waiting on you.", "Other hobs have 1 waiting."], ["Running", "Quill has no jobs running.", "Other hobs have 1 running."], ["Coming up", "Nothing is scheduled for Quill.", "Other hobs have 1 scheduled."]]) {
      await expect(section(page, name)).toContainText(empty);
      await expect(section(page, name)).toContainText(hidden);
    }
    await section(page, "Waiting for you").getByRole("link", { name: "Show all hobs" }).click();
    await expect.poll(() => at(page)).toBe("/jobs");
    await expect(page.locator('a[href="/threads/asks"]')).toBeVisible();
    const phone = await open("/jobs?hob=quill", { state, width: 390, hasTouch: true, isMobile: true });
    await expect(phone.getByRole("group", { name: "Show" }).getByRole("button", { name: "Waiting 1" })).toBeVisible();
  });

  const approval = (id, actor, state = "TASK_APPROVAL_STATE_WAITING", summary = "Send the email") => ({ id, actor, state, revision: "1", createdAt: ago(3 * DAY), operation: { summary } });

  await step("6: a request with no job waits here, linked as Home links it", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [] }), approvals: [approval("loose", "bot:hazel")] });
    const waiting = section(page, "Waiting for you");
    await expect(waiting).not.toContainText("Nothing is waiting on you.");
    await expect(waiting.locator("a.hb-nothing, a").first()).toHaveAttribute("href", "/approvals/loose");
  });

  const step2 = (id, recipient, task, status) => ({ id, recipient, sender: "bot:bracken", kind: "task", status, subject: `${id} step`, task_id: task, origin_turn_id: "turn-9", priority: 0, attempts: 0, created_at: ago(3600_000) });

  await step("Finished has no number while hob activity is unread, and says rows may be missing", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [] }) });
    await page.route(url => url.pathname === "/v1/activity", route => route.fulfill({ status: 503, json: { error: "Away" } }));
    await page.reload();
    const done = page.getByRole("region", { name: "Finished", exact: true });
    await expect(done).toContainText("Couldn’t check everything that has finished.");
    await expect(done).not.toContainText("Finished jobs land here.");
    const some = await open("/jobs", { state: data => ({ ...data, jobs: [job("known", { state: "delivered", ended: ago(1000) })] }) });
    await some.route(url => url.pathname === "/v1/activity", route => route.fulfill({ status: 503, json: { error: "Away" } }));
    await some.reload();
    await expect(section(some, "Finished").getByRole("link", { name: "known" })).toBeVisible();
    await expect(section(some, "Finished")).toContainText("There may be more.");
  });

  await step("a full page of hob activity may have left out something just finished", async () => {
    const old = Array.from({ length: 200 }, (_, i) => ({ ...step2(`old${i}`, "hazel", "", "done"), created_at: ago((i < 199 ? 1 : 9) * DAY), origin_turn_id: undefined }));
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [job("known", { state: "delivered", ended: ago(1000) })] }) });
    await page.route(url => url.pathname === "/v1/activity", route => route.fulfill({ json: { items: old } }));
    await page.reload();
    for (const time of ["today", "week", "all"]) {
      await page.getByRole("combobox", { name: "Time" }).selectOption(time);
      await expect(section(page, "Finished"), time).toContainText("There may be more.");
    }
  });

  await step("4: shared work is described by its uncertain step and that step's hob", async () => {
    const page = await open("/jobs", { approvals: [approval("done-task", "bot:hazel", "TASK_APPROVAL_STATE_COMPLETED"), approval("stuck-task", "bot:quill", "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN")],
      activity: [step2("first", "hazel", "done-task", "done"), step2("second", "quill", "stuck-task", "claimed")] });
    const row = page.locator('a[href="/threads/turn-9"]');
    await expect(row).toContainText("Quill’s last step may have run");
    await expect(row).toHaveAccessibleDescription(/Quill$/);
    // The chat beside the page has its own link to it.
    await expect(page.getByRole("main").locator('a[href="/approvals/stuck-task"]')).toHaveCount(0);
  });

  await step("9 and 11: no wait is made up, and each part is isolated", async () => {
    const page = await open("/jobs", { state: data => ({ ...data, jobs: [job("waits", { state: "waiting", task: "t" }), job("rtl", {})], progress: [{ job: "rtl", bot: "hazel", team: "hollow", step: "בדיקת הדוח", percent: 40, updated: ago(60_000) }] }) });
    await expect(page.locator('a[href="/threads/waits"] .hb-job-end')).toHaveText("");
    const parts = await page.locator('a[href="/threads/rtl"] .hb-job-words bdi').allTextContents();
    assert.deepEqual(parts.slice(0, 3), ["rtl", "HOB-40", "בדיקת הדוח"]);
    assert.match(parts[3] ?? "", /ago$/);
  });

  await step("12 and 13: filters sit in a toolbar, headings line up with the title and rows reach past them", async () => {
    for (const [width, phone] of [[1440, false], [390, true]]) {
      const page = await open("/jobs", { width });
      await page.locator(".hb-job-row a").first().waitFor();
      await expect(page.locator(".hb-filter-row").getByRole("combobox", { name: "Time" })).toBeVisible();
      await expect(page.locator(".hb-row-actions")).toHaveCount(0);
      const [title, heading, row, panel] = await Promise.all([page.locator("h1"), page.locator(".hb-job-section h2").first(), page.locator(".hb-job-row a").first(), page.locator(".hb-panel-body")].map(l => l.boundingBox()));
      assert.equal(Math.round(heading.x), Math.round(title.x), `heading off the title at ${width}`);
      assert.equal(Math.round(title.x - row.x), phone ? 8 : 14, `rows do not reach out at ${width}`);
      assert.ok(row.x >= panel.x + 6, `row touches the panel edge at ${width}`);
    }
  });

  // Behaviour that held before these fixes, kept as a guard.
  await step("states: odd jobs keep a name, a place and no sideways scroll at 320", async () => {
    const long = "Supercalifragilisticexpialidocious".repeat(6);
    const jobs = [job("ghost", { bot: "deleted-hob", state: "failed", ended: ago(1000) }), job("untitled", { title: "" }),
      job("ancient", { state: "delivered", ended: ago(900 * DAY) }), job("future", { created: soon(3 * DAY) }), job("queued", { state: "queued" }),
      job("denied", { state: "denied", ended: ago(1000) }), job("unsure", { state: "uncertain", title: long, error: long })];
    const page = await open("/jobs?time=all", { width: 320, hasTouch: true, isMobile: true, forcedColors: "active", reducedMotion: "reduce", state: data => ({ ...data, jobs }) });
    for (const [name, ids] of [["Waiting for you", ["unsure"]], ["Running", ["future", "queued", "untitled"]], ["Finished", ["ancient", "denied", "ghost"]]]) {
      const found = await section(page, name).locator(".hb-job-row a").evaluateAll(links => links.map(link => link.getAttribute("href").slice(9)).sort());
      assert.deepEqual(found, ids);
    }
    await expect(page.getByRole("main").locator('a[href="/threads/untitled"]')).toHaveAccessibleName("Untitled job");
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), 0);
  });

  await step("teams: switching leaves no job or hob filter behind", async () => {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block" });
    const page = await context.newPage();
    const edit = (path, change) => page.route(url => url.pathname === path, async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: change(await response.json()) });
    });
    await edit("/v1/groups", data => ({ groups: [...data.groups, { ...data.groups[0], id: "other", name: "Other workshop", is_default: false }] }));
    await edit("/v1/bots", data => ({ bots: [...data.bots, { ...data.bots[0], id: "newt", display_name: "Newt", group_id: "other" }] }));
    await edit("/v1/hearth", data => ({ ...data, jobs: [job("mine", { state: "uncertain" }), job("theirs", { team: "other", bot: "newt", state: "uncertain" })] }));
    await page.goto(origin + "/jobs?hob=quill");
    await expect(section(page, "Waiting for you")).toContainText("Other hobs have 1 waiting.");
    await page.getByRole("combobox", { name: "Workshop" }).selectOption("other");
    await expect(page.locator('a[href="/threads/theirs"]')).toBeVisible();
    await expect(page.locator('a[href="/threads/mine"]')).toHaveCount(0);
    await expect(page.getByRole("combobox", { name: "Hob", exact: true })).toHaveValue("");
    await expect(page.getByRole("main")).not.toContainText("Other hobs");
  });

  await step("a row that changes heading keeps focus, and Back keeps filters and place", async () => {
    let state = "working";
    const jobs = () => [job("mover", { state }), ...Array.from({ length: 25 }, (_, i) => job("n" + i, { state: "delivered", ended: ago(1000 + i) }))];
    const page = await open("/jobs?time=all", { width: 1024, state: data => ({ ...data, jobs: jobs() }) });
    const mover = page.locator('a[href="/threads/mover"]');
    await mover.focus();
    state = "uncertain";
    await expect(section(page, "Waiting for you").locator('a[href="/threads/mover"]')).toBeFocused({ timeout: 8000 });
    const last = page.locator('a[href="/threads/n24"]');
    await last.scrollIntoViewIfNeeded();
    const before = await page.evaluate(() => scrollY);
    await last.click();
    await page.waitForURL(/threads\/n24/);
    await page.goBack();
    await last.waitFor();
    assert.equal(at(page), "/jobs?time=all");
    await expect.poll(() => page.evaluate(() => scrollY)).toBe(before);
  });

  await step("a late routine history is waited for, not guessed at", async () => {
    let release;
    const held = new Promise(resolve => { release = resolve; });
    const page = await open("/jobs", { state: data => ({ ...data, schedules: [] }) });
    await page.route(url => url.pathname === "/v1/hearth/routine-history", async route => { await held; await route.fulfill({ json: [routine] }); });
    await page.reload();
    await expect(section(page, "Coming up")).toContainText("Checking bot routines.");
    release();
    await expect(section(page, "Coming up").getByRole("link", { name: "Bot digest" })).toBeVisible();
  });

  await step("Show all hobs by keyboard keeps focus on the page", async () => {
    const page = await open("/jobs?hob=quill", { state: data => ({ ...data, jobs: [job("asks", { state: "uncertain" })] }) });
    await section(page, "Waiting for you").getByRole("link", { name: "Show all hobs" }).focus();
    await page.keyboard.press("Enter");
    await expect(page.locator('a[href="/threads/asks"]')).toBeVisible();
    assert.notEqual(await page.evaluate(() => document.activeElement.tagName), "BODY", "focus was dropped");
  });

  assert.deepEqual(failures, []);
});
