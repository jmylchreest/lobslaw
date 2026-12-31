import { describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { TaskApprovals, TaskCard } from "./TaskApprovals";
import type { TaskApproval } from "../api";

const page = vi.hoisted(() => ({ filter: "all", next: undefined as string | undefined }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => [initial === "all" ? page.filter : initial, vi.fn()],
}));
vi.mock("../components/ui", async original => ({
  ...await original<typeof import("../components/ui")>(),
  useLoad: (_load: unknown, deps?: unknown[]) => ({ data: deps ? { records: [], nextAfterId: page.next } : [], loading: false, reload: vi.fn() }),
}));

it.each([
  ["all", "No tasks yet."],
  ["needs", "Nothing is waiting on you."],
  ["active", "Nothing is in progress."],
  ["finished", "Nothing has finished yet."],
])("uses plain task approval copy for the %s filter", (filter, empty) => {
  page.filter = filter;
  const html = renderToStaticMarkup(<MemoryRouter><TaskApprovals /></MemoryRouter>);
  expect(html).toContain(empty);
  expect(html).toContain(">Refresh</button>");
  expect(html).toContain("Approving lets this task carry on. You&#x27;ll see the result when it finishes.");
  expect(html).not.toMatch(/No tasks on this page|Refresh from start|Approving queues work for the worker/);
});

it("keeps a filtered empty state to the loaded page when there are more pages", () => {
  page.filter = "needs";
  page.next = "cursor";
  try {
    const html = renderToStaticMarkup(<MemoryRouter><TaskApprovals /></MemoryRouter>);
    expect(html).toContain("Nothing on this page is waiting on you.");
    expect(html).not.toContain("Nothing is waiting on you.");
    expect(html).toContain("Next page");
  } finally { page.next = undefined; }
});

type StateSuffix = TaskApproval["state"] extends `TASK_APPROVAL_STATE_${infer S}` ? S : never;
function render(state: StateSuffix, operation?: TaskApproval["operation"], recoverable?: boolean, restartable?: boolean) {
  return renderToStaticMarkup(<TaskCard task={{ id: "task", actor: "bot:worker", revision: "1", state: `TASK_APPROVAL_STATE_${state}`, operation, recoverable, restartable }} reload={() => {}} />);
}

describe("owner task approval states", () => {
  it("does not present a ready task as execution complete", () => {
    const html = render("READY");
    expect(html).toContain("waiting for the worker to resume");
    expect(html).not.toContain("Approve once");
  });

  it("requires a positive bounded extension rather than offering an unlimited approval", () => {
    const html = render("WAITING", { requiresBudgetExtension: true });
    expect(html).toContain("Additional allowance only");
    expect(html).toContain("disabled=\"\">Extend budget");
    expect(html).not.toContain("Approve once");
  });

  it("requires explicit duplicate-effect acknowledgement for unknown outcomes", () => {
    const html = render("OUTCOME_UNKNOWN", undefined, true);
    expect(html).toContain("may duplicate external effects");
    expect(html).toContain("disabled=\"\">Recover for fresh approval");
    expect(html).not.toContain("Approve once");
    expect(html).toContain("Close without replay");
  });

  it("offers retry and closure for restartable tasks and requires acknowledgement", () => {
    const html = render("OUTCOME_UNKNOWN", undefined, false, true);
    expect(html).toContain("Retry starts from the beginning");
    expect(html).toContain('disabled="">Retry');
    expect(html).toContain("may duplicate external effects");
    expect(html).toContain("Close without replay");
    expect(html).not.toContain("Recover for fresh approval");
  });

  it.each([false, undefined])("only offers closure when recoverable is %s", (recoverable) => {
    const html = render("OUTCOME_UNKNOWN", undefined, recoverable);
    expect(html).toContain("No recoverable checkpoint");
    expect(html).toContain("Close without replay");
    expect(html).not.toContain("Recover for fresh approval");
    expect(html).not.toContain("checkbox");
  });

  it.each(["DENIED", "EXPIRED", "COMPLETED", "CANCELLED"] as const)("does not offer stale decisions on %s", (state) => {
    const html = render(state);
    expect(html).not.toContain("Approve once");
    expect(html).not.toContain("Recover for fresh approval");
    expect(html).not.toContain("Cancel task");
  });
});


it("takes the task title from the user request after a review continuation", () => {
  const task: TaskApproval = {
    id: "review", actor: "bot:worker", revision: "1", state: "TASK_APPROVAL_STATE_COMPLETED",
    transcript: [
      { role: "continuation", content: "Read the remaining files." },
      { role: "user", content: "Review these changes." },
    ],
  };
  const html = renderToStaticMarkup(<TaskCard task={task} reload={() => {}} />);
  expect(html).toContain('<h2 class="task-title">Review these changes.</h2>');
});

it.each(["this turn read untrusted content from fetch_url", "this turn holds private data and read untrusted content"])("shows exposed task approval reason: %s", (summary) => {
  const task: TaskApproval = { id: "exposed", actor: "bot:worker", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", untrustedExposure: true, operation: { action: "tool:exposed_turn", resource: "notify", summary } };
  const html = renderToStaticMarkup(<TaskCard task={task} reload={() => {}} />);
  expect(html).toContain("Exposed turn");
  expect(html).toContain(summary);
  expect(html).toContain("Approve once");
  expect(render("WAITING")).not.toContain("Exposed turn");
});

it("shows a generic reason when persisted exposure has no exposing tool", () => {
  const html = renderToStaticMarkup(<TaskCard task={{ id: "exposed", actor: "bot:worker", revision: "1", state: "TASK_APPROVAL_STATE_WAITING", untrustedExposure: true }} reload={() => {}} />);
  expect(html).toContain("Exposed turn");
  expect(html).toContain("This turn read untrusted content.");
});

it("shows the frozen target and effective redacted parameters with once approval", () => {
 const html = render("WAITING", { toolName: "device_set", action: "device:set", resource: "light.kitchen", parameters: { target: "light.kitchen", state: "on", brightness: "42", password: "[REDACTED]" } });
 expect(html).toContain("light.kitchen");
 expect(html).toContain("Effective parameters");
 expect(html).toContain("brightness");
 expect(html).toContain("42");
 expect(html).toContain("[REDACTED]");
 expect(html).toContain("Some passwords and keys may be hidden.");
 expect(html).toContain("Approve once");
 expect(html).not.toContain("Allow this operation");
 expect(html).not.toContain("for this task</button>");
});

it("omits effective parameters for an empty protobuf map", () => {
  const html = render("WAITING", { action: "device:set", resource: "light.kitchen", parameters: {} });
  expect(html).toContain("Requested operation");
  expect(html).not.toContain("Effective parameters");
  expect(html).not.toContain("Some passwords and keys may be hidden.");
});

it("holds a card's choices while it is new, and shows hidden characters as codes", () => {
  const html = render("WAITING", { action: "file:write", resource: "a\u2800b", parameters: { note: "c\u3164d" } });
  expect(html).toContain("a\\u{2800}b");
  expect(html).toContain("c\\u{3164}d");
  expect(html).toMatch(/<button class="btn primary" aria-disabled="true"[^>]*>Approve once/);
});
