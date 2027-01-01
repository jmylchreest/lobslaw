// The Hobs page with real work: states, a request and Activity.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { assertHobAccessibility, quillsWork, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const main = page.getByRole("main");
  await page.goto(origin + "/bots/bracken");
  await page.getByRole("heading", { name: "Bracken", level: 1, exact: true }).waitFor();
  // The header's line under the name opens with the lead hob's role.
  const homeRole = await page.locator(".hb-room .room-head .meta").textContent();
  const railRows = await page.getByRole("navigation", { name: "Conversations", exact: true }).getByRole("group", { name: "Hobs", exact: true }).getByRole("link")
    .evaluateAll(rows => rows.map(row => row.getAttribute("aria-label").split(", ")).map(([name, status]) => ({ name, status })));
  await page.goto(origin + "/hobs");
  await page.getByRole("heading", { name: "Three hobs live here", level: 1, exact: true }).waitFor();
  // Chat and the cards agree on each hob's role and state.
  const cards = await main.getByRole("article").evaluateAll(all => Object.fromEntries(all.map(card =>
    [card.querySelector("h2").textContent, { role: card.querySelector("h2 + p").textContent, status: card.dataset.status.toLowerCase() }])));
  assert.ok(homeRole.startsWith(cards.Bracken.role), `chat says "${homeRole}", the card "${cards.Bracken.role}"`);
  assert.deepEqual(Object.keys(cards).sort(), railRows.map(row => row.name).sort());
  for (const { name, status } of railRows) assert.equal(cards[name].status, status, `the channel list and the card disagree on ${name}`);
  for (const name of ["Bracken", "Quill"]) await main.getByRole("article", { name, exact: true }).getByText("Ready for a job", { exact: true }).waitFor();

  // Quill's card carries its request, answered there in one click.
  const { report, request, deliveries } = await quillsWork({ post, snapshot });
  const quill = main.getByRole("article", { name: "Quill", exact: true });
  await quill.getByText("Quill wants to open Sample notebook", { exact: true }).waitFor();
  // It names the job by the server's lasting number, then its title.
  assert.ok(Number.isInteger(request.number) && request.number > 0, `the server gave the job no number: ${request.number}`);
  await expect(quill.getByText(new RegExp(`^HOB-${request.number} Inbox notebook check, paused `))).toBeVisible();
  await expect(quill).toHaveAttribute("data-status", "Needs you");
  await expect(page.locator(".hb-page-intro")).toHaveText("Two hobs need you.");
  await expect(quill.getByRole("link", { name: "Talk to Quill", exact: true })).toHaveAttribute("href", "/bots/quill");
  await expect(quill.getByRole("button", { name: "Ask why", exact: true })).toBeVisible();
  await assertHobAccessibility(page);
  // Activity runs newest first, the revision above the first version.
  const activity = main.getByRole("region", { name: /^(Today|Activity)$/ });
  const delivered = activity.getByRole("listitem").filter({ has: page.getByRole("link", { name: "Inbox reading check", exact: true }) });
  await expect(delivered).toHaveCount(2);
  assert.deepEqual(await delivered.getByRole("link").evaluateAll(links => links.map(link => link.getAttribute("href"))),
    deliveries.toReversed().map(d => `/inbox/${encodeURIComponent(d.id)}`), "the revision is not listed above the first version");
  for (const row of await delivered.all()) {
    await expect(row.getByText("Delivered", { exact: true })).toBeVisible();
    await expect(row.locator("time")).toHaveAttribute("datetime", /^\d{4}-\d{2}-\d{2}T/);
  }
  const asked = activity.getByRole("listitem").filter({ hasText: "Quill paused Inbox notebook check until you decide" });
  await asked.getByText("Needs you", { exact: true }).waitFor();
  const times = await activity.locator("time").evaluateAll(all => all.map(time => Date.parse(time.getAttribute("datetime"))));
  assert.ok(times.length >= 3, "the activity is missing rows");
  assert.deepEqual(times, times.toSorted((a, b) => b - a), "the activity is not newest first");
  await quill.getByRole("button", { name: "Approve once", exact: true }).click();
  await expect(quill.getByText("Quill wants to open Sample notebook", { exact: true })).toHaveCount(0);
  await expect(asked).toHaveCount(0);
  // The next heartbeat may already have delivered it; either proves the approval.
  const approved = (await snapshot()).jobs.find(j => j.id === request.id);
  assert.ok(approved.state === "working" ? approved.task === "sample-approved" : approved.state === "delivered", `the approved job is ${approved.state} with task ${approved.task}`);
  await delivered.first().getByRole("link").click();
  // The newest delivery opens the report at its newest version.
  await page.waitForURL(`${origin}/artifacts/${encodeURIComponent(report.id)}?version=2`);
  await page.getByRole("heading", { name: "Inbox reading check", level: 1, exact: true }).waitFor();
});
