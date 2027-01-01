import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import type { TaskApproval } from "../../api";
import { Requests } from "./Requests";

const desk = vi.hoisted(() => ({ taskRecords: [] as unknown[], roster: [], user: "user:8805536611", userName: "Stephen", read: { approvals: true as boolean }, check: async () => {} }));
vi.mock("../../frame/DeskProvider", () => ({ useDesk: () => desk }));

const render = (address = "/approvals") => renderToStaticMarkup(<MemoryRouter initialEntries={[address]}><Requests /></MemoryRouter>);
const record = (id: string, state: string, summary: string): TaskApproval => ({ id, actor: "bot:fern", revision: "1", state: `TASK_APPROVAL_STATE_${state}` as TaskApproval["state"], operation: { summary } });

it.each([
  ["", "No requests yet."],
  ["?show=needs", "Nothing is waiting on you."],
  ["?show=active", "Nothing is in progress."],
  ["?show=finished", "Nothing has finished yet."],
])("says plainly that the filter at %s is empty", (query, empty) => {
  expect(render(`/approvals${query}`)).toContain(empty);
});

it("links every request to its page and decides nothing here", () => {
  desk.taskRecords = [record("a/b", "WAITING", "Send the summary"), record("done", "COMPLETED", "Read the rates"), record("lost", "OUTCOME_UNKNOWN", "Post it")];
  try {
    const html = render();
    expect([...html.matchAll(/<a [^>]*href="([^"]+)"[^>]*><span class="hb-btn-text">(\w+)<\/span>/g)].map(m => [m[1], m[2]]))
      .toEqual([["/approvals/a%2Fb", "Review"], ["/approvals/done", "Open"], ["/approvals/lost", "Review"]]);
    expect(html).toContain('aria-label="Review: Send the summary, fern · Needs approval"');
    expect(html).not.toMatch(/Approve|Allow|Deny/);
    for (const [name, count] of [["All", 3], ["Needs you", 2], ["Finished", 1]]) expect(html).toContain(`>${name} ${count}</button>`);
  } finally { desk.taskRecords = []; }
});

it("counts every request, not only the page shown, and takes the page from the address", () => {
  desk.taskRecords = Array.from({ length: 120 }, (_, i) => record(`t${1000 + i}`, "WAITING", `Request ${i}`));
  try {
    const html = render("/approvals?show=needs&after=t1049");
    expect(html).toContain(">Needs you 120</button>");
    expect(html).toContain("Request 50<");
    expect(html).not.toContain("Request 49<");
    expect(html).toContain("Previous page");
    expect(html).toContain("Next page");
  } finally { desk.taskRecords = []; }
});

it.each([
  ["has gone", "t1049x", "Request 50<", true],
  ["has gone, with none after it", "t9", "No requests on this page.", false],
])("keeps its place when the request in the address %s", (_, after, shown, next) => {
  desk.taskRecords = Array.from({ length: 120 }, (_, i) => record(`t${1000 + i}`, "WAITING", `Request ${i}`));
  try {
    const html = render(`/approvals?after=${after}`);
    expect(html).toContain(shown);
    expect(html).not.toContain("Request 0<");
    expect(html).toContain("Previous page");
    expect(html.includes("Next page")).toBe(next);
  } finally { desk.taskRecords = []; }
});

it("keeps what was read when a later read fails", () => {
  desk.taskRecords = [record("a", "WAITING", "Send the summary")];
  desk.read.approvals = false;
  try {
    const html = render();
    expect(html).toContain("Send the summary");
    expect(html).toContain("Couldn’t read all requests just now.");
  } finally { desk.taskRecords = []; desk.read.approvals = true; }
});

it("names the session owner and tidies other people's ids in request rows", () => {
  desk.taskRecords = [
    { ...record("own", "WAITING", "Own request"), actor: "user:8805536611" },
    { ...record("other", "WAITING", "Other request"), actor: "user:unknown" },
  ];
  try {
    const html = render();
    expect(html).toContain("Stephen · Needs approval");
    expect(html).toContain("Unknown · Needs approval");
    expect(html).not.toMatch(/user:|8805536611/);
  } finally { desk.taskRecords = []; }
});
