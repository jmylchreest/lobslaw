// Task requests served from here, each standing as a check says.
import { expect } from "playwright/test";

const STATE = "TASK_APPROVAL_STATE_";
export const operation = { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["reads"], parameters: { url: "https://example.com/prices" } };
export const request = (id, { state = "WAITING", ...fields } = {}) => ({ id, actor: "bot:pip", revision: "1", state: STATE + state, createdAt: "2026-12-09T11:00:00Z", operation, ...fields });
/** Only for showing that something does not happen. */
export const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
/** A request ignores presses until its choices say otherwise. */
export const freed = control => expect(control).not.toHaveAttribute("aria-disabled", "true");
/** Every fade in it has ended. */
export const settled = region => expect.poll(() => region.evaluate(el => el.getAnimations({ subtree: true }).filter(each => each.effect.getTiming().iterations !== Infinity && each.playState === "running").length)).toBe(0);
/** A gate for an answer that comes late. */
export function gate() {
  let release;
  const held = new Promise(resolve => { release = resolve; });
  return { held, release };
}

export function requestDesk(browser) {
  const desk = {
    records: [], posted: [], failures: [],
    /** Set to answer in place of the server; `accept` does what it would. */
    answer: undefined,
    put: (...records) => { Object.assign(desk, { records, posted: [], answer: undefined }); },
    ids: () => desk.posted.map(({ id }) => id),
    move(id, state, revision = "2", fields) {
      desk.records = desk.records.map(record => record.id === id ? { ...record, revision, state: STATE + state, ...fields } : record);
      return desk.records.find(record => record.id === id);
    },
    /** With `still`, time passes only when a check runs it. */
    async open({ still, older, ...options } = {}) {
      const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
      context.setDefaultTimeout(10_000);
      if (older) await context.route(url => url.pathname === "/v1/capabilities", route => route.fulfill({ json: { hearth: false, compute: { available: true }, "compute-teams": { enabled: true } } }));
      await context.route(url => url.pathname === "/v1/task-approvals", route => route.fulfill({ json: { records: desk.records } }));
      await context.route(url => /^\/v1\/task-approvals\/[^/]+(\/\w+)?$/.test(url.pathname), route => {
        const [id, action] = new URL(route.request().url()).pathname.split("/").slice(3).map(decodeURIComponent);
        if (!action) {
          const record = desk.records.find(record => record.id === id);
          return route.fulfill(record ? { json: { record } } : { status: 404, json: { error: "not found" } });
        }
        const body = route.request().postDataJSON();
        desk.posted.push({ id, action, ...body });
        const accept = () => route.fulfill({ json: { record: desk.move(id, action === "cancel" ? "CANCELLED" : body.choice === "deny" ? "DENIED" : "READY", String(Number(body.revision) + 1)) } });
        return desk.answer ? desk.answer({ route, id, accept }) : accept();
      });
      const page = await context.newPage(), main = page.getByRole("main");
      await page.clock.install();
      if (still) await page.clock.pauseAt(Date.now() + 60_000);
      return {
        context, page, main,
        allow: main.getByRole("button", { name: "Allow once", exact: true }),
        said: main.locator(".hb-review-said"),
        /** Brings the page's next check for changes forward. */
        read: () => page.clock.runFor(5000),
        /** Waits for something while time stands still, a little at a time. */
        shows: target => expect.poll(async () => { await page.clock.runFor(20); return target.isVisible(); }, { timeout: 10_000, intervals: [20] }).toBe(true),
        /** Lets time pass until a control can be pressed. Anything loading late holds it again. */
        async settle(control) {
          // A page slides in by the real clock, whatever the page's own says.
          await settled(main);
          await expect.poll(async () => { await page.clock.runFor(1000); return control.getAttribute("aria-disabled"); }, { timeout: 10_000, intervals: [50] }).toBe(null);
        },
      };
    },
    /** Runs one named rule with pages of its own. */
    async rule(name, check) {
      const contexts = [];
      try {
        await check(async options => { const opened = await desk.open(options); contexts.push(opened.context); return opened; });
        console.log(`ok    ${name}`);
      } catch (error) {
        desk.failures.push(name);
        console.log(`FAIL  ${name}: ${error.message.split("\n").slice(0, 3).join(" | ")}`);
      }
      for (const context of contexts) await context.close();
    },
  };
  return desk;
}
