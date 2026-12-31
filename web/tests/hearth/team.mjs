// The Team page, the hob catalogue and a hob's own page.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, pipsWork, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  await page.goto(origin + "/bots/bracken");
  await page.getByRole("heading", { name: "Bracken", level: 1, exact: true }).waitFor();
  // The header's line under the name opens with the lead hob's role.
  const homeRole = await page.locator(".hb-room .room-head .meta").textContent();
  const railRows = await page.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("group", { name: "Hobs", exact: true }).getByRole("link")
    .evaluateAll(rows => rows.map(row => row.getAttribute("aria-label").split(", ")).map(([name, status]) => ({ name, status })));
  await page.goto(origin + "/hobs");
  await page.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
  // Chat and the Team cards word a hob's role the same way, and the cards agree with the channel list on each status.
  const rosterRows = await page.getByRole("main").getByRole("article").evaluateAll(cards => Object.fromEntries(cards.map(card => [
    card.querySelector("h2").textContent,
    { role: card.querySelector("h2 + p").textContent, status: card.querySelector(".hb-team-chip").textContent },
  ])));
  assert.ok(homeRole.startsWith(rosterRows.Bracken.role), `chat says "${homeRole}", the Team card "${rosterRows.Bracken.role}"`);
  assert.deepEqual(Object.keys(rosterRows).sort(), railRows.map(row => row.name).sort());
  for (const { name, status } of railRows) assert.equal(rosterRows[name].status.toLowerCase(), status, `channel list and Team card disagree on ${name}`);
  for (const name of ["Bracken", "Pip"]) {
    await page.getByRole("article", { name, exact: true }).getByText("Available", { exact: true }).waitFor();
  }

  // Slow, so it starts before the checks that need it.
  const pipsPart = pipsWork({ post, snapshot });

  // Exercise the NewBot component against controlled tool discovery and
  // creation results. Its suggested first task must remain an unsent draft.
  const catalog = await browser.newPage({ serviceWorkers: "block" });
  let created;
  let toolUnavailable = true;
  let availableTools = ["web_search"];
  let sentTurns = 0;
  await catalog.route("**/v1/tools", route => toolUnavailable
    ? route.fulfill({ status: 503, json: { error: "tools offline" } })
    : route.fulfill({ json: { tools: availableTools.map(name => ({ name })) } }));
  await catalog.route("**/v1/bots", async route => {
    if (route.request().method() === "POST") {
      created = { ...route.request().postDataJSON(), enabled: true, revision: "1" };
      return route.fulfill({ json: created });
    }
    const response = await route.fetch();
    const payload = await response.json();
    await route.fulfill({ response, json: { bots: created ? [...payload.bots, created] : payload.bots } });
  });
  await catalog.route("**/v1/bots/researcher", route => route.fulfill({ json: created }));
  await catalog.route("**/v1/bots/code-reviewer", route => route.fulfill({ json: created }));
  await catalog.route("**/v1/chat-turns**", route => {
    if (route.request().method() === "POST") sentTurns++;
    return route.continue();
  });
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("heading", { name: "Hob catalog", exact: true }).waitFor();
  const cards = catalog.locator(".hb-catalog-card");
  assert.equal(await cards.count(), 6);
  for (const [name, description, tools] of [
    ["Researcher", "Finds reliable sources and brings you clear answers.", ["Search the web", "Read a web page", "Check the time"]],
    ["Daily Brief", "Summarises what needs your attention and suggests a next step.", ["Check its inbox", "Check the time"]],
    ["Report Writer", "Turns your notes into a clear report with practical next steps.", ["Read a file", "Send to Files"]],
    ["Watchkeeper", "Watches a source and flags changes that matter to you.", ["Read a web page", "Set up a watch", "Check the time"]],
    ["Code Reviewer", "Checks pull requests for bugs, security risks and missing tests.", ["List GitHub repositories", "List pull requests", "Read a pull request", "Read pull request changes", "Read a GitHub file", "Read check runs", "Read commit status", "Read pull request commits", "Read pull request reviews", "Read pull request comments", "Compare GitHub refs", "Comment on GitHub", "Review on GitHub"]],
    ["Code Engineer", "Prepares bounded file changes on its own branch and opens a pull request.", ["List GitHub repositories", "List pull requests", "Read a pull request", "Read pull request changes", "Read a GitHub file", "Read check runs", "Read commit status", "Read pull request commits", "Read pull request reviews", "Read pull request comments", "Compare GitHub refs", "Create a GitHub branch", "Commit GitHub changes", "Open a pull request"]],
  ]) {
    const card = cards.filter({ has: catalog.getByRole("heading", { name, exact: true }) });
    assert.equal(await card.locator(":scope > p").textContent(), description);
    assert.deepEqual(await card.getByRole("listitem").allTextContents(), tools);
  }
  assert.doesNotMatch((await cards.allTextContents()).join(" "), /Investigate the user's question|Disclose missing sources|Preserve source links|State exactly what you observed|Read the repository's own rules first/);
  await catalog.getByRole("button", { name: "Choose Researcher" }).click();
  await catalog.getByRole("heading", { name: "Make Researcher yours" }).waitFor();
  assert.equal(await catalog.getByLabel("Display name").inputValue(), "Researcher");
  const researcherInstructions = await catalog.getByLabel("Instructions", { exact: true }).inputValue();
  assert.match(researcherInstructions, /^Investigate the user's question\./);
  await catalog.getByText("Could not load this node’s tools.").waitFor();
  assert.ok(await catalog.getByRole("button", { name: "Create agent" }).isDisabled());
  await catalog.getByRole("button", { name: /Back to catalog/ }).click();
  await catalog.getByRole("button", { name: "Make your own", exact: true }).click();
  assert.equal(await catalog.getByLabel("Display name").inputValue(), "");
  assert.equal(await catalog.getByLabel("Instructions", { exact: true }).inputValue(), "");
  await catalog.getByRole("button", { name: /Back to catalog/ }).click();
  await catalog.getByRole("button", { name: "Choose Researcher" }).click();
  toolUnavailable = false;
  await catalog.getByRole("button", { name: "Retry tools" }).click();
  await catalog.getByText("Available here: Search the web.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Create agent" }).click();
  await catalog.waitForURL(origin + "/bots/researcher");
  await catalog.getByRole("heading", { name: "Researcher", exact: true }).waitFor();
  const firstTask = await catalog.getByRole("textbox", { name: "Message", exact: true }).inputValue({ timeout: 8000 });
  assert.match(firstTask, /^Research a topic I give you\./);
  assert.deepEqual(created.tools, ["web_search"]);
  assert.equal(created.instructions, researcherInstructions);
  assert.equal(sentTurns, 0);
  // Hobs after the first three have a drawn portrait, which the phone's chip and the tablet's header keep beside the name.
  await catalog.setViewportSize({ width: 390, height: 844 });
  const chip = catalog.locator(".hb-chips a", { hasText: "Researcher" });
  await expect(chip.locator(".hb-portrait"), "the phone chip lost the drawn portrait").toHaveCount(1);
  const drawn = () => catalog.locator(".hb-room .room-head").evaluate(header => {
    const portrait = header.querySelector(":scope > svg.hb-portrait");
    return { shown: !!portrait && getComputedStyle(portrait).display !== "none" };
  });
  // Bare header icons stay hidden up to 860px, so the portrait must hold there too.
  await catalog.setViewportSize({ width: 760, height: 844 });
  assert.ok((await drawn()).shown, "the drawn portrait was hidden in the tablet chat header");
  await catalog.setViewportSize({ width: 1280, height: 720 });
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("button", { name: "Choose Code Reviewer", exact: true }).click();
  await catalog.getByRole("heading", { name: "Make Code Reviewer yours", exact: true }).waitFor();
  await catalog.getByText("Connect a suggested tool before creating this starter.", { exact: true }).waitFor();
  assert.ok(await catalog.getByRole("button", { name: "Create agent", exact: true }).isDisabled());
  availableTools = ["github_repos", "github_pull_request", "github_pull_request_diff", "github_file"];
  await catalog.goto(origin + "/bots/new");
  await catalog.getByRole("button", { name: "Choose Code Reviewer", exact: true }).click();
  await catalog.getByText("Available here: List GitHub repositories, Read a pull request, Read pull request changes, Read a GitHub file.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Create agent", exact: true }).click();
  await catalog.waitForURL(origin + "/bots/code-reviewer");
  assert.deepEqual(created.tools, availableTools);
  assert.equal(created.description, "Review pull requests against the repo's rules");
  assert.match(created.instructions, /AGENTS\.md, CLAUDE\.md, CONTRIBUTING\.md/);
  assert.match(await catalog.getByRole("textbox", { name: "Message", exact: true }).inputValue(), /Ask me for a PR link/);
  assert.equal(sentTurns, 0);
  await catalog.route(url => url.pathname === "/v1/hearth", async route => {
    const response = await route.fetch();
    const snapshot = await response.json();
    await route.fulfill({ response, json: { ...snapshot, jobs: [] } });
  });
  await catalog.goto(origin + "/hobs");
  const quietTeam = catalog.getByRole("main");
  await quietTeam.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
  // With no jobs nobody is working or waiting on you: the summary says so, and every card offers new work instead.
  await quietTeam.getByText("Bracken, Fern, Pip and Code Reviewer are free for new work.", { exact: true }).waitFor();
  const quietCards = quietTeam.getByRole("article");
  await expect(quietCards).toHaveCount(4);
  for (const card of await quietCards.all()) await expect(card.getByRole("button", { name: /^Give .+ a job$/ })).toBeVisible();
  for (const action of ["Approve once", "Deny", "Review"]) await expect(quietTeam.getByRole("button", { name: action, exact: true })).toHaveCount(0);
  await catalog.close();

  // The Team page with a report from Pip, its revision and a request.
  {
    const teamContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const teamPage = await teamContext.newPage();
    const { report, request, deliveries } = await pipsPart;
    await teamPage.goto(origin);
    // Team: Pip's card carries the same request, answered in one click as the sample allows.
    await teamPage.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Team", exact: true }).click();
    await teamPage.getByRole("heading", { name: "Your team", level: 1, exact: true }).waitFor();
    const pipCard = teamPage.getByRole("article", { name: "Pip", exact: true });
    await pipCard.getByText("Pip wants to open Sample notebook", { exact: true }).waitFor();
    // The work block names the job by the server's lasting number, then its title.
    assert.ok(Number.isInteger(request.number) && request.number > 0, `the server gave the job no number: ${request.number}`);
    await expect(pipCard.locator(".hb-team-title")).toHaveText(`HOB-${request.number}Inbox notebook check`);
    await expect(pipCard.locator(".hb-team-title .hb-team-number")).toHaveText(`HOB-${request.number}`);
    await pipCard.getByText(/^Paused /).waitFor();
    await pipCard.getByText("Needs you", { exact: true }).waitFor();
    await expect(pipCard.getByRole("link", { name: "Message Pip", exact: true })).toHaveAttribute("href", "/bots/pip");
    await expect(pipCard.getByRole("button", { name: "Ask why", exact: true })).toBeVisible();
    await assertHobAccessibility(teamPage);
    // The Activity timeline runs newest first: the request, then the revision's delivery above the first version's.
    const activity = teamPage.getByRole("complementary", { name: "Activity", exact: true });
    const delivered = activity.getByRole("listitem").filter({ has: teamPage.getByRole("link", { name: "Inbox reading check", exact: true }) });
    await expect(delivered).toHaveCount(2);
    assert.deepEqual(await delivered.getByRole("link").evaluateAll(links => links.map(link => link.getAttribute("href"))),
      deliveries.toReversed().map(d => `/inbox/${encodeURIComponent(d.id)}`), "the revision is not listed above the first version");
    for (const row of await delivered.all()) {
      await expect(row.getByText("Delivered", { exact: true })).toBeVisible();
      await expect(row.locator("time")).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
    }
    const asked = activity.getByRole("listitem").filter({ hasText: "Pip paused Inbox notebook check until you decide" });
    await asked.getByText("Needs you", { exact: true }).waitFor();
    const times = await activity.locator("time").evaluateAll(els => els.map(el => Date.parse(el.getAttribute("datetime"))));
    assert.ok(times.length >= 3, "the activity is missing rows");
    assert.deepEqual(times, times.toSorted((a, b) => b - a), "the activity is not newest first");
    await pipCard.getByRole("button", { name: "Approve once", exact: true }).click();
    await expect(pipCard.getByText("Pip wants to open Sample notebook", { exact: true })).toHaveCount(0);
    await expect(asked).toHaveCount(0);
    // The sample worker delivers an approved job on its next heartbeat, which clears its task, so either state proves the approval.
    const approved = (await snapshot()).jobs.find(j => j.id === request.id);
    assert.ok(approved.state === "working" ? approved.task === "sample-approved" : approved.state === "delivered", `the approved job is ${approved.state} with task ${approved.task}`);
    await delivered.first().getByRole("link").click();
    // The newest delivery opens the report at its newest version.
    await teamPage.waitForURL(`${origin}/artifacts/${encodeURIComponent(report.id)}?version=2`);
    await teamPage.getByRole("heading", { name: "Inbox reading check", level: 1, exact: true }).waitFor();
    await teamContext.close();
  }

  // A stubbed Pip with mutable state stands in for the server: a write carrying a stale revision gets a 409,
  // so switching off and back on only works if the roster was refreshed between the two writes.
  {
    const deletePage = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
    const pip = { enabled: true, revision: 1, deleted: false, listFails: false, holdList: null, staleBots: null, marker: "", captured: null };
    const pipBot = () => ({ id: "pip", display_name: "Pip", description: "Writing and reports", enabled: pip.enabled, is_coordinator: false, group_id: "hollow", instructions: "", tools: [], may_message: [], revision: pip.revision });
    const hobs = [
      { id: "bracken", display_name: "Bracken", description: "Briefs & triage", enabled: true, is_coordinator: true, group_id: "hollow", instructions: "", tools: [], may_message: [], revision: 1 },
      { id: "fern", display_name: "Fern", description: "Research", enabled: true, is_coordinator: false, group_id: "hollow", instructions: "", tools: [], may_message: [], revision: 1 },
    ];
    const revisions = [];
    await deletePage.route(url => url.pathname === "/v1/bots", async route => {
      // Only the first read is held; later reads fall through to the failed or normal branch.
      const hold = pip.holdList; pip.holdList = null;
      // Signal arrival before waiting on the hold, so the write starts with the read in flight.
      if (hold) { pip.captured?.(); await hold; await route.fulfill({ json: { bots: pip.staleBots } }); }
      else if (pip.listFails) await route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "roster unavailable" }) });
      else await route.fulfill({ json: { bots: pip.deleted ? hobs : [...hobs, pipBot()] } });
    });
    await deletePage.route(url => url.pathname === "/v1/bots/pip", async route => {
      const request = route.request();
      if (request.method() === "GET" && new URL(request.url()).searchParams.get("impact") === "delete") {
        await route.fulfill({ json: { queued_jobs: 2, schedules: 1, held_jobs: 1 } });
      } else if (request.method() === "GET") {
        await route.fulfill({ json: pipBot() });
      } else if (request.method() === "PATCH") {
        const patch = JSON.parse(request.postData() || "{}");
        revisions.push(patch.revision);
        if (patch.revision !== pip.revision) await route.fulfill({ status: 409, contentType: "application/json", body: JSON.stringify({ error: "revision clash" }) });
        else { pip.enabled = patch.enabled ?? pip.enabled; pip.revision += 1; await route.fulfill({ json: pipBot() }); }
      } else if (request.method() === "DELETE") {
        pip.deleted = true;
        await route.fulfill({ status: 204 });
      } else {
        await route.fallback();
      }
    });
    // Renaming the seeded group while the marker is set marks the read that carried it.
    await deletePage.route(url => url.pathname === "/v1/groups", async route => {
      const response = await route.fetch();
      const original = await response.json();
      const groups = original.groups.map(g => g.id === "hollow" ? { ...g, name: pip.marker || g.name } : g);
      await route.fulfill({ response, json: { ...original, groups } });
    });
    // The snapshot is taken before the write, so the read that lands after one carries the older roster.
    // Each hold sets a unique marker; settle() waits for it to prove the stale read applied.
    let heldReads = 0;
    const holdStaleRead = async () => {
      let release;
      pip.staleBots = pip.deleted ? hobs : [...hobs, pipBot()];
      pip.marker = `Hollow ${++heldReads}`;
      const captured = new Promise(resolve => { pip.captured = resolve; });
      pip.holdList = new Promise(r => { release = r; });
      await deletePage.evaluate(() => window.dispatchEvent(new Event("lobslaw:chat-completed")));
      await captured;
      return async () => {
        release();
        // The marker shows only once the held read's loadContext has committed its groups.
        await deletePage.locator(".hb-workshop-name").filter({ hasText: pip.marker }).waitFor();
        pip.marker = "";
      };
    };
    await deletePage.goto(origin + "/hobs/pip");
    const working = deletePage.locator('[aria-labelledby="hob-working"]');
    await working.waitFor();
    await expect(working).toHaveAttribute("aria-checked", "true");
    // A failed roster re-read must not clobber the switch state the write itself reported.
    pip.listFails = true;
    const settleSwitch = await holdStaleRead();
    // The switch must reflect the write's own result, and the second write must carry the revision the server just issued.
    await working.click();
    await expect(working).toHaveAttribute("aria-checked", "false");
    // The stale read lands only now, after the write landed; the switch must not flip back on.
    await settleSwitch();
    await expect(working).toHaveAttribute("aria-checked", "false");
    pip.listFails = false;
    await working.click();
    await expect(working).toHaveAttribute("aria-checked", "true");
    assert.deepEqual(revisions, [1, 2], "switching back on sent a stale revision");
    // Deleting must state what the server really cancels: queued work and schedules, with held work left to finish.
    await deletePage.getByRole("button", { name: "Delete hob…", exact: true }).click();
    await expect(deletePage.getByText("2 queued jobs and 1 schedule will be cancelled")).toBeVisible();
    await expect(deletePage.getByText("1 job already under way is left to finish")).toBeVisible();
    const settleDelete = await holdStaleRead();
    await deletePage.getByRole("button", { name: "Delete hob", exact: true }).click();
    await deletePage.waitForURL(origin + "/hobs");
    // The stale read lands only now, after the delete landed; the hob must not return to the team.
    await settleDelete();
    await expect(deletePage.locator('article[aria-labelledby="team-pip"]')).toHaveCount(0);
    // Going back to the deleted hob's profile in the same session must not bring it back either.
    await deletePage.goBack();
    await deletePage.waitForURL(origin + "/hobs/pip");
    await expect(deletePage.getByRole("heading", { name: "Pip", exact: true })).toHaveCount(0);
    await deletePage.close();
  }
});
