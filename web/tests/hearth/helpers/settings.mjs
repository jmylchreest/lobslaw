import assert from "node:assert/strict";

export const toolsKey = "compute.limits.max_tool_calls_per_turn", tailKey = "compute.context.tail_tokens";
const recallKey = "compute.max_recall_tokens";
export const sleep = ms => new Promise(done => setTimeout(done, ms));

// The sample node has no cluster settings, so they are answered here.
function node() {
  const state = { revision: 7, writes: [], delay: 0, refuse: 0, down: false, downAfterWrite: false };
  state.rows = [
    { key: toolsKey, value: 0, min: 1, max: 500, zero_means: "unlimited" },
    { key: tailKey, value: 4000, min: 1, max: 1_000_000 },
    { key: recallKey, value: 700, min: 0, max: 1_000_000 },
  ].map(row => ({ tier: 1, kind: "int", set: true, source: "file", default: row.value, file_value: row.value, can_write: true, ...row }));
  state.handle = async route => {
    const request = route.request(), url = new URL(request.url());
    if (url.pathname === "/v1/settings") {
      if (state.down) return route.fulfill({ status: 503, json: { error: "settings: the cluster is not ready, retry" } });
      return route.fulfill({ json: { revision: state.revision, can_write: true, settings: state.rows } });
    }
    const key = decodeURIComponent(url.pathname.slice("/v1/settings/".length));
    const body = request.method() === "PUT" ? request.postDataJSON() : {};
    await sleep(state.delay);
    if (state.refuse) return route.fulfill({ status: state.refuse, json: { error: "settings: the cluster is not ready, retry" } }).catch(() => {});
    if (body.revision !== undefined && body.revision !== state.revision) return route.fulfill({ status: 409, json: { error: "settings changed" } });
    state.revision++;
    state.writes.push([key, body.value]);
    state.rows = state.rows.map(row => row.key === key ? { ...row, value: body.value ?? row.file_value, source: body.value === undefined ? "file" : "stored" } : row);
    if (state.downAfterWrite) state.down = true;
    return route.fulfill({ json: {} }).catch(() => {});
  };
  return state;
}

// Runs every check in its own window, then names all that failed.
export async function settingsChecks({ browser, origin, post, snapshot }, checks) {
  const failures = [];
  const prefs = async () => (await snapshot()).prefs;
  const usual = { timezone: "Europe/London", sound: true, quietStart: "22:00", quietEnd: "07:00", checksPaused: false };

  async function check(name, run, { saved = {}, live = false, context: options = {}, path = "/settings/delivery" } = {}) {
    await post("/v1/hearth/settings", { ...usual, ...saved });
    const context = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
    const page = await context.newPage();
    page.setDefaultTimeout(6000);
    const limits = node();
    await page.route(url => url.pathname === "/v1/settings" || url.pathname.startsWith("/v1/settings/"), limits.handle);
    if (live) await page.route(url => url.pathname === "/v1/hearth", async route => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), demo: false } }).catch(() => {});
    });
    const tools = {
      page, context, limits,
      toggle: label => page.getByRole("switch", { name: label, exact: true }),
      zone: page.getByRole("combobox", { name: "Time zone", exact: true }),
      from: page.getByLabel("Quiet from", { exact: true }),
      until: page.getByLabel("Quiet until", { exact: true }),
      row: label => page.getByRole("form", { name: label }),
      alert: text => page.getByRole("alert").filter({ hasText: text }),
      // Slows or refuses preference writes without stopping them reaching the workshop.
      async prefWrites() {
        const writes = { delay: 0, refuse: 0, sent: [] };
        await page.route("**/v1/hearth/preferences", async route => {
          const refuse = writes.refuse;
          writes.refuse = 0;
          writes.sent.push(route.request().postDataJSON());
          await sleep(writes.delay);
          if (refuse) return route.fulfill({ status: 500, json: { error: "the node is busy" } }).catch(() => {});
          await route.continue().catch(() => {});
        });
        return writes;
      },
      async away() {
        await page.getByRole("link", { name: /^System settings/ }).click();
        await page.getByRole("heading", { name: "System settings", level: 1 }).waitFor();
      },
      back: () => page.getByRole("link", { name: "Back to Settings" }).click(),
    };
    try {
      await page.goto(origin + path);
      await page.getByRole("heading", { level: 1 }).waitFor();
      await run(tools);
      console.log(`ok    ${name}`);
    } catch (error) {
      failures.push(name);
      console.log(`FAIL  ${name}: ${error.message.split("\n").slice(0, 3).join(" | ")}`);
    }
    await context.close();
  }

  await checks({ check, prefs, usual, post });
  assert.deepEqual(failures, []);
}
