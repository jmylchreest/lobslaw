import { expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import type { TaskApproval } from "../../api";
import type { Job } from "../../lib/model";
import { requestCopy } from "../../lib/presentation";
import { answerSample, PendingRequestCard, RequestActions, RequestActionsProvider } from "./requestActions";

const chat = vi.hoisted(() => ({ sessions: {} as Record<string, { busy: boolean; messages: { id: string }[] }>, send: async () => {} }));
vi.mock("../../components/ChatSessions", () => ({ useChatSessions: () => chat }));

const task = (fields: Partial<TaskApproval> = {}): TaskApproval => ({
  id: "task-1", actor: "bot:fern", revision: "3", state: "TASK_APPROVAL_STATE_WAITING", createdAt: "2026-12-09T11:00:00Z",
  operation: { action: "tool:web_fetch", resource: "https://example.com/prices", summary: "Open the pricing page", grantable: true, labels: ["network", "untrusted"] },
  ...fields,
} as TaskApproval);
const job = (fields: Partial<Job> = {}): Job => ({ id: "scan", title: "Pricing scan", outcome: "", bot: "fern", team: "ours", context: "", formats: [], created: "2026-12-09T11:00:00Z", state: "waiting", task: "task-1", ...fields });
const render = (node: React.ReactNode, provided = true) => renderToStaticMarkup(<MemoryRouter>
  {provided ? <RequestActionsProvider decideSample={async () => {}} announce={() => {}} threadPath={id => `/bots/${id}`}>{node}</RequestActionsProvider> : node}
</MemoryRouter>);
const buttons = (html: string) => [...html.matchAll(/<button[^>]*>(.*?)<\/button>/gs)].map(match => match[1].replace(/<span class="off">.*?<\/span>/g, "").replace(/<[^>]+>/g, "").trim()).filter(Boolean);
const review = (html: string) => [...html.matchAll(/<a [^>]*href="([^"]+)"[^>]*>Review<\/a>/g)].map(match => match[1]);

it("never answers a real task in one click outside its page", () => {
  for (const node of [
    <RequestActions bot="fern" name="Fern" job={job()} approval={task()} fallback="/jobs/scan" />,
    <RequestActions bot="fern" name="Fern" approval={task()} task="task-1" fallback="/approvals/task-1" />,
    // Even in the sample workshop, a job with a real task record goes to review.
    <RequestActions bot="fern" name="Fern" job={job()} approval={task()} demo fallback="/jobs/scan" />,
    <PendingRequestCard bot="fern" name="Fern" job={job()} approval={task()} at={0} />,
    <PendingRequestCard bot="fern" name="Fern" approval={task()} at={0} />,
  ]) {
    const html = render(node);
    expect(html).not.toMatch(/Approve|Deny|Allow/);
    expect(review(html)).toEqual(["/approvals/task-1"]);
    expect(buttons(html).filter(label => !/^Ask (Fern )?why$/.test(label))).toEqual([]);
  }
  // Without the Hearth, only the link it was given.
  const bare = render(<RequestActions bot="fern" name="Fern" job={job()} fallback="/jobs/scan" />, false);
  expect(review(bare)).toEqual(["/jobs/scan"]);
  expect(buttons(bare)).toEqual([]);
});

it("offers Ask why beside every request the Hearth shows, naming the hob where the card does not", () => {
  const card = render(<RequestActions bot="fern" name="Fern" approval={task()} task="task-1" describedBy="q" fallback="/approvals/task-1" />);
  expect(card).toContain('<button type="button" class="hb-btn hb-ask-why" aria-describedby="q"><span class="hb-label-swap"><span>Ask why</span><span class="off">Asking…</span></span></button>');
  expect(buttons(render(<PendingRequestCard bot="fern" name="Fern" approval={task()} at={0} />))).toEqual(["Ask Fern why"]);
  expect(buttons(render(<RequestActions bot="fern" name="Fern" approval={task()} task="task-1" fallback="/approvals/task-1" />, false))).toEqual([]);
});

it("offers Ask why only for a hob's request, since only a hob has a thread to ask in", () => {
  const fromPerson = task({ actor: "user:sam" });
  for (const node of [
    <RequestActions bot="user:sam" name="sam" approval={fromPerson} task="task-1" fallback="/approvals/task-1" />,
    <PendingRequestCard bot="user:sam" name="sam" approval={fromPerson} at={0} />,
  ]) expect(buttons(render(node))).toEqual([]);
});

it("holds Ask why while the hob is still replying, so a second click can't ask again", () => {
  chat.sessions = { fern: { busy: true, messages: [] } };
  try {
    expect(render(<RequestActions bot="fern" name="Fern" approval={task()} task="task-1" fallback="/approvals/task-1" />))
      .toContain('<button type="button" class="hb-btn hb-ask-why" aria-busy="true" disabled=""><span class="hb-label-swap"><span>Ask why</span><span class="off">Asking…</span></span></button>');
  } finally {
    chat.sessions = {};
  }
});

it("keeps the sample workshop's one-click answer, under the same words as every surface", () => {
  const sample = job({ id: "pricing-scan", title: "Competitor pricing scan", task: "sample" });
  const html = render(<PendingRequestCard bot="fern" name="Fern" job={sample} demo at={Date.parse("2026-12-09T11:00:00Z")} />);
  const copy = requestCopy({ name: "Fern", job: sample, demo: true });
  expect(html).toContain(`>${copy.heading}</h3><div class="hb-request-strip"><p id=`);
  expect(html).toContain(copy.detail);
  expect(buttons(html)).toEqual(["Approve once", "Deny", "Ask Fern why"]);
  // Every surface holds it, not only its own page.
  expect(html.match(/aria-disabled="true"/g)).toHaveLength(2);
  expect(html).toContain("presses are ignored for a moment");
  // Without the Hearth's sample action, it links to the job page instead.
  expect(review(render(<RequestActions bot="fern" name="Fern" job={sample} demo fallback="/jobs/pricing-scan" />, false))).toEqual(["/jobs/pricing-scan"]);
});

it("words a request the same way wherever it shows", () => {
  expect(requestCopy({ name: "Fern", job: job(), approval: task() })).toEqual({ heading: "Fern needs your approval", detail: "Pricing scan is paused until you decide.\nIn the request’s own words:\nOpen the pricing page" });
  expect(requestCopy({ name: "Fern", approval: task({ operation: { action: "tool:web_fetch", resource: "https://example.com" } }) }))
    .toEqual({ heading: "Fern needs your approval", detail: "tool:web_fetch https://example.com. The task is paused until you decide." });
  expect(requestCopy({ name: "Fern", job: job({ state: "uncertain" }) }).heading).toBe("Fern’s last step may have run");
  expect(requestCopy({ name: "Fern", job: job({ task: "sample" }), demo: false }).heading).toBe("Fern needs your approval");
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
