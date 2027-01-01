import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { RoutineHistory, Snapshot } from "../../lib/model";
import { Schedules } from "./Schedules";

const fixture = vi.hoisted(() => ({ histories: [] as RoutineHistory[], history: "loading", state: {} as object, phone: false, sending: undefined as Map<string, string> | undefined }));
vi.mock("react", async original => {
  const react = await original<typeof import("react")>();
  return { ...react, useState: (initial: unknown) => [Array.isArray(initial) ? fixture.histories : initial === "loading" ? fixture.history : initial instanceof Map ? fixture.sending ?? initial : initial, vi.fn()] };
});
vi.mock("../../frame/WorkspaceHeader", () => ({ usePhoneLayout: () => fixture.phone }));
vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({ state: fixture.state, bots: [], team: { id: "ours" }, mutate: vi.fn(), setMessage: vi.fn(), user: "user:8805536611", userName: "Stephen" }),
}));

const base = { prefs: { timezone: "UTC" }, schedules: [], monitors: [], jobs: [], last: "2026-12-26T09:00:00Z" };
const schedule = { id: "s", title: "Morning brief", outcome: "", bot: "fern", team: "ours", context: "", formats: [], cadence: "daily", time: "09:00", timezone: "UTC", paused: false, next: "2026-12-27T09:00:00Z" };
const monitor = { id: "m", name: "Status page", bot: "fern", team: "ours", interval: 15, paused: false, next: "2026-12-26T09:15:00Z", last: "", status: "", url: "https://example.test", field: "status", match: "", fixUrl: "" };

function render(state: object = {}, histories: RoutineHistory[] = []) {
  fixture.state = { ...base, ...state } as unknown as Snapshot;
  fixture.histories = histories;
  return renderToStaticMarkup(<MemoryRouter><Schedules /></MemoryRouter>);
}

beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date("2026-12-26T10:00:00Z")); });
afterEach(() => { vi.useRealTimers(); fixture.phone = false; });

it("lists owner-authorised bot routines, their next run and their history", () => {
  const html = render({}, [{ id: "routine", source: "bot", owner: "user:alice", bot: "worker", title: "Morning brief", timezone: "Europe/London", schedule: "0 9 * * *", nextRun: "2026-12-27T09:00:00Z", paused: false,
    history: [
      { at: "2026-12-26T09:00:00Z", outcome: "queued", task: "task", inbox: "item", approval: "pending", execution: "waiting", delivery: "unknown" },
      { at: "2026-12-25T09:00:00Z", outcome: "skipped: previous occurrence is still active", delivery: "unknown" },
      { at: "2026-12-24T09:00:00Z", outcome: "dispatch failed", delivery: "unknown" },
    ],
  }]);
  for (const words of ["Bot routines", "Daily at 09:00", "Europe/London", "Alice", "Next run", "Run history", "Approval: pending", "Execution: waiting", "Delivery: unknown", "Inbox item item", "dispatch failed"]) expect(html).toContain(words);
  expect(html).toContain('href="/approvals/task"');
  expect(html).not.toContain("No upcoming runs");
  expect(html.indexOf("queued")).toBeLessThan(html.indexOf("skipped"));
  // Only the one run that is known goes on the week.
  expect(html.match(/<li[^>]*><strong>09:00<\/strong>/g)).toHaveLength(1);
});

it("offers examples and says nothing is coming when there are no schedules", () => {
  fixture.history = "read";
  const html = render();
  fixture.history = "loading";
  expect(html).toContain("Start with an example");
  expect(html).toContain('aria-label="Use Morning brief"');
  expect(html).toContain("No upcoming runs");
  expect(html).toContain("No sources to check yet");
  expect(html).toContain("Pause all watches");
  expect(html).not.toContain("Watches are paused.");
});

it("shows the banner while watches are paused", () => {
  const html = render({ prefs: { timezone: "UTC", checksPaused: true } });
  expect(html).toContain("Watches are paused.");
  expect(html).toContain("Start watching again");
  expect(html).not.toContain("Pause all watches");
});

