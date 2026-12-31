// Home on a busy or struggling workshop: thousands of tasks, slow and hung reads, hobs added elsewhere.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

const NOON = "2026-12-30T12:00:00Z", at = minutes => new Date(Date.parse(NOON) + minutes * 60_000).toISOString();
const task = (n, state = "COMPLETED", actor = "bot:fern") => ({
  id: `task-${String(n).padStart(6, "0")}`, actor, revision: "1", state: `TASK_APPROVAL_STATE_${state}`, createdAt: at(-5), expiresAt: at(600), operation: { tool: "fetch_url" },
});
const work = (n, minutesAgo) => ({ id: `work-${n}`, recipient: "fern", sender: "bot:bracken", subject: `Step ${n}`, status: "completed", kind: "task", priority: 0, attempts: 1, created_at: at(-minutesAgo) });

await workshop(async ({ browser, origin, snapshot }) => {
  const quiet = { ...await snapshot(), demo: false, jobs: [], deliveries: [], artifacts: [], schedules: [], monitors: [], now: NOON, last: NOON };

  // A quiet workshop, apart from what each check changes.
  async function open(path, { records = () => [], activity = [], snap = {}, bots, slow = {}, width = 1440, height = 950 } = {}) {
    const context = await browser.newContext({ viewport: { width, height }, serviceWorkers: "block", timezoneId: "UTC" });
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    page.asked = [];
    await page.clock.install({ time: new Date(NOON) });
    // Long waits are cut short, so a read with no answer is given up soon.
    await page.addInitScript(() => {
      const real = AbortSignal.timeout.bind(AbortSignal);
      AbortSignal.timeout = ms => real(Math.min(ms, 1500));
    });
    const answer = (path, body) => page.route(url => url.pathname === path, async route => {
      if (slow[path] === Infinity) return;
      await new Promise(done => setTimeout(done, slow[path] ?? 0));
      await route.fulfill(await body(route)).catch(() => {});
    });
    await answer("/v1/hearth", () => ({ json: { ...quiet, ...snap } }));
    await answer("/v1/activity", () => ({ json: { items: activity } }));
    await answer("/v1/task-approvals", route => {
      const query = new URL(route.request().url()).searchParams, after = query.get("after"), limit = Number(query.get("limit") ?? 50);
      page.asked.push(after);
      const rest = records().filter(record => record.id > after), sent = rest.slice(0, limit);
      return { json: { records: sent, nextAfterId: rest.length > limit ? sent.at(-1).id : undefined } };
    });
    if (bots || slow["/v1/bots"]) await answer("/v1/bots", async route => {
      const response = await route.fetch(), body = await response.json();
      return bots ? bots(body) : { response, json: body };
    });
    await page.goto(origin + path);
    return page;
  }
  const title = page => page.getByRole("heading", { level: 1 });
  const note = page => page.locator(".hb-scene-note");

  // The newest of thousands of tasks still reaches Home, and later polls ask only for what can change.
  {
    const records = [...Array.from({ length: 1100 }, (_, n) => task(n)), task(1100, "WAITING")];
    const page = await open("/", { records: () => records });
    await expect(title(page)).toHaveText("One thing needs you.");
    await page.getByRole("heading", { name: "Fern needs your approval" }).waitFor();
    await expect(page).toHaveTitle(/^\(1\)/);
    assert.equal(page.asked.length, 12);
    page.asked.length = 0;
    records[1100] = task(1100);
    await expect(title(page)).toHaveText("All clear.", { timeout: 12_000 });
    assert.deepEqual(page.asked, ["task-001099"]);
    await page.context().close();
  }

  // A long history of finished work is not a fault; a day too full to list in one read is said plainly.
  {
    const old = await open("/", { activity: Array.from({ length: 200 }, (_, n) => work(n, n * 60)) });
    await expect(title(old)).toHaveText("All clear.");
    await expect(note(old)).toHaveText("");
    await old.context().close();
    const full = await open("/", { activity: Array.from({ length: 200 }, (_, n) => work(n, n)) });
    await expect(title(full)).toHaveText("Nobody needs you.");
    await expect(note(full)).toHaveText("Only the latest hob activity was checked.");
    await full.context().close();
  }

  // Reads that never answer are given up on, and Home stops claiming what they would have said.
  {
    const page = await open("/", { slow: { "/v1/task-approvals": Infinity } });
    await expect(title(page)).toHaveText("Not everything loaded.");
    await expect(note(page)).toHaveText("Some records did not load: task approvals.");
    await page.context().close();
  }

  // A hob added in another tab can ask for something here.
  {
    let known = false;
    const page = await open("/", { records: () => [task(1, "WAITING", "bot:newcomer")], bots: body => {
      const all = body.bots ?? body, added = { ...all.find(bot => bot.id === "fern"), id: "newcomer", display_name: "Newcomer" };
      const now = known ? [...all, added] : all;
      known = true;
      return { json: Array.isArray(body) ? now : { ...body, bots: now } };
    } });
    await page.getByRole("heading", { name: "Newcomer needs your approval" }).waitFor();
    await page.context().close();
  }

  // The hobs failing is said once and steadily, without claiming nothing needs you.
  {
    const page = await open("/", { bots: () => ({ status: 503, json: { error: "the node is starting" } }) });
    await page.getByText("Couldn’t check what needs you.").waitFor();
    const alerts = await page.evaluate(async () => {
      const seen = new Set(), look = () => seen.add(document.querySelector(".hb-notice[role=alert], [role=alert]")?.textContent ?? "none");
      const watch = new MutationObserver(look);
      watch.observe(document.body, { subtree: true, childList: true, characterData: true });
      look();
      await new Promise(done => setTimeout(done, 5000));
      watch.disconnect();
      return [...seen];
    });
    assert.equal(alerts.length, 1, `the alert came and went: ${alerts.join(" | ")}`);
    await page.context().close();
  }

  // The lead's old address waits for the hobs rather than settling on Home.
  {
    const page = await open("/coordinator?draft=1", { slow: { "/v1/bots": 1200 } });
    await page.waitForURL(origin + "/bots/bracken?draft=1");
    await page.context().close();
  }

  // Schedules that may have stopped are mentioned here too.
  {
    const page = await open("/", { snap: { last: at(-20) } });
    await expect(note(page)).toHaveText(/^Schedules and watches may have stopped\. They were last checked .+\.$/);
    await page.context().close();
  }

  // On a small or zoomed-in window, the check button stays off the house.
  {
    const page = await open("/", { width: 720, height: 450, records: () => [task(1, "WAITING")] });
    await expect(title(page)).toHaveText("One thing needs you.");
    await page.getByRole("button", { name: "Catch me up" }).waitFor();
    const apart = await page.evaluate(() => {
      const roof = [...document.querySelectorAll('.hb-scenery [fill^="var(--roof"]')].map(el => el.getBoundingClientRect());
      const house = { left: Math.min(...roof.map(r => r.left)), right: Math.max(...roof.map(r => r.right)), top: Math.min(...roof.map(r => r.top)), bottom: Math.max(...roof.map(r => r.bottom)) };
      const catchUp = document.querySelector(".hb-catch").getBoundingClientRect();
      return catchUp.right <= house.left || catchUp.left >= house.right || catchUp.bottom <= house.top || catchUp.top >= house.bottom;
    });
    assert.ok(apart, "Catch me up overlaps the house at 720x450");
    await page.context().close();
  }
});
