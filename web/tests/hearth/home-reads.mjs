// Home: what it may claim, the day's calendar and another workshop.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

const began = Date.now();
const day = (days = 0) => new Date(began + days * 86_400_000).toISOString().slice(0, 10);
const at = (time, days) => `${day(days)}T${time}:00Z`;
const morning = at("11:00");

const away = { status: 503, json: { error: "Away" } };
const asIs = body => body;
const quiet = body => ({ ...body, jobs: [], deliveries: [], schedules: [] });
const waitingJob = body => ({ ...quiet(body), demo: false, jobs: [{ id: "scan", title: "Price scan", bot: "hazel", team: "hollow", state: "waiting", task: "a", created: morning, outcome: "", context: "", formats: [] }] });
const record = (id, state, revision = "1") => ({ id, actor: "bot:hazel", state: `TASK_APPROVAL_STATE_${state}`, revision, createdAt: morning });
const records = (...list) => ({ records: list });
const event = (title, start, link = "") => ({ title, start, allDay: false, calendar: "Work", link });
const diary = (...events) => ({ events, complete: true, timezone: "UTC" });

await workshop(async ({ browser, origin, post, snapshot }) => {
  const failures = [];
  async function check(name, run) {
    const contexts = [];
    // Each check sees its own answers, which can change while it runs.
    const open = async ({ now = morning, workspace = quiet, approvals, agenda, activity, bots, groups } = {}) => {
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC" });
      contexts.push(context);
      const page = await context.newPage();
      page.setDefaultTimeout(6000);
      await page.clock.install({ time: new Date(now) });
      const answers = { "/v1/hearth": workspace, "/v1/task-approvals": approvals, "/v1/hearth/daily-agenda": agenda, "/v1/activity": activity, "/v1/bots": bots, "/v1/groups": groups };
      for (const [path, answer] of Object.entries(answers)) if (answer) await page.route(url => url.pathname === path, async route => {
        const response = await route.fetch();
        const body = await answer(response.ok() ? await response.json() : {}, page);
        await route.fulfill(body.status ? body : { json: body });
      });
      await page.goto(origin);
      await page.getByRole("heading", { level: 1 }).waitFor();
      const main = page.getByRole("main"), home = page.getByRole("navigation", { name: "Sections" }).getByRole("link", { name: "Home", exact: true });
      return {
        page, main, home,
        headline: main.getByRole("heading", { level: 1 }),
        request: main.getByRole("article", { name: "Hazel needs your approval", exact: true }),
        agendaCard: main.getByRole("region", { name: /^(Later today|Today|Coming up)$/ }),
        said: text => page.getByRole("status").filter({ hasText: text }),
      };
    };
    try {
      await run(open);
      console.log(`ok    ${name}`);
    } catch (error) {
      failures.push(name);
      console.log(`FAIL  ${name}: ${error.message.split("\n").slice(0, 3).join(" | ")}`);
    }
    for (const context of contexts) await context.close();
  }

  await check("a task that may have run is listed", async open => {
    const { page, main, home, headline } = await open({ approvals: () => records(record("lost", "OUTCOME_UNKNOWN")) });
    await main.getByRole("article", { name: "Hazel’s last step may have run", exact: true }).getByRole("link", { name: "Review", exact: true }).waitFor();
    await expect(headline).toHaveText("One thing needs you.");
    await expect(home).toHaveAccessibleDescription("1 needs you");
    await expect(page).toHaveTitle("(1) Home · Hob");
  });

  await check("a hob list that failed is read again", async open => {
    let reads = 0;
    const { page, request } = await open({ approvals: () => records(record("older", "WAITING")), bots: body => ++reads === 1 ? away : body });
    await page.clock.runFor(5000);
    await request.waitFor();
  });

  // Neither failure may read as all clear.
  for (const [source, missing] of [["workspace", "jobs and deliveries"], ["approvals", "task approvals"]]) await check(`nothing is called clear while ${missing} cannot be read`, async open => {
    let down = false;
    const answers = { workspace: quiet, approvals: () => records() };
    const { page, headline, said } = await open({ ...answers, [source]: body => down ? away : answers[source](body) });
    await expect(headline).toHaveText("All clear.");
    down = true;
    await page.clock.runFor(8000);
    await expect(headline).toHaveText("Not everything loaded.");
    await said(`Some records did not load: ${missing}.`).waitFor();
    await said("Couldn’t check everything").waitFor();
    down = false;
    await page.getByRole("button", { name: "Catch me up", exact: true }).click();
    await expect(headline).toHaveText("All clear.");
    await expect(said("Some records did not load")).toHaveCount(0);
  });

  await check("a request past the first page leaves once answered", async open => {
    let answered = false, first = false;
    const { page, home, request } = await open({ approvals: () => (first = !first)
      ? { records: [], nextAfterId: "m" }
      : records(answered ? record("older", "COMPLETED", "2") : record("older", "WAITING")) });
    await request.waitFor();
    await expect(home).toHaveAccessibleDescription("1 needs you");
    await expect(page).toHaveTitle("(1) Home · Hob");
    answered = true;
    await page.clock.runFor(8000);
    await expect(request).toHaveCount(0);
    await expect(page).toHaveTitle("Home · Hob");
  });

  await check("a task already running needs no approval", async open => {
    const { main, request } = await open({ workspace: waitingJob, approvals: () => records(record("a", "RUNNING")) });
    await main.getByRole("link", { name: "Price scan" }).waitFor();
    await expect(request).toHaveCount(0);
  });

  await check("the time of day is the workspace's", async open => {
    const { headline } = await open({ workspace: body => ({ ...waitingJob(body), prefs: { ...body.prefs, timezone: "Asia/Tokyo" } }), approvals: () => records(), now: at("10:00") });
    await expect(headline).toHaveText("Nearly done for today.");
  });

  await check("running work is not called nothing when unread", async open => {
    const { page, request, said } = await open({ workspace: waitingJob, activity: () => away });
    await request.waitFor();
    await said("recent hob activity").waitFor();
    await expect(page.getByText("nothing else running")).toHaveCount(0);
  });

  await check("an event opens in the calendar", async open => {
    const link = "https://calendar.google.com/calendar/event?eid=example";
    const { agendaCard } = await open({ agenda: () => diary(event("Workshop planning", at("15:00"), link)) });
    await expect(agendaCard.getByRole("link", { name: "Workshop planning", exact: true })).toHaveAttribute("href", link);
    await expect(agendaCard.getByRole("heading")).toHaveText("Later today");
  });

  await check("an event that has started is not later", async open => {
    const { agendaCard } = await open({ agenda: () => diary(event("Standup", at("10:10"))) });
    await agendaCard.getByText("Standup", { exact: true }).waitFor();
    await expect(agendaCard.getByRole("heading")).toHaveText("Today");
  });

  await check("a running meeting stays when five runs follow", async open => {
    const runs = [1, 2, 3, 4, 5].map(n => ({ id: `run-${n}`, title: `Run ${n}`, bot: "quill", team: "hollow", next: at(`1${n + 2}:00`), paused: false }));
    const { agendaCard } = await open({ workspace: body => ({ ...quiet(body), schedules: runs }), agenda: () => diary(event("Workshop", at("09:00"))) });
    await agendaCard.getByText("Run 1", { exact: true }).waitFor();
    await agendaCard.getByText("Workshop", { exact: true }).waitFor();
  });

  await check("a failed diary is not called empty", async open => {
    let down = false;
    const { page, headline, agendaCard } = await open({ agenda: () => down ? away : diary() });
    const empty = agendaCard.getByText("Nothing else in today’s diary.", { exact: true }), failed = agendaCard.getByText("Calendar couldn’t be refreshed.", { exact: true });
    await empty.waitFor();
    down = true;
    await page.getByRole("button", { name: "Catch me up", exact: true }).click();
    await failed.waitFor();
    await expect(empty).toHaveCount(0);
    await expect(headline).toHaveText("Nobody needs you.");
    down = false;
    await agendaCard.getByRole("button", { name: "Try again", exact: true }).click();
    await empty.waitFor();
    await expect(failed).toHaveCount(0);
  });

  await check("a day with an event ahead is not done", async open => {
    const { headline, agendaCard } = await open({ approvals: () => records(), agenda: () => diary(event("Dentist", at("19:00"))), now: at("18:00") });
    await agendaCard.getByText("Dentist", { exact: true }).waitFor();
    await expect(headline).toHaveText("All quiet for now.");
  });

  await check("yesterday's flight names its day", async open => {
    const start = at("22:00", -1);
    const { agendaCard } = await open({ agenda: () => diary(event("Night flight", start)), now: at("01:30") });
    await expect(agendaCard.locator("time")).toHaveText(`${new Date(start).toLocaleDateString("en-US", { weekday: "short", timeZone: "UTC" })} 22:00`);
  });

  await check("the diary turns over at midnight", async open => {
    const { page, agendaCard } = await open({ now: `${day()}T23:59:45Z`, agenda: async (_, page) => {
      const shown = await page.evaluate(() => new Date().toISOString().slice(0, 10));
      return diary(event(shown === day() ? "Before midnight" : "After midnight", `${shown}T10:00:00Z`));
    } });
    await agendaCard.getByText("Before midnight", { exact: true }).waitFor();
    await page.clock.fastForward(31_000);
    await agendaCard.getByText("After midnight", { exact: true }).waitFor();
    await expect(agendaCard.getByText("Before midnight", { exact: true })).toHaveCount(0);
  });

  await check("another workshop shows nothing of the first", async open => {
    const { page, main, home } = await open({ workspace: asIs,
      groups: body => ({ ...body, groups: [...body.groups, { id: "other", name: "Other workshop", bots: 1, revision: 1 }] }),
      bots: body => ({ ...body, bots: body.bots.map(bot => bot.id === "quill" ? { ...bot, group_id: "other" } : bot) }) });
    const request = main.getByRole("article"), report = main.getByRole("link", { name: "What people keep asking us", exact: true });
    const switcher = page.getByRole("banner").getByRole("combobox", { name: "Workshop", exact: true });
    for (const [workshop, shown] of [["other", 0], ["hollow", 1]]) {
      await expect(request).toHaveCount(1 - shown);
      await switcher.selectOption(workshop);
      await expect(request).toHaveCount(shown);
      await expect(report).toHaveCount(shown);
      await expect(home).toHaveAccessibleDescription(shown ? "1 needs you" : "");
      await expect(page.getByRole("complementary", { name: "Chat", exact: true }).getByRole("heading", { level: 2 }).first()).toHaveText(shown ? "Bracken" : "Quill");
    }
  });

  await check("Ask in search lands in the message box", async open => {
    const { page, main } = await open({ workspace: asIs });
    await page.keyboard.press("ControlOrMeta+k");
    await page.keyboard.type("zzz what is left");
    await expect(page.getByRole("option", { name: "Ask Bracken: zzz what is left", exact: true })).toHaveAttribute("aria-selected", "true");
    await page.keyboard.press("Enter");
    const message = main.getByRole("textbox", { name: "Message", exact: true });
    await expect(message).toHaveValue("zzz what is left");
    await expect(message).toBeFocused();
  });

  // Last, since it adds reports to the workshop.
  await check("opening a listed report clears it", async open => {
    for (const request of ["weekly-a", "weekly-b"]) await post("/v1/hearth/jobs", { request, title: "Weekly figures", outcome: "Summarise", bot: "quill", team: "hollow", context: "", formats: ["pdf"] });
    const unread = async () => (await snapshot()).deliveries.filter(d => d.title === "Weekly figures" && !d.read).length;
    await expect.poll(unread, { timeout: 30_000 }).toBe(2);
    const { main, home } = await open({ workspace: asIs, now: new Date().toISOString() });
    const listed = main.getByRole("link", { name: "Weekly figures", exact: true });
    for (const left of [1, 0]) {
      await expect(listed).toHaveCount(left + 1);
      await listed.first().click();
      await main.getByRole("heading", { level: 1, name: "Weekly figures", exact: true }).waitFor();
      await expect.poll(unread).toBe(left);
      await home.click();
      await expect(listed).toHaveCount(left);
    }
  });

  assert.deepEqual(failures, []);
});
