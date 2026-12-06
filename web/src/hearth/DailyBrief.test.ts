import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { TaskApproval } from "../api";
import type { Job, Snapshot } from "./model";
import { DailyBrief, inboxDecisions, recentInbox } from "./DailyBrief";

it("lists workshop decisions and does not repeat a job's task approval", () => {
  const approval = (id: string): TaskApproval => ({ id, actor: "bot:bracken", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" });
  const jobs = [
    { id: "job", team: "ours", state: "waiting", title: "Review report", task: "linked" },
    { id: "other", team: "elsewhere", state: "waiting", title: "Other workshop" },
  ] as Job[];
  const { waiting } = recentInbox({ jobs } as Snapshot, "ours", Date.now());
  expect(inboxDecisions(waiting, [approval("linked"), approval("unlinked")], [{ bot: "fern", reason: "May I continue?" }]).map(row => row.to))
    .toEqual(["/jobs/job", "/approvals/unlinked", "/bots/fern"]);
});

const calendar = vi.hoisted(() => ({ warning: "Calendar isn’t connected on this node.", error: null as Error | null }));
vi.mock("../components/ui", () => ({
  useLoad: () => ({ data: {
    day: new Intl.DateTimeFormat("en-CA", { timeZone: "UTC", dateStyle: "short" }).format(Date.now()),
    zone: "UTC", agenda: { events: [], complete: false, warning: calendar.warning, timezone: "" },
  }, loading: false, error: calendar.error, reload: async () => {} }),
}));

function brief() {
  return renderToStaticMarkup(createElement(MemoryRouter, null, createElement(DailyBrief, {
    state: { prefs: { timezone: "UTC" } } as Snapshot, approvals: [], prompts: [], onDismiss: () => {},
  })));
}

it("shows a disconnected calendar warning from a successful agenda response", () => {
  expect(brief()).toContain("Calendar isn’t connected on this node.");
  expect(brief()).not.toContain("No events on your selected calendars today.");
});

it("treats a genuinely missing agenda endpoint as a refresh failure", () => {
  calendar.error = new ApiError(404, "not found");
  try { expect(brief()).toContain("Calendar couldn’t be refreshed."); }
  finally { calendar.error = null; }
});
