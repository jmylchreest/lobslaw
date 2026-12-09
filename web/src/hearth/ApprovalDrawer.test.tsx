import { expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import type { TaskApproval } from "../api";
import { TaskCard } from "../routes/TaskApprovals";
import { answerSample, ApprovalDrawer, ApprovalDrawerProvider, CHANGED_NOTICE, PendingRequestCard, recheck, RequestActions } from "./ApprovalDrawer";
import type { Job } from "./model";
import { requestCopy } from "./presentation";

const task = (fields: Partial<TaskApproval> = {}): TaskApproval => ({
  id: "task-1", actor: "bot:fern", revision: "3", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-09T11:00:00Z",
  operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["network", "untrusted"] },
  ...fields,
} as TaskApproval);
const job = (fields: Partial<Job> = {}): Job => ({ id: "scan", title: "Pricing scan", outcome: "", bot: "fern", team: "ours", context: "", formats: [], created: "2026-12-09T11:00:00Z", state: "waiting", task: "task-1", ...fields });
const render = (node: React.ReactNode, drawer = true) => renderToStaticMarkup(<MemoryRouter>
  {drawer ? <ApprovalDrawerProvider decideSample={async () => {}} announce={() => {}} botName={id => id}>{node}</ApprovalDrawerProvider> : node}
</MemoryRouter>);
const buttons = (html: string) => [...html.matchAll(/<button[^>]*>(.*?)<\/button>/gs)].map(match => match[1].replace(/<[^>]+>/g, "").trim()).filter(Boolean);
const hobName = (id: string) => id.charAt(0).toUpperCase() + id.slice(1);

it.each([
  ["a grantable operation with risk labels", task()],
  ["a budget extension", task({ operation: { action: "budget", summary: "More tool calls", requiresBudgetExtension: true } })],
  ["an uncertain outcome", task({ state: "TASK_APPROVAL_STATE_OUTCOME_UNKNOWN", recoverable: true })],
])("offers every decision the task page offers for %s, and nothing more", (_, record) => {
  const page = render(<TaskCard task={record} reload={() => {}} actorName="Fern" />, false);
  const drawer = render(<ApprovalDrawer request={{ task: record.id, bot: "fern", heading: "Fern needs your approval" }} botName={hobName} onClose={() => {}} initial={record} />, false);
  expect(buttons(page).length).toBeGreaterThan(1);
  expect(buttons(drawer)).toEqual(buttons(page));
  // Including the exact operation, word for word.
  if (record.operation?.resource) expect(drawer).toContain(`${record.operation.action} ${record.operation.resource}`);
});

it("is a dialog named by the request, with focus starting on that name", () => {
  const html = render(<ApprovalDrawer request={{ task: "task-1", bot: "fern", heading: "Fern needs your approval" }} botName={hobName} onClose={() => {}} initial={task()} />, false);
  const [, labelledBy] = html.match(/<dialog class="hb-drawer" aria-labelledby="([^"]+)" aria-busy="false">/)!;
  expect(html).toContain(`<h2 id="${labelledBy}" tabindex="-1">Fern needs your approval</h2>`);
  expect(html).toContain('aria-label="Close"');
  const loading = render(<ApprovalDrawer request={{ task: "task-1", bot: "fern", heading: "Fern needs your approval" }} botName={hobName} onClose={() => {}} />, false);
  expect(loading).toContain('aria-busy="true"');
  expect(buttons(loading)).toEqual([]);
});

