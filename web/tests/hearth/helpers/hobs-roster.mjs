// A stand-in roster: the sample workshop cannot change hobs.
export const family = [["bracken", "Bracken", "Plans, hands off and brings answers back"], ["hazel", "Hazel", "Finds and checks sources"], ["quill", "Quill", "Turns notes into reports"]];
const hob = ([id, display_name, description], i, group_id = "hollow") => ({
  id, display_name, description, group_id, enabled: true, is_coordinator: i === 0, instructions: "", tools: [], may_message: [], revision: 1,
  created_at: `2026-01-${String(i + 1).padStart(2, "0")}T00:00:00Z`,
});
export const hobs = (count, group) => Array.from({ length: count }, (_, i) =>
  hob(family[i] ?? [`hob-${i}`, `Helper ${i}`, "Odd jobs"], i, group));
export const tools = [{ name: "web_search", description: "Find and compare sources" }, { name: "fetch_url", description: "Public pages only" },
  { name: "read_file", description: "Read, never change" }, { name: "post_hob_delivery", description: "Put finished work in Files" },
  { name: "github_merge", description: "Merge a pull request" }, { name: "memory_save", description: "Remember things" },
  { name: "current_time", description: "Check the time" }, { name: "watch_create", description: "Keep an eye on a page" }, { name: "inbox_list", description: "See what is waiting" },
  { name: "skill_view", description: "Read a skill" }, { name: "tidy-notes", description: "How to tidy notes", kind: "prose_skill" }];
// Statuses and words follow internal/gateway/rest_bots.go and internal/console/bots.go.
const FOREIGN = "that bot is not owned by this account";

export async function fakeRoster(page, { bots = hobs(3), groups = [{ id: "hollow", name: "Hollow Lane workshop", is_default: true }], demo = false } = {}) {
  const fake = { bots, writes: [], reads: 0, refuse: "", lost: false, gateway: "", unread: false, partial: false, hold: undefined, impact: { queued_jobs: 2, schedules: 1, held_jobs: 1 } };
  const json = (route, body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route(url => url.pathname === "/v1/hearth", async route => {
    if (route.request().method() !== "GET") return route.fallback();
    const response = await route.fetch();
    // The page may close while this is in flight.
    await response.json().then(now => route.fulfill({ response, json: { ...now, demo } })).catch(() => {});
  });
  await page.route("**/v1/groups", route => json(route, { groups: groups.map(g => ({ ...g, revision: 1, bots: fake.bots.filter(b => b.group_id === g.id).length, coordinator_bot_id: fake.bots.find(b => b.group_id === g.id && b.is_coordinator)?.id })) }));
  await page.route("**/v1/tools", route => json(route, { tools }));
  await page.route(url => url.pathname === "/v1/bots", route => fake.unread ? json(route, { error: "store unavailable" }, 503) : json(route, { bots: fake.bots }));
  await page.route(url => /^\/v1\/bots\/[^/]+$/.test(url.pathname), async route => {
    const request = route.request(), method = request.method(), url = new URL(request.url());
    const id = decodeURIComponent(url.pathname.split("/").pop());
    const found = () => fake.bots.find(b => b.id === id);
    if (method === "GET") {
      if (!url.searchParams.get("impact")) fake.reads++;
      if (fake.unread) return json(route, { error: "store unavailable" }, 503);
      if (!found()) return json(route, { error: FOREIGN }, 403);
      return json(route, url.searchParams.get("impact") ? fake.impact : found());
    }
    const body = method === "PATCH" ? request.postDataJSON() : undefined;
    fake.writes.push({ method, id, body });
    if (fake.hold) await fake.hold;
    const hobNow = found();
    if (!hobNow) return json(route, { error: FOREIGN }, 403);
    if (fake.refuse) return json(route, { error: fake.refuse }, 409);
    if (method === "DELETE") {
      const led = groups.find(g => g.id === hobNow.group_id && hobNow.is_coordinator);
      if (led) return json(route, { error: `revision conflict: "${id}" still leads the team "${led.name}"; give that team another coordinator or delete the team first` }, 409);
      // A proxy gives up whether or not the server deletes.
      if (fake.gateway) {
        if (fake.gateway === "late") setTimeout(() => { fake.bots = fake.bots.filter(b => b.id !== id); }, 1500);
        return json(route, { error: "gateway timeout" }, 504);
      }
      fake.bots = fake.bots.filter(b => b.id !== id);
      if (fake.partial) return json(route, { error: `bot "${id}" is deleted but its work was not fully cancelled: cancel schedules: timeout` }, 400);
      return fake.lost ? route.abort() : route.fulfill({ status: 204 });
    }
    if (body.revision !== hobNow.revision) return json(route, { error: "revision conflict: bot changed; reload before saving" }, 409);
    const saved = { ...hobNow, ...body, revision: hobNow.revision + 1 };
    fake.bots = fake.bots.map(b => b.id === id ? saved : b);
    return fake.lost ? route.abort() : json(route, saved);
  });
  return fake;
}
