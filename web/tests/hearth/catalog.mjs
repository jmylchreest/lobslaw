// The hob catalogue, and the Hobs page with nothing to do.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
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
  // Phones and tablets keep a later hob's drawn portrait by its name.
  await catalog.setViewportSize({ width: 390, height: 844 });
  const chip = catalog.locator(".hb-chips a", { hasText: "Researcher" });
  await expect(chip.locator(".hb-portrait"), "the phone chip lost the drawn portrait").toHaveCount(1);
  const drawn = () => catalog.locator(".hb-room .room-head").evaluate(header => {
    const portrait = header.querySelector(":scope > svg.hb-portrait");
    return { shown: !!portrait && getComputedStyle(portrait).display !== "none" };
  });
  // Bare header icons hide up to 860px; the portrait must not.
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
  await quietTeam.getByRole("heading", { name: "Four hobs live here", level: 1, exact: true }).waitFor();
  // With no jobs, every card says its hob is ready.
  const quietCards = quietTeam.getByRole("article");
  await expect(quietCards).toHaveCount(4);
  for (const card of await quietCards.all()) await expect(card.getByText("Ready for a job", { exact: true })).toBeVisible();
  for (const action of ["Approve once", "Deny", "Review"]) await expect(quietTeam.getByRole("button", { name: action, exact: true })).toHaveCount(0);
  await catalog.close();
});
