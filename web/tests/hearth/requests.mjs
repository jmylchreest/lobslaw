// Requests for your approval, in chat and on Home.
import assert from "node:assert/strict";
import { expect } from "playwright/test";
import { workshop } from "./workshop.mjs";

await workshop(async ({ browser, origin, post }) => {
  // Answered first, so only the requests asked for below are waiting.
  await post("/v1/hearth/jobs/pricing-scan", { action: "approve" });
  // Approvals: the waiting hob's own thread carries its request, and a real task is reviewed on its page.
  const approvalsContext = await browser.newContext({ viewport: { width: 1440, height: 950 }, serviceWorkers: "block", timezoneId: "UTC" });
  const approvalsPage = await approvalsContext.newPage();
  await approvalsPage.goto(origin);
  const asked = await approvalsPage.evaluate(() => fetch("/v1/hearth/jobs", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ request: "second-sample", title: "Second pricing scan", outcome: "Check the last source [sample approval]", bot: "fern", team: "hollow", context: "", formats: [] }) }).then(r => r.ok));
  assert.ok(asked, "could not ask Fern for another sample request");
  await approvalsPage.goto(origin + "/bots/fern");
  const fernRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Fern wants to open Sample notebook", exact: true });
  await fernRequest.getByText("Read-only, for Second pricing scan only. The job is paused.", { exact: true }).waitFor();
  const fernApprove = fernRequest.getByRole("button", { name: "Approve once", exact: true });
  await expect(fernApprove).toHaveAccessibleDescription("Fern wants to open Sample notebook");
  await fernApprove.click();
  await fernRequest.waitFor({ state: "detached" });

  // Pip's task is mocked. A real task only ever offers Review, and Ask why.
  const pipTask = { id: "review-task", actor: "bot:pip", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", createdAt: new Date().toISOString(),
    operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["reads"] } };
  await approvalsContext.route("**/v1/task-approvals?**", route => route.fulfill({ json: { records: [pipTask] } }));
  await approvalsPage.goto(origin + "/bots/pip");
  const pipRequest = approvalsPage.getByRole("main").getByRole("region", { name: "Pip needs your approval", exact: true });
  await pipRequest.getByRole("link", { name: "Review", exact: true }).waitFor();
  assert.deepEqual(await pipRequest.getByRole("button").allInnerTexts(), ["Ask Pip why"]);
  await approvalsPage.goto(origin);
  const pipCard = approvalsPage.getByRole("main").getByRole("article", { name: "Pip needs your approval", exact: true });
  await expect(pipCard.getByRole("link", { name: "Review", exact: true })).toHaveAttribute("href", "/approvals/review-task");
  assert.equal(await pipCard.getByRole("button", { name: "Approve once", exact: true }).count(), 0);
  await approvalsContext.close();
});