it("never answers a real task in one click outside the drawer", () => {
  const real = [
    render(<RequestActions bot="fern" name="Fern" job={job()} approval={task()} fallback="/jobs/scan" />),
    render(<RequestActions bot="fern" name="Fern" approval={task()} task="task-1" fallback="/approvals/task-1" />),
    // Even in the sample workshop, a job with a real task record goes to review.
    render(<RequestActions bot="fern" name="Fern" job={job()} approval={task()} demo fallback="/jobs/scan" />),
    render(<PendingRequestCard bot="fern" name="Fern" job={job()} approval={task()} at={0} />),
    render(<PendingRequestCard bot="fern" name="Fern" approval={task()} at={0} />),
    render(<RequestActions bot="fern" name="Fern" job={job()} fallback="/jobs/scan" />, false),
  ];
  for (const html of real) {
    expect(html).not.toMatch(/Approve|Deny|Allow/);
    expect(buttons(html).concat(html.includes(">Review</a>") ? ["Review"] : [])).toEqual(["Review"]);
  }
});

it("keeps the sample workshop's one-click answer, under the same words as every surface", () => {
  const sample = job({ id: "pricing-scan", title: "Competitor pricing scan", task: "sample" });
  const html = render(<PendingRequestCard bot="fern" name="Fern" job={sample} demo at={Date.parse("2026-12-09T11:00:00Z")} />);
  const copy = requestCopy({ name: "Fern", job: sample, demo: true });
  expect(html).toContain(`>${copy.heading}</h3><div class="hb-request-strip"><p id=`);
  expect(html).toContain(copy.detail);
  expect(buttons(html)).toEqual(["Approve once", "Deny"]);
  // Without the Hearth's drawer and sample action, it links to the job page instead.
  expect(render(<RequestActions bot="fern" name="Fern" job={sample} demo fallback="/jobs/pricing-scan" />, false)).toMatch(/href="\/jobs\/pricing-scan"[^>]*>Review<\/a>/);
});

it("words a request the same way wherever it shows", () => {
  expect(requestCopy({ name: "Fern", job: job(), approval: task() })).toEqual({ heading: "Fern needs your approval", detail: "Open the pricing page. Pricing scan is paused until you decide." });
  expect(requestCopy({ name: "Fern", approval: task({ operation: { action: "tool:web_fetch", resource: "https://example.com" } }) }))
    .toEqual({ heading: "Fern needs your approval", detail: "tool:web_fetch https://example.com. The task is paused until you decide." });
  expect(requestCopy({ name: "Fern", job: job({ state: "uncertain" }) }).heading).toBe("Fern’s last step may have run");
  expect(requestCopy({ name: "Fern", job: job({ task: "sample" }), demo: false }).heading).toBe("Fern needs your approval");
});

it("names the hob the record says is asking, whichever control opened it", () => {
  const html = render(<ApprovalDrawer request={{ task: "task-1", bot: "fern", heading: "Fern needs your approval" }} botName={hobName} onClose={() => {}}
    initial={task({ actor: "bot:pip" })} />, false);
  expect(html).toContain(">Pip needs your approval</h2>");
  expect(html).toContain("<p>Pip asks permission · <time");
  // Neither the opener's name nor its portrait.
  expect(html.toLowerCase()).not.toContain("fern");
});

it("fetches the record again after a refused decision, and says when it changed", async () => {
  const load = vi.fn(async () => task({ revision: "4" }));
  expect(await recheck(load, task())).toBe(CHANGED_NOTICE);
  expect(load).toHaveBeenCalledOnce();
  expect(await recheck(async () => task(), task())).toBe("");
  expect(await recheck(async () => undefined, task())).toBe("");
});

it("says what a one-click sample answer did, then moves focus on, and does neither when it fails", async () => {
  for (const [action, receipt] of [["approve", "Approved once."], ["deny", "Denied."]] as const) {
    const steps: string[] = [];
    await answerSample({ decide: async () => steps.push("decide"), announce: text => steps.push(text), moveFocus: () => steps.push("focus") }, action);
    expect(steps).toEqual(["decide", receipt, "focus"]);
  }
  const steps: string[] = [];
  await expect(answerSample({ decide: async () => { throw new Error("the record changed"); }, announce: text => steps.push(text), moveFocus: () => steps.push("focus") }, "approve"))
    .rejects.toThrow("the record changed");
  expect(steps).toEqual([]);
});