it("shows only this team's schedules and watches", () => {
  const html = render({ schedules: [schedule, { ...schedule, id: "x", team: "theirs", title: "Their brief" }], monitors: [{ ...monitor, team: "theirs" }] });
  expect(html).toContain('role="switch" aria-checked="true"');
  expect(html).not.toContain("Their brief");
  expect(html).toContain("Nothing being watched yet.");
});

it("does not call a day empty before bot routines have loaded", () => {
  fixture.phone = true;
  // It is Saturday, and this runs on Mondays.
  const html = render({ schedules: [{ ...schedule, cadence: "weekly", date: "2026-12-28", next: "2026-12-28T09:00:00Z" }] });
  expect(html).toContain("No known runs on this day.");
  expect(html).not.toContain("Nothing on this day.");
});

it("has no switch for a finished one-off", () => {
  const html = render({ schedules: [{ ...schedule, cadence: "once", date: "2026-12-20", completed: "2026-12-20T09:00:00Z" }] });
  expect(html).toContain("Finished");
  expect(html).not.toContain('role="switch"');
  expect(html).toContain("Run now");
});

it("says how quiet hours stand", () => {
  expect(render({ prefs: { timezone: "UTC", quietStart: "22:00", quietEnd: "07:00" } })).toContain("Quiet from 22:00 to 07:00");
  expect(render()).toContain("No quiet hours");
});

const botRoutine: RoutineHistory = { id: "b", source: "bot", owner: "jo", bot: "fern", title: "Bot digest", timezone: "unknown", schedule: "0 9 * * *", nextRun: "2026-12-27T09:00:00Z", paused: false, history: [] };

it("still shows the page for timings the browser can't read", () => {
  const html = render({ schedules: [{ ...schedule, time: "9:00" }, { ...schedule, id: "z", title: "Odd zone", timezone: "Factory" }] });
  expect(html).toContain("Every day at 09:00");
  expect(html).toContain("Schedules in zones this browser can’t read show their next run only.");
});

it("says bot routines show their next run only", () => {
  expect(render({}, [botRoutine])).toContain("Bot routines show their next run only.");
  expect(render({}, [{ ...botRoutine, paused: true }])).not.toContain("next run only");
});

it("leaves out a zone the server doesn't know", () => {
  const html = render({}, [botRoutine]);
  expect(html).toContain("Daily at 09:00");
  expect(html).not.toContain("unknown");
});

it("gives every time in the workspace zone, and names it when the browser's differs", () => {
  const html = render({ prefs: { timezone: "Pacific/Auckland" }, schedules: [schedule] });
  expect(html).toContain("Times are in Pacific/Auckland.");
  // 09:00 UTC is 22:00 in Auckland.
  expect(html).toMatch(/Next run [^<]*(22:00|10:00)/);
});

it("calls the next seven days empty only once everything has been read", () => {
  const later = { schedules: [{ ...schedule, cadence: "once", date: "2027-01-09", next: "2027-01-09T09:00:00Z" }] };
  for (const phone of [false, true]) {
    fixture.phone = phone;
    for (const history of ["loading", "failed"]) {
      fixture.history = history;
      const html = render(later);
      expect(html).not.toMatch(/Nothing in the next seven days|[^n] run · /);
      expect(html).toContain("Next known run · ");
    }
    fixture.history = "read";
    expect(render(later)).toContain("Nothing in the next seven days. Next run · ");
  }
});

it("says a run past its time is due", () => {
  const html = render({ schedules: [{ ...schedule, cadence: "once", date: "2026-12-26", next: "2026-12-26T09:00:00Z" }] });
  expect(html).toContain("A run is due now.");
  expect(html).toContain("Due now");
  expect(html).not.toContain("Next run");
});

it("counts one minute as one, and calls a watch a watch", () => {
  const html = render({ demo: true, monitors: [{ ...monitor, interval: 1 }] });
  expect(html).toContain("Every minute");
  expect(html).not.toMatch(/1 minutes|every 1 min|saved monitor/);
});

