import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import type { TaskApproval } from "../../api";
import { Requests } from "./Requests";

const list = vi.hoisted(() => ({ filter: "all", next: undefined as string | undefined, records: [] as unknown[] }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => [initial === "all" ? list.filter : initial, vi.fn()],
}));
vi.mock("../../components/ui", async original => ({
  ...await original<typeof import("../../components/ui")>(),
  useLoad: (_load: unknown, deps?: unknown[]) => ({ data: deps ? { records: list.records, nextAfterId: list.next } : [], loading: false, reload: vi.fn() }),
}));

const render = () => renderToStaticMarkup(<MemoryRouter><Requests /></MemoryRouter>);
const record = (id: string, state: string, summary: string): TaskApproval => ({ id, actor: "bot:fern", revision: "1", state: `TASK_APPROVAL_STATE_${state}` as TaskApproval["state"], operation: { summary } });

it.each([
  ["all", "No requests yet."],
  ["needs", "Nothing is waiting on you."],
  ["active", "Nothing is in progress."],
  ["finished", "Nothing has finished yet."],
])("says plainly that the %s filter is empty", (filter, empty) => {
  list.filter = filter;
  expect(render()).toContain(empty);
});

it("keeps an empty filter to the loaded page when there are more", () => {
  list.filter = "needs";
  list.next = "cursor";
  try {
    const html = render();
    expect(html).toContain("Nothing on this page is waiting on you.");
    expect(html).toContain("Next page");
  } finally { list.next = undefined; }
});

it("links every request to its page and decides nothing here", () => {
  list.filter = "all";
  list.records = [record("a/b", "WAITING", "Send the summary"), record("done", "COMPLETED", "Read the rates"), record("lost", "OUTCOME_UNKNOWN", "Post it")];
  try {
    const html = render();
    expect([...html.matchAll(/<a [^>]*href="([^"]+)"[^>]*><span class="hb-btn-text">(\w+)<\/span>/g)].map(m => [m[1], m[2]]))
      .toEqual([["/approvals/a%2Fb", "Review"], ["/approvals/done", "Open"], ["/approvals/lost", "Review"]]);
    expect(html).toContain('aria-label="Review: Send the summary, fern · Needs approval"');
    expect(html).not.toMatch(/Approve|Allow|Deny/);
    for (const [name, count] of [["All", 3], ["Needs you", 2], ["Finished", 1]]) expect(html).toContain(`>${name} ${count}</button>`);
  } finally { list.records = []; }
});
