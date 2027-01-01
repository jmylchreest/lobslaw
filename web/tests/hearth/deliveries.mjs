// Deliveries: old Inbox addresses, notes, and a report's versions as one.
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { expect } from "playwright/test";
import { assertHobAccessibility, quillsWork, workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post, snapshot }) => {
  // Slow, so it starts before the checks that need it.
  const quillsPart = quillsWork({ post, snapshot });
  const newPage = (viewport = { width: 1440, height: 950 }) => browser.newPage({ viewport, serviceWorkers: "block", timezoneId: "UTC" });
  const page = await newPage(), main = page.getByRole("main");
  const button = name => main.getByRole("button", { name, exact: true });
  const said = text => page.getByRole("status").filter({ hasText: text });
  const address = () => { const url = new URL(page.url()); return url.pathname + url.search; };
  const deliveries = async test => (await snapshot()).deliveries.filter(test);
  const note = async () => (await deliveries(d => d.id === "morning-note"))[0];
  const writes = "**/v1/hearth/deliveries/**";

  // Every old address still lands somewhere that means the same.
  for (const [from, to] of [
    ["/inbox", "/artifacts"], ["/inbox?filter=all", "/artifacts"], ["/inbox?filter=unread", "/artifacts?show=unread"], ["/inbox?filter=archived", "/artifacts?show=archived"],
    ["/inbox?filter=needs", "/"], ["/inbox?filter=needs&from=push", "/?from=push"], ["/inbox?filter=needs&report=support-report", "/"],
    ["/?report=support-report&version=1", "/bots/bracken?report=support-report&version=1"], ["/coordinator?report=support-report&version=1", "/bots/bracken?report=support-report&version=1"],
    ["/coordinator", "/bots/bracken"],
  ]) {
    await page.goto(origin + from);
    await expect.poll(address, { message: from }).toBe(to);
    await main.getByRole("heading", { level: 1 }).waitFor();
  }
  await page.goto(origin + "/inbox/nothing-here");
  await main.getByText("That delivery isn’t here.", { exact: true }).waitFor();
  await expect(main.getByRole("link", { name: "All files", exact: true })).toHaveAttribute("href", "/artifacts");

  // A note on a phone keeps the bottom bar and leads back.
  {
    const phone = await newPage({ width: 390, height: 844 });
    await phone.goto(origin + "/artifacts");
    await phone.getByRole("main").getByRole("link", { name: /^Your morning brief/ }).click();
    await phone.waitForURL(origin + "/inbox/morning-note");
    await phone.getByRole("heading", { name: "Your morning brief", level: 1, exact: true }).waitFor();
    assert.ok(await phone.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the note scrolls sideways on a phone");
    await expect(phone.getByRole("navigation", { name: "Sections", exact: true }).getByRole("link", { name: "Home", exact: true })).toBeInViewport();
    await phone.getByRole("link", { name: "All files", exact: true }).click();
    await phone.getByRole("heading", { name: "Files", level: 1, exact: true }).waitFor();
    await phone.close();
  }

  // Opening a note reads it. Marked unread by hand, it stays so.
  await expect.poll(async () => (await note()).read).toBe(true);
  await page.goto(origin + "/inbox/morning-note");
  await main.getByRole("heading", { name: "Your morning brief", level: 1, exact: true }).waitFor();
  await button("Mark unread").click();
  await button("Mark read").waitFor();
  assert.equal((await note()).read, false);
  await assertHobAccessibility(page);
  // A refused archive changes nothing and is still offered.
  await page.route(writes, route => route.fulfill({ status: 503, json: { error: "Deliveries are busy" } }));
  await button("Archive").click();
  await said("Deliveries are busy").waitFor();
  await expect(button("Archive")).toBeEnabled();
  assert.equal((await note()).archived, false);
  await page.unroute(writes);
  await button("Archive").click();
  await button("Restore").waitFor();
  assert.equal((await note()).archived, true);
  await button("Restore").click();
  await button("Archive").waitFor();
  assert.equal((await note()).archived, false);
  // Fast presses send one write each.
  {
    let sent = 0, release;
    const held = new Promise(resolve => { release = resolve; });
    await page.route(writes, async route => { sent++; await held; await route.fulfill({ status: 503, json: { error: "Deliveries are away" } }); });
    for (const name of ["Archive", "Mark read"]) await button(name).evaluate(el => { for (let press = 0; press < 3; press++) el.click(); });
    await page.waitForTimeout(500);
    release();
    await said("Deliveries are away").waitFor();
    assert.equal(sent, 2, "a fast press sent the same write again");
    await page.unroute(writes);
  }
  // A refused read is tried again while the note is open.
  {
    const waiting = await newPage();
    await waiting.clock.install();
    let sent = 0;
    await waiting.route(writes, route => ++sent === 1 ? route.fulfill({ status: 503, json: { error: "Deliveries are busy" } }) : route.continue());
    await waiting.goto(origin + "/inbox/morning-note");
    await waiting.getByRole("status").filter({ hasText: "Deliveries are busy" }).waitFor();
    assert.equal((await note()).read, false);
    await waiting.clock.runFor(11_000);
    await expect.poll(async () => (await note()).read).toBe(true);
    await waiting.close();
  }

  // A revised report is one entry, unread until opened.
  const { report, request, deliveries: [older, latest] } = await quillsPart;
  // Two requests would take the delivery card's place on Home.
  await expect.poll(async () => (await snapshot()).jobs.find(job => job.id === request.id).state, { timeout: 30_000 }).toBe("waiting");
  await post(`/v1/hearth/jobs/${encodeURIComponent(request.id)}`, { action: "deny" });
  const path = `/artifacts/${encodeURIComponent(report.id)}`;
  const versions = () => deliveries(d => d.artifact === report.id);
  const onHome = main.getByRole("link", { name: "Inbox reading check · 2 versions", exact: true }), inFiles = main.getByRole("link", { name: /^Inbox reading check/ });
  const showFiles = async show => {
    await page.goto(origin + "/artifacts" + show);
    await main.getByRole("heading", { name: "Files", level: 1, exact: true }).waitFor();
  };
  await showFiles("?show=unread");
  await expect(inFiles).toHaveCount(1);
  await expect(inFiles).toHaveAccessibleName(/version 2, .+, unread$/);
  // Unread shows nothing already read, and its count is the number listed.
  const unread = main.getByRole("listitem");
  await expect(unread).toHaveText([/Inbox reading check/, /What people keep asking us/]);
  await expect(unread.filter({ hasNot: page.getByText(", unread", { exact: true }) })).toHaveCount(0);
  await expect(main.getByRole("group", { name: "Show", exact: true }).getByRole("button", { name: /^Unread/ })).toHaveText(/2$/);
  await page.goto(origin);
  await expect(onHome).toHaveAttribute("href", `/inbox/${encodeURIComponent(latest.id)}`);
  // Opening the newest version reads the one it replaces.
  await onHome.click();
  await expect.poll(address).toBe(`${path}?version=2`);
  await main.getByRole("heading", { name: "Inbox reading check", level: 1, exact: true }).waitFor();
  await expect.poll(async () => (await versions()).map(d => d.read)).toEqual([true, true]);
  await main.getByText(/^Quill, /).waitFor();
  const revised = main.getByRole("heading", { name: /^(Requested changes|Revised findings)$/ });
  await expect(revised).toHaveText(["Requested changes", "Revised findings"]);
  await button("Download").click();
  for (const format of ["pdf", "csv"]) {
    const file = main.getByRole("link", { name: new RegExp(`^report\\.${format}`) });
    await expect(file).toHaveAttribute("href", `/v1/hearth${path}/2/${format}`);
    await expect(file).toHaveAttribute("download", `report.${format}`);
  }
  await page.keyboard.press("Escape");
  await assertHobAccessibility(page);
  // Keeping it says so, and focus moves off the button that went.
  const picker = main.getByLabel("Version", { exact: true });
  await button("Keep it").click();
  await said("Version 2 kept.").waitFor();
  await expect(button("Keep it")).toHaveCount(0);
  await expect(picker).toBeFocused();
  assert.equal((await snapshot()).artifacts.find(a => a.id === report.id).approved, 2);
  await assertHobAccessibility(page);
  await expect(picker.getByRole("option")).toHaveCount(2);
  await picker.selectOption("1");
  await expect.poll(address).toBe(`${path}?version=1`);
  await expect(revised).toHaveCount(0);
  // A narrow window asks in the full chat, about the version shown.
  await page.setViewportSize({ width: 1024, height: 950 });
  await expect(main.getByRole("link", { name: "Ask Quill", exact: true })).toHaveAttribute("href", `/bots/quill?report=${encodeURIComponent(report.id)}&version=1`);
  await page.setViewportSize({ width: 1440, height: 950 });

  // Archiving any version archives them all, or none when refused.
  const more = button("More actions");
  await page.route(writes, route => route.fulfill({ status: 503, json: { error: "Deliveries are busy" } }));
  await more.click();
  await button("Archive").click();
  await said("Deliveries are busy").waitFor();
  assert.deepEqual((await versions()).map(d => d.archived), [false, false], "a refused archive archived part of the report");
  await page.unroute(writes);
  const sent = [];
  let release;
  const held = new Promise(resolve => { release = resolve; });
  await page.route(writes, async route => { sent.push(route.request().postDataJSON()); await held; await route.continue(); });
  await more.click();
  await expect(button("Archive"), "a refused archive took away the retry").toBeEnabled();
  await button("Archive").click();
  await expect.poll(() => sent.length).toBe(1);
  await expect(button("Archive")).toHaveCount(0);
  await more.click();
  await expect(button("Archive"), "Archive could be pressed again while the report was updating").toBeDisabled();
  release();
  await said("Archived. It is under Archived in Files.").waitFor();
  await page.unroute(writes);
  assert.deepEqual(sent.map(body => body.versions?.length), [1], "the two versions were not archived together");
  assert.deepEqual((await versions()).map(d => d.archived), [true, true]);
  await showFiles("");
  await main.getByRole("link", { name: /^What people keep asking us/ }).waitFor();
  await expect(inFiles).toHaveCount(0);
  await page.goto(origin);
  await main.getByRole("region", { name: /^(New for you|Delivered today)$/ }).waitFor();
  await expect(onHome).toHaveCount(0);
  await showFiles("?show=archived");
  await expect(inFiles).toHaveCount(1);
  await inFiles.click();
  await more.click();
  await button("Restore").click();
  await said("Restored to Files.").waitFor();
  await showFiles("");
  await expect(inFiles).toHaveCount(1);

  // One report's versions never stay on the next.
  const go = to => page.evaluate(to => { history.pushState({}, "", to); dispatchEvent(new PopStateEvent("popstate", { state: history.state })); }, to);
  for (const [delivery, id, count] of [[latest.id, report.id, 2], ["support-report", "support-report", 1], [older.id, report.id, 2]]) {
    await go(`/inbox/${encodeURIComponent(delivery)}`);
    await expect.poll(address).toBe(`/artifacts/${encodeURIComponent(id)}?version=${delivery === older.id ? 1 : count}`);
    await expect(picker.getByRole("option")).toHaveCount(count);
  }
  for (const [id, title, count] of [["support-report", "What people keep asking us", 1], [report.id, "Inbox reading check", 2]]) {
    await go(`/artifacts/${encodeURIComponent(id)}`);
    await expect(main.getByRole("heading", { level: 1 })).toHaveText(title);
    await expect(picker.getByRole("option")).toHaveCount(count);
  }
  await go("/inbox/morning-note");
  await main.getByRole("heading", { name: "Your morning brief", level: 1, exact: true }).waitFor();
  await expect(picker).toHaveCount(0);

  // The PDF really is one.
  await go("/inbox/support-report");
  await button("Download").click();
  const download = page.waitForEvent("download");
  await main.getByRole("link", { name: /^support-report\.pdf/ }).click();
  assert.match((await readFile(await (await download).path())).subarray(0, 10).toString(), /^%PDF-1\.4/);
});