it("calls the week empty only once everything has been read", () => {
  for (const phone of [false, true]) {
    fixture.phone = phone;
    fixture.history = "loading";
    expect(render()).toContain("Checking for upcoming runs…");
    fixture.history = "failed";
    const failed = render();
    expect(failed).toContain("No upcoming runs could be read");
    expect(failed).toContain("Bot routines could not be read, so some runs may be missing.");
    expect(failed).not.toContain("<p>No upcoming runs</p>");
    fixture.history = "read";
    expect(render()).toContain("<p>No upcoming runs</p>");
    expect(render()).not.toContain("some runs may be missing");
  }
  fixture.history = "loading";
});

it("shows a pause at once, on the switch and in the week", () => {
  fixture.sending = new Map([["schedules/s", "pause"], ["monitors/m", "pause"]]);
  const html = render({ schedules: [schedule], monitors: [monitor] });
  expect(html).not.toContain('aria-checked="true"');
  expect(html).toMatch(/data-paused|Paused/);
  fixture.sending = new Map([["schedules/s", "resume"], ["monitors/m", "run"]]);
  const back = render({ schedules: [{ ...schedule, paused: true }], monitors: [monitor] });
  expect(back).not.toContain('aria-checked="false"');
  expect(back).not.toContain("Paused");
  fixture.sending = undefined;
});

it.each([false, true])("N1 names owners in both expanded schedule types (phone %s)", phone => {
  fixture.phone = phone;
  const html = render({ schedules: [schedule] }, [
    { ...botRoutine, owner: "user:8805536611" },
    { ...botRoutine, id: "s", source: "hearth", owner: "user:8805536611" },
    { ...botRoutine, id: "other", owner: "user:unknown" },
  ]);
  expect(html).toContain("Hearth schedule · Stephen");
  expect(html).toMatch(/fern · Stephen/);
  expect(html).toContain("Unknown");
  expect(html).not.toMatch(/user:|8805536611/);
});

it("shows one-off reminders in the week on desktop and phone, then their outcome", () => {
  const reminder: RoutineHistory = { id: "stretch", source: "commitment", owner: "user:alice", bot: "fern", team: "ours", title: "Time to stretch", timezone: "unknown", schedule: "", nextRun: "2026-12-26T10:03:00Z", paused: false, history: [] };
  for (const phone of [false, true]) {
    fixture.phone = phone;
    const pending = render({}, [reminder]);
    expect(pending).toContain("Time to stretch");
    expect(pending).toContain("10:03");
    expect(pending).not.toContain("No upcoming runs");
    for (const outcome of ["done", "failed"]) {
      const finished = render({}, [{ ...reminder, paused: true, nextRun: undefined, history: [{ at: "2026-12-26T10:03:00Z", outcome }] }]);
      expect(finished).toContain(outcome === "done" ? "Done" : "Failed");
      expect(finished).not.toContain("Next run");
    }
  }
});

it.each([false, true])("offers editing for every Hearth schedule on phone=%s", phone => {
  fixture.phone = phone;
  const html = render({ schedules: [schedule, { ...schedule, id: "saved/id", title: "Finished", cadence: "once", completed: "2026-12-20T09:00:00Z" }] });
  expect(html).toContain('href="/jobs/new?edit=s"');
  expect(html).toContain('href="/jobs/new?edit=saved%2Fid"');
});

it.each([false, true])("describes bot timing in words and offers its editor on phone=%s", phone => {
  fixture.phone = phone;
  const html = render({}, [{ ...botRoutine, schedule: "CRON_TZ=Europe/London 0 9 * * 1", timezone: "Europe/London" }]);
  expect(html).toContain("Mondays at 09:00 (Europe/London)");
  expect(html).not.toContain("CRON_TZ=");
  expect(html).not.toContain("0 9 * * 1");
  expect(html).not.toContain("Europe/London · Europe/London");
  expect(html).toContain("Edit or delete");
});
