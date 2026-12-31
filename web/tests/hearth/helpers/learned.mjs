// The proposals waiting and the replies each step decides.
// "listed" is an older list than the ideas themselves.
export const proposal = (id, over = {}) => ({ id: `skill:${id}`, name: id, author: "bot:pip", revision: "9007199254740993", digest: `digest-${id}`,
  active: false, origin: "review", description: `How to ${id}.`, body: `Steps for ${id}.`, files: {}, turnId: "turn-1", ...over });
export const workshopOf = (browser, origin) => async (rows, options = {}) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block", timezoneId: "UTC", ...options });
  const world = { rows, detail: {}, decisions: [], reply: "ok", hold: undefined, list: "ok" };
  await page.route("**/v1/learned-reviews", route => world.list === "ok" ? route.fulfill({ json: { reviews: (world.listed ?? world.rows).map(({ warnings: _, ...row }) => row) } })
    : route.fulfill({ status: 503, json: { error: "reviews offline" } }));
  await page.route("**/v1/learned-reviews/**", async route => {
    const parts = new URL(route.request().url()).pathname.split("/");
    const id = decodeURIComponent(parts[3]), row = world.rows.find(r => r.id === id);
    if (parts[4] !== "decide") return row ? route.fulfill({ json: world.detail[id] ?? row }) : route.fulfill({ status: 409, json: { error: "proposal changed or already decided; reload before reviewing again" } });
    world.decisions.push({ id, ...route.request().postDataJSON() });
    await world.hold;
    const { digest, revision } = route.request().postDataJSON();
    if (typeof world.reply === "function") return world.reply(route, world.decisions.length);
    if (world.reply === "broken") return route.fulfill({ status: 500, json: { error: "disk full" } });
    if (world.reply === "lost-unmade") return route.abort();
    if (world.reply === "elsewhere" || !row || row.digest !== digest || row.revision !== revision) {
      if (world.reply === "elsewhere") world.rows = world.rows.filter(r => r.id !== id);
      return route.fulfill({ status: 409, json: { error: "proposal changed or already decided; reload before reviewing again" } });
    }
    world.rows = world.rows.filter(r => r.id !== id);
    world.listed = undefined;
    if (world.reply === "lost-made") return route.abort();
    return route.fulfill({ json: { message: route.request().postDataJSON().approve ? "Approval recorded." : "Proposal denied and archived." } });
  });
  await page.goto(origin + "/learned");
  return { page, world };
};
