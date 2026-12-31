import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";
import type { TaskApproval } from "../../api";
import type { Job } from "../../hearth/model";
import { RequestActionsProvider } from "../../hearth/requestActions";
import { taskOffers, type Offer } from "../../lib/taskDecision";
import { TaskCard } from "../../routes/TaskApprovals";
import { money, RequestReview, SampleReview, size, unconfirmed } from "./RequestReview";

vi.mock("../../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {}, send: async () => {} }) }));

type State = "WAITING" | "READY" | "RUNNING" | "RESUMING" | "COMPLETED" | "CANCELLED" | "DENIED" | "EXPIRED" | "OUTCOME_UNKNOWN";
const task = (state: State, fields: Partial<TaskApproval> = {}): TaskApproval => ({ id: "task", actor: "bot:fern", revision: "3", state: `TASK_APPROVAL_STATE_${state}`, ...fields });
const operation = { action: "shell:exec", resource: "/usr/bin/curl", summary: "Fetch the prices", grantable: true, labels: ["reads"], parameters: { url: "https://example.com/prices", header: "[REDACTED]" } };

const provided = (node: React.ReactNode) => renderToStaticMarkup(<MemoryRouter>
  <RequestActionsProvider decideSample={async () => {}} announce={() => {}} threadPath={id => `/bots/${id}`}>{node}</RequestActionsProvider>
</MemoryRouter>);
const review = (record: TaskApproval) => provided(<RequestReview task={record} name="Fern" bot="fern" reload={() => {}} onAccepted={() => {}} />);
const card = (record: TaskApproval) => renderToStaticMarkup(<MemoryRouter><TaskCard task={record} reload={() => {}} /></MemoryRouter>);

const controls = (html: string) => [...html.matchAll(/<button([^>]*)>(.*?)<\/button>/gs)]
  .map(([, attributes, inner]) => ({ label: inner.replace(/<span class="off">.*?<\/span>/g, "").replace(/<[^>]+>/g, "").trim(), disabled: attributes.includes('disabled=""') }));

/** Both layouts' words for each choice. */
const words: Record<Offer, RegExp> = {
  once: /^(Approve once|Allow once)$/,
  operation: /^(Allow this operation for this task|Allow this for the whole job)$/,
  risk_labels: /^(Allow reads for this task|Allow any shell:exec marked reads for this job)$/,
  deny: /^(Deny|No)$/,
  budget_extension: /^(Extend budget and queue resume|Add it and carry on)$/,
  recover: /^(Recover for fresh approval|Try again)$/,
  restart: /^(Retry|Try again)$/,
  close: /^(Close without replay|Close it, don’t try again)$/,
  cancel: /^(Cancel task|stop the whole job|Stop the whole job)$/,
};
function offered(html: string, record: TaskApproval) {
  return controls(html).flatMap(({ label, disabled }) => {
    // Recover and restart share words on the page, so the record says which.
    const found = (Object.keys(words) as Offer[]).filter(offer => words[offer].test(label) && taskOffers(record).includes(offer));
    if (!found.length && Object.values(words).some(pattern => pattern.test(label))) return [`unexpected ${label}`];
    return found.map(offer => `${offer}${disabled ? " (disabled)" : ""}`);
  }).sort();
}

const waiting = ["deny", "cancel"];
const table: [string, TaskApproval, string[]][] = [
  ["waiting, bare", task("WAITING"), ["once", ...waiting]],
  ["waiting, grantable", task("WAITING", { operation: { ...operation, labels: [] } }), ["once", "operation", ...waiting]],
  ["waiting, grantable with labels", task("WAITING", { operation }), ["once", "operation", "risk_labels", ...waiting]],
  ["waiting, labels but not grantable", task("WAITING", { operation: { ...operation, grantable: false } }), ["once", ...waiting]],
  ["waiting, exposed turn", task("WAITING", { untrustedExposure: true, operation: { action: "tool:exposed_turn", resource: "notify" } }), ["once", ...waiting]],
  ["waiting, needs budget", task("WAITING", { operation: { ...operation, requiresBudgetExtension: true } }), ["budget_extension (disabled)", ...waiting]],
  ["ready", task("READY", { operation }), ["cancel"]],
  ["running", task("RUNNING", { operation }), ["cancel"]],
  ["resuming", task("RESUMING", { operation }), ["cancel"]],
  ["completed", task("COMPLETED", { operation }), []],
  ["cancelled", task("CANCELLED", { operation }), []],
  ["denied", task("DENIED", { operation }), []],
  ["expired", task("EXPIRED", { operation }), []],
  ["unknown outcome, nothing saved", task("OUTCOME_UNKNOWN", { operation }), ["close"]],
  ["unknown outcome, recoverable", task("OUTCOME_UNKNOWN", { operation, recoverable: true }), ["recover (disabled)", "close"]],
  ["unknown outcome, restartable", task("OUTCOME_UNKNOWN", { operation, restartable: true }), ["restart (disabled)", "close"]],
  ["unknown outcome, both", task("OUTCOME_UNKNOWN", { operation, recoverable: true, restartable: true }), ["recover (disabled)", "close"]],
  ["no state at all", { id: "task", actor: "bot:fern", revision: "1" } as TaskApproval, []],
];

describe("the request page and the task card", () => {
  it.each(table)("offer the same choices when %s", (_, record, expected) => {
    expect(offered(card(record), record)).toEqual([...expected].sort());
    expect(offered(review(record), record)).toEqual([...expected].sort());
    const retry = expected.some(offer => /^(recover|restart)/.test(offer));
    for (const html of [card(record), review(record)]) expect(html.includes('type="checkbox"')).toBe(retry);
  });
});

it("shows the operation and every parameter as plain text", () => {
  const long = "x".repeat(4000);
  const html = review(task("WAITING", { operation: { ...operation, parameters: { ...operation.parameters, body: `<b>${long}</b>\u202e` } } }));
  expect(html).toContain("shell:exec  /usr/bin/curl\n{");
  for (const value of ["https://example.com/prices", "[REDACTED]", `&lt;b&gt;${long}&lt;/b&gt;\\u{202e}`]) expect(html).toContain(value);
  expect(html).toContain("Some passwords and keys may be hidden.");
  expect(html).not.toContain("\u202e");
});

it("keeps a resource with a line break from passing as more of the request", () => {
  const html = review(task("WAITING", { operation: { action: "file:write", resource: "a.txt\nfile:read b.txt" } }));
  expect(html).toContain("file:write  a.txt\\nfile:read b.txt</pre>");
});

it("leaves out parameters when there are none", () => {
  const html = review(task("WAITING", { operation: { action: "device:set", resource: "light.kitchen", parameters: {} } }));
  expect(html).toContain("device:set  light.kitchen</pre>");
  expect(html).not.toContain("may be hidden");
  expect(html).toContain("Exactly what will run");
});

it("warns of an exposed turn in its own words, and labels the request's words", () => {
  const summary = "this turn read untrusted content from fetch_url\nsecond line\u2800";
  const html = review(task("WAITING", { untrustedExposure: true, operation: { action: "tool:exposed_turn", resource: "notify", summary } }));
  expect(html).toContain("Check this one</h3><p>This turn read untrusted content.</p>");
  expect(html).toContain("In the request’s own words</p>");
  expect(html).toContain("fetch_url\nsecond line\\u{2800}</p>");
  expect(html.indexOf("Check this one")).toBeLessThan(html.indexOf("<fieldset"));
  expect(review(task("WAITING"))).not.toContain("Check this one");
});

it("heads a request with the hob's name, never the request's words", () => {
  const html = review(task("WAITING", { operation }));
  expect(html.match(/<h2[^>]*>(.*?)<\/h2>/)![1]).toBe("Fern");
});

it("says when part of what runs is hidden, by the server's word or the marker", () => {
  const clean = { ...operation, parameters: { url: "https://example.com" } };
  for (const marked of [{ ...clean, hasHiddenParts: true }, operation]) {
    const html = review(task("WAITING", { operation: marked }));
    expect(html).toContain("What will run, with parts hidden");
    expect(html).toContain("The hidden part will run too. Only allow this if you know what it is.");
    expect(html).not.toContain("Exactly what will run");
  }
  expect(review(task("WAITING", { operation: clean }))).toContain("Exactly what will run");
});

it("names the tool, and any step marked unknown", () => {
  const html = review(task("OUTCOME_UNKNOWN", { operation: { ...operation, toolName: "shell" }, receipts: [{ toolName: "notify", executionStatus: "outcome_unknown" }] }));
  expect(html).toContain("tool: shell\nshell:exec");
  expect(html).toContain("The last step you were asked about");
  expect(html).toContain("Marked as unknown: ");
});

it("offers a wider grant only for labels the server takes", () => {
  const offers = (labels: string[]) => taskOffers(task("WAITING", { operation: { ...operation, labels } }));
  expect(offers(["reads", "writes"])).toContain("risk_labels");
  expect(offers(["reads", "network"])).not.toContain("risk_labels");
});

it("never rounds a cost to nothing or a size past its unit", () => {
  expect(money(0.00004)).toBe("under $0.0001");
  expect(size(999_960)).toBe("1 MB");
  expect(size(999_940)).toBe("999.9 KB");
});

it("says what has been used, against the limit or with none", () => {
  const html = review(task("WAITING", { budgetSpent: { toolCalls: 12, spendUsd: 0.004, egressBytes: "1200000" }, budgetLimits: { toolCalls: 25, spendUsd: 2 } }));
  for (const text of ["12 of 25", "$0.0040 of $2.00", "1.2 MB, no limit"]) expect(html).toContain(text);
});

it("answers the sample's request in one click, and only there", () => {
  const job: Job = { id: "pricing-scan", title: "Competitor pricing scan", outcome: "", bot: "fern", team: "hollow", context: "", formats: [], created: "2026-12-09T11:00:00Z", state: "waiting", task: "sample" };
  const asking = provided(<SampleReview job={job} name="Fern" />);
  expect(controls(asking).map(c => c.label)).toEqual(["Approve once", "Deny", "Ask why"]);
  const answered = provided(<SampleReview job={{ ...job, state: "working" }} name="Fern" />);
  expect(controls(answered)).toEqual([]);
  expect(answered).toContain("This one has been answered.");
});


it("says when it was asked beside the name, and keeps the region for failed checks", () => {
  const html = review(task("WAITING", { createdAt: "2026-12-09T11:00:00Z" }));
  expect(html).toMatch(/Fern<\/h2><p class="hb-review-muted">Asked /);
  expect(html).toContain('class="hb-review-muted hb-review-stale" role="status"></p>');
});

it("says how a request stands only as far as is known", () => {
  const said = (asked: TaskApproval, now: TaskApproval) => unconfirmed({ offer: "cancel", asked, phase: "lost" }, now, true).replace("Your answer was sent, but no reply came back. ", "");
  expect(said(task("WAITING"), task("WAITING"))).toBe("It is unchanged and still waiting.");
  // Time running out changes the state but not the revision.
  expect(said(task("RUNNING"), task("OUTCOME_UNKNOWN"))).toBe("It has changed since. Check it again.");
  expect(said(task("RUNNING"), task("RUNNING"))).toBe("It shows as Running.");
  expect(said(task("WAITING"), task("READY", { revision: "4" }))).toBe("It has been answered and shows as Queued.");
});

it("warns on the older console too, above the choices, whether or not there are parameters", () => {
  const { parameters: _, ...bare } = operation;
  for (const marked of [{ ...bare, hasHiddenParts: true }, { ...bare, resource: "https://x.example/?t=[REDACTED]" }, operation]) {
    const html = card(task("WAITING", { operation: marked }));
    expect(html).toContain("Some passwords and keys may be hidden.");
    expect(html.indexOf("The hidden part will run too.")).toBeGreaterThan(0);
    expect(html.indexOf("The hidden part will run too.")).toBeLessThan(html.indexOf("<fieldset"));
  }
  expect(card(task("WAITING", { operation: bare }))).not.toMatch(/hidden part|may be hidden/);
});
