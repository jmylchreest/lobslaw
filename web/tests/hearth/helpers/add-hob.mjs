// A workshop whose hobs, tools and replies each step decides.
export const EVERY = ["web_search", "fetch_url", "current_time", "watch_create", "inbox_list", "read_file", "post_hob_delivery",
  "github_repos", "github_pull_requests", "github_pull_request", "github_pull_request_diff", "github_file", "github_check_runs",
  "github_combined_status", "github_pull_request_commits", "github_pull_request_reviews", "github_pull_request_comments",
  "github_compare", "github_comment", "github_review", "github_create_branch", "github_commit", "github_open_pull_request"];
export const workshopOf = (browser, origin) => async (options = {}) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
  const world = { tools: EVERY, hobs: 3, made: [], sent: [], reply: "ok", look: "ok", hold: undefined, turns: 0 };
  await page.route("**/v1/tools", route => world.tools
    ? route.fulfill({ json: { tools: world.tools.map(name => ({ name })) } })
    : route.fulfill({ status: 503, json: { error: "tools offline" } }));
  await page.route("**/v1/groups", route => route.fulfill({ json: { groups: [{ id: "hollow", name: "Hollow Lane workshop", is_default: true, bots: world.hobs + world.made.length, revision: 1 }] } }));
  await page.route("**/v1/bots", async route => {
    if (route.request().method() === "POST") {
      const body = route.request().postDataJSON();
      world.sent.push(body);
      await world.hold;
      const hob = { ...body, enabled: true, revision: "1", tools: body.tools ?? [], may_message: [] };
      if (world.made.some(bot => bot.id === body.id)) return route.fulfill({ status: 409, json: { error: `claim conflict: bot "${body.id}" changed; read it again and retry` } });
      if (world.reply === "full") { world.hobs = 10; return route.fulfill({ status: 409, json: { error: "claim conflict: this workshop already has 10 hobs" } }); }
      // A newer and an older node say a write timed out differently.
      if (world.reply === "timeout") return route.fulfill({ status: 503, json: { error: "bots: couldn't confirm this was saved: timed out" } });
      if (world.reply === "timeout-old") return route.fulfill({ status: 400, json: { error: "bots: raft apply: timed out" } });
      if (world.reply === "refused") return route.fulfill({ status: 400, json: { error: "instructions are too long" } });
      if (world.reply === "refused-landed") { world.made.push(hob); return route.fulfill({ status: 400, json: { error: "timed out" } }); }
      if (world.reply === "lost-unmade") return route.abort();
      world.made.push(hob);
      if (world.reply === "lost-made") return route.abort();
      return route.fulfill({ json: hob });
    }
    // A page closing mid-read is not a fault.
    try {
      const response = await route.fetch(), payload = await response.json();
      await route.fulfill({ response, json: { bots: [...payload.bots, ...world.made] } });
    } catch (error) { if (!/disposed|closed/i.test(String(error))) throw error; }
  });
  await page.route("**/v1/bots/*", async route => {
    if (world.look === "down") return route.abort();
    const id = decodeURIComponent(new URL(route.request().url()).pathname.split("/").at(-1));
    const hob = world.made.find(bot => bot.id === id);
    if (hob) return route.fulfill({ json: hob });
    // The server answers 403, not 404, for an unknown ID.
    try {
      const response = await route.fetch();
      await route.fulfill(response.status() === 404 ? { status: 403, json: { error: "not permitted" } } : { response });
    } catch (error) { if (!/disposed|closed/i.test(String(error))) throw error; }
  });
  await page.route("**/v1/chat-turns**", route => {
    if (route.request().method() === "POST") world.turns++;
    return route.continue();
  });
  return { page, world };
};
