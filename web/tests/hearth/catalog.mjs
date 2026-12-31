// The hob catalogue, and the Hobs page with nothing to do.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin }) => {
  // Add hobs against controlled tool discovery and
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
  await catalog.getByRole("heading", { name: "Who would you like?", level: 1, exact: true }).waitFor();
  const who = catalog.getByRole("group", { name: "Who to add" });
  // Six starters and your own; add-hob.mjs checks what each says.
  await expect(who.getByRole("button")).toHaveCount(7);
  await catalog.getByRole("alert").filter({ hasText: "Tools could not be listed." }).waitFor();
  assert.ok(await catalog.getByRole("button", { name: "Welcome Researcher in" }).isDisabled());
  await catalog.locator("summary", { hasText: "Role and instructions" }).click();
  const researcherInstructions = await catalog.getByLabel("Instructions", { exact: true }).inputValue();
  assert.match(researcherInstructions, /^Investigate the user's question\./);
  toolUnavailable = false;
  await catalog.getByRole("button", { name: "Try again" }).click();
  await catalog.locator(".hb-add-hob-panel").getByText("Search the web.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Welcome Researcher in" }).click();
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
  const reviewer = catalog.getByRole("group", { name: "Who to add" }).getByRole("button", { name: /^Code Reviewer/ });
  await reviewer.click();
  await catalog.getByText("Connect one of its tools first.", { exact: true }).waitFor();
  assert.ok(await catalog.getByRole("button", { name: "Welcome Code Reviewer in" }).isDisabled());
  availableTools = ["github_repos", "github_pull_request", "github_pull_request_diff", "github_file"];
  await catalog.goto(origin + "/bots/new?starter=Code+Reviewer");
  await catalog.getByText("List GitHub repositories, read a pull request, read pull request changes and read a GitHub file.", { exact: true }).waitFor();
  await catalog.getByRole("button", { name: "Welcome Code Reviewer in" }).click();
  await catalog.waitForURL(origin + "/bots/code-reviewer");
  assert.deepEqual(created.tools, availableTools);
  assert.equal(created.description, "Review pull requests against the repo's rules");
  assert.match(created.instructions, /AGENTS\.md, CLAUDE\.md, CONTRIBUTING\.md/);
  await expect(catalog.getByRole("textbox", { name: "Message", exact: true })).toHaveValue(/Ask me for a PR link/);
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
