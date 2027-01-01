import { expect, it } from "vitest";
import type { Bot, InboxItem, TaskApproval } from "../api";
import type { Job, Snapshot } from "./model";
import { clock, deliveryKind, deliveryTag, fileGroups, fileKilobytes, fileTime, hobRole, hobStatus, inboxSummary, listTime, nextRunParts, plainText, reportVersion, teamActivity, teamSummary, type FileQuery } from "./presentation";
import type { Delivery } from "./model";

const bot = { id: "bracken", enabled: true, is_coordinator: true, description: "Briefs & triage" } as Bot;
const approval = (id: string, actor = "bot:bracken", state = "TASK_APPROVAL_STATE_WAITING"): TaskApproval => ({ id, actor, state, revision: "1" } as TaskApproval);

it("scopes deliveries and decisions, and deduplicates linked approvals", () => {
  const state = { jobs: [
    { id: "job", bot: bot.id, team: "ours", state: "waiting", task: "linked" },
    { id: "elsewhere", team: "theirs", state: "waiting" },
  ] as Job[], deliveries: [
    { id: "one", team: "ours", read: false }, { id: "two", team: "ours", read: false },
    { id: "read", team: "ours", read: true }, { id: "archive", team: "ours", archived: true },
    { id: "foreign", team: "theirs", read: false },
  ].map(d => ({ title: `Update ${d.id}`, kind: "update", text: "", bot: bot.id, date: "", read: false, archived: false, ...d })) } as Snapshot;
  const result = inboxSummary(state, "ours", [bot], [approval("linked"), approval("separate"), approval("foreign", "bot:other"), approval("done", "bot:bracken", "TASK_APPROVAL_STATE_APPROVED")], { bracken: { ask: {} }, other: { ask: {} } });
  expect(result.needsYou).toBe(4);
  expect(result.otherApprovals.map(a => a.id)).toEqual(["separate", "foreign"]);
  expect(result.prompts.map(b => b.id)).toEqual([bot.id]);
  expect(inboxSummary(undefined, "ours", [bot], [], {}).needsYou).toBe(0);
});

it("uses the configured role and the same available state with or without past deliveries", () => {
  expect(hobRole(bot)).toBe("Briefs & triage");
  expect(hobRole({ ...bot, description: "" })).toBe("Chief of staff");
  expect(hobRole({ description: "", is_coordinator: false })).toBe("Specialist");
  expect(hobStatus(bot, undefined, [], {}, [])).toBe("Available");
  expect(hobStatus(bot, { deliveries: [{ bot: bot.id, kind: "result" }] } as Snapshot, [], {}, [])).toBe("Available");
});

it("uses live conversations, jobs, approvals and claimed work for status with explicit precedence", () => {
  const state = { jobs: [{ bot: bot.id, state: "queued" }] } as Snapshot;
  expect(hobStatus(bot, state, [], {}, [])).toBe("Working");
  expect(hobStatus(bot, undefined, [], { bracken: { busy: true } }, [])).toBe("Working");
  expect(hobStatus(bot, undefined, [], {}, [{ recipient: bot.id, status: "claimed" }] as InboxItem[])).toBe("Working");
  expect(hobStatus(bot, state, [approval("approval")], {}, [])).toBe("Needs you");
  expect(hobStatus(bot, state, [], { bracken: { ask: {} } }, [])).toBe("Needs you");
  expect(hobStatus({ ...bot, enabled: false }, state, [approval("approval")], {}, [])).toBe("Off duty");
});

it("sums up the team in one line, as the Team board does", () => {
  expect(teamSummary([{ name: "Fern", status: "Needs you" }, { name: "Pip", status: "Working" }, { name: "Bracken", status: "Available" }]))
    .toBe("One hob needs you. Pip is working; Bracken is free for new work.");
  expect(teamSummary([{ name: "Fern", status: "Needs you" }, { name: "Pip", status: "Needs you" }, { name: "Bracken", status: "Off duty" }])).toBe("Two hobs need you.");
  expect(teamSummary([{ name: "Fern", status: "Available" }, { name: "Pip", status: "Available" }, { name: "Bracken", status: "Available" }]))
    .toBe("Fern, Pip and Bracken are free for new work.");
  expect(teamSummary([])).toBe("See what’s in progress and what’s ready to read.");
});

it("counts the hobs whose cards say they need you, an uncertain outcome included, so the summary agrees with the cards", () => {
  const bots = [bot, { ...bot, id: "fern", is_coordinator: false }, { ...bot, id: "pip", is_coordinator: false }] as Bot[];
  const job = (id: string, owner: string, state: string) => ({ id, bot: owner, state, team: "ours", title: id, created: "2026-12-06T12:00:00Z" });
  const state = { jobs: [job("scan", "fern", "uncertain"), job("draft", "pip", "working")], deliveries: [] } as unknown as Snapshot;
  const people = bots.map(b => ({ name: b.id, status: hobStatus(b, state, [approval("task-1", "bot:bracken")], {}, []) }));
  const cards = people.filter(p => p.status === "Needs you").length;
  expect(cards).toBe(2);
  expect(teamSummary(people)).toBe("Two hobs need you. pip is working.");
});

it("lists the team's handoffs, deliveries and requests newest first, and only this team's", () => {
  const bots = [bot, { ...bot, id: "pip", display_name: "Pip", is_coordinator: false }] as Bot[];
  const work = (id: string, status: string, created: string, completed?: string) => ({ id, recipient: "pip", sender: "bot:bracken", subject: "Summarise the queue", kind: "task", status, created_at: created, completed_at: completed } as unknown as InboxItem);
  const delivery = (id: string, bot: string, date: string, archived = false) => ({ id, title: `Report ${id}`, bot, date, archived } as Delivery);
  const rows = teamActivity({
    activity: [work("a", "claimed", "2026-12-06T08:06:00Z"), work("b", "done", "2026-12-06T07:00:00Z", "2026-12-06T07:30:00Z"), { ...work("c", "claimed", "2026-12-06T09:00:00Z"), recipient: "stranger" }],
    deliveries: [delivery("1", "bracken", "2026-12-06T08:05:00Z"), delivery("2", "bracken", "2026-12-06T09:30:00Z", true)],
    waiting: [{ id: "scan", bot: "pip", title: "Pricing scan", state: "waiting", created: "2026-12-06T07:55:00Z" } as Job],
    approvals: [approval("task-1", "bot:pip")],
    bots,
  });
  expect(rows.map(row => [row.kind, row.bot, row.text, row.tail ?? "", row.link?.to ?? ""])).toEqual([
    ["Handoff", "pip", "started Summarise the queue", " for bracken", ""],
    ["Delivered", "bracken", "delivered", "", "/inbox/1"],
    ["Needs you", "pip", "paused Pricing scan until you decide", "", ""],
    ["Finished", "pip", "finished Summarise the queue", " for bracken", ""],
    ["Needs you", "pip", "is waiting for your approval", "", ""],
  ]);
  expect(teamActivity({ activity: [], deliveries: [], waiting: [], approvals: [], bots, limit: 1 })).toEqual([]);
});

it("removes only Markdown syntax, leaving a lone #, _ or > as written", () => {
  expect(plainText("## **Prices** rose at `two`")).toBe("Prices rose at two");
  expect(plainText("Issue #42 on file_name > limit")).toBe("Issue #42 on file_name > limit");
  expect(plainText("See [the pricing log](https://example.com/log) and ![a chart](chart.png)")).toBe("See the pricing log and a chart");
  expect(plainText("Delivery *times* slipped; _two_ suppliers, 3 * 4 = 12")).toBe("Delivery times slipped; two suppliers, 3 * 4 = 12");
  expect(plainText("> __Bold__ and `code` in [a link](x)")).toBe("Bold and code in a link");
});

it("shows a list time as the reader's clock today and the day and month before that", () => {
  const now = new Date(2026, 11, 9, 15, 0);
  expect(listTime(new Date(2026, 11, 9, 8, 5).toISOString(), now)).toBe(new Date(2026, 11, 9, 8, 5).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }));
  expect(listTime(new Date(2026, 11, 9, 18, 30).getTime(), now)).toMatch(/(18|6).30/);
  expect(listTime(new Date(2026, 11, 7, 8, 5).toISOString(), now)).toBe(new Date(2026, 11, 7).toLocaleDateString([], { day: "numeric", month: "short" }));
});

it("gives a next run's clock time and says today, tomorrow or the date", () => {
  const now = new Date(2026, 11, 9, 23, 0);
  const at = (day: number) => new Date(2026, 11, day, 6, 30).toISOString();
  expect(nextRunParts(new Date(2026, 11, 9, 23, 30).toISOString(), now)).toEqual({ time: clock(new Date(2026, 11, 9, 23, 30).getTime()), day: "today" });
  expect(nextRunParts(at(10), now)).toEqual({ time: clock(at(10)), day: "tomorrow" });
  expect(nextRunParts(at(12), now)).toEqual({ time: clock(at(12)), day: new Date(2026, 11, 12).toLocaleDateString([], { day: "numeric", month: "short" }) });
});

it("rounds a file size up to whole kilobytes and never shows less than one", () => {
  expect(fileKilobytes(0)).toBe(1);
  expect(fileKilobytes(1)).toBe(1);
  expect(fileKilobytes(1024)).toBe(1);
  expect(fileKilobytes(1025)).toBe(2);
});

it("names each kind of delivery the same way on its row and its reading pane", () => {
  expect(deliveryKind({ artifact: "a1", kind: "result" })).toEqual({ label: "Report", verb: "delivered a report" });
  expect(deliveryKind({ kind: "reminder" })).toEqual({ label: "Reminder", verb: "sent a reminder" });
  expect(deliveryKind({ kind: "update" })).toEqual({ label: "Update", verb: "sent an update" });
  expect(deliveryKind({ kind: "result" })).toEqual({ label: "Delivery", verb: "delivered" });
});

it("tags a row with its saved file's format, or MD for a note with no file", () => {
  expect(deliveryTag([{ format: "pdf" }, { format: "csv" }])).toBe("PDF");
  expect(deliveryTag([{ format: "csv" }])).toBe("CSV");
  expect(deliveryTag([])).toBe("MD");
  expect(deliveryTag()).toBe("MD");
});

// Local times, so days split the same way in any zone.
const at = (day: number, hour = 9) => new Date(2026, 11, day, hour).toISOString();
const now = new Date(2026, 11, 30, 18);
const sent = (id: string, extra: Partial<Delivery> = {}): Delivery =>
  ({ id, title: id, kind: "result", text: "", bot: "pip", team: "ours", date: at(30), read: true, archived: false, ...extra });
const version = (number: number, day: number, formats: string[], text = "") =>
  ({ number, date: at(day), job: "job", text, files: formats.map(format => ({ name: `${format}-v${number}.${format}`, format, size: 1 })) });
const saved = {
  artifacts: [
    { id: "report", title: "Support report", bot: "pip", team: "ours", approved: 2, versions: [version(1, 20, ["csv"], "kettle"), version(2, 30, ["pdf", "md"])] },
    { id: "old", title: "Old list", bot: "fern", team: "ours", versions: [version(1, 22, ["csv"])] },
    { id: "gone", title: "Put away", bot: "fern", team: "ours", versions: [version(1, 29, ["pdf"])] },
    { id: "theirs", title: "Other team", bot: "pip", team: "other", versions: [version(1, 30, ["pdf"])] },
  ],
  deliveries: [
    sent("r1", { artifact: "report", read: false }),
    sent("r2", { artifact: "report" }),
    sent("o1", { artifact: "old" }),
    sent("g1", { artifact: "gone", archived: true, read: false }),
    sent("note/1", { title: "Morning brief", text: "Rain later", bot: "bracken", date: at(30, 6), read: false, kind: "update" }),
  ],
};
const query: FileQuery = { show: "all", search: "", format: "", bot: "", sort: "newest" };
const files = (change: Partial<FileQuery> = {}) => fileGroups(saved, "ours", { ...query, ...change }, now);
const titles = (change: Partial<FileQuery> = {}) => files(change).groups.flatMap(g => g.files.map(f => f.title));

it("excludes reminders without artifacts from every Files view and count", () => {
  const state = { artifacts: [], deliveries: [sent("ping", { kind: "reminder", read: false }), sent("archived", { kind: "reminder", read: false, archived: true })] };
  for (const change of [{}, { show: "unread" }, { show: "archived" }, { search: "ping" }, { format: "note" }, { bot: "pip" }] as Partial<FileQuery>[]) {
    expect(fileGroups(state, "ours", { ...query, ...change }, now)).toEqual({ groups: [], unread: 0, total: 0 });
  }
  const attached = { artifacts: saved.artifacts.slice(0, 1), deliveries: [sent("report-ping", { kind: "reminder", artifact: "report", read: false })] };
  const kept = fileGroups(attached, "ours", { ...query, show: "unread" }, now);
  expect([kept.total, kept.unread]).toEqual([1, 1]);
  expect(kept.groups[0].files[0]).toMatchObject({ to: "/artifacts/report", unread: [{ id: "report-ping" }] });
  const missing = fileGroups({ artifacts: [], deliveries: attached.deliveries }, "ours", query, now);
  expect([missing.total, missing.unread, missing.groups[0].files[0].to]).toEqual([1, 1, "/inbox/report-ping"]);
});

it.each(["", "  ", "Reminder", "Note", "Update", " nOtE "])("uses the first text line for a generic note title %j", title => {
  const state = { artifacts: [], deliveries: [sent("note", { title, text: "  Bring the notebook to the meeting  \nA second line" })] };
  expect(fileGroups(state, "ours", query, now).groups[0].files[0].title).toBe("Bring the notebook to the meeting");
});

it("shortens note titles at a word boundary, or within an unbroken word", () => {
  const title = (text: string) => fileGroups({ artifacts: [], deliveries: [sent("note", { title: "Note", text })] }, "ours", query, now).groups[0].files[0].title;
  expect(title("Bring the notebook to the meeting and remember to take the printed agenda")).toBe("Bring the notebook to the meeting and remember to take the…");
  expect(title("a".repeat(70))).toBe(`${"a".repeat(59)}…`);
  expect(title("x".repeat(60))).toBe("x".repeat(60));
  expect(title("")).toBe("Note");
});

it("lists each saved file once beside notes, newest first and split at midnight", () => {
  const { groups, unread, total } = files();
  expect(groups.map(g => [g.title, g.files.map(f => f.title)])).toEqual([["Today", ["Support report", "Morning brief"]], ["Earlier", ["Old list"]]]);
  expect([unread, total]).toEqual([2, 4]);
  expect(groups[0].files[0]).toMatchObject({ to: "/artifacts/report", format: "PDF · Markdown", version: 2, approved: true, unread: [{ id: "r1" }] });
  expect(groups[0].files[1]).toMatchObject({ to: "/inbox/note%2F1", format: "Note", approved: false });
  expect(groups[1].files[0]).toMatchObject({ unread: [], archived: false });
});

it("shows unread and archived separately, archived only when every delivery is", () => {
  expect(titles({ show: "unread" })).toEqual(["Support report", "Morning brief"]);
  expect(titles({ show: "archived" })).toEqual(["Put away"]);
  const half = { artifacts: saved.artifacts.slice(0, 1), deliveries: [sent("a", { artifact: "report", archived: true }), sent("b", { artifact: "report" })] };
  expect(fileGroups(half, "ours", { ...query, show: "archived" }, now).groups).toEqual([]);
});

it("leaves out a version that was archived unread", () => {
  const unread = (current: Partial<Delivery>, show: FileQuery["show"] = "all") => {
    const deliveries = [sent("a", { artifact: "report", archived: true, read: false }), sent("b", { artifact: "report", ...current })];
    const found = fileGroups({ artifacts: saved.artifacts.slice(0, 1), deliveries }, "ours", { ...query, show }, now);
    return [found.unread, found.groups[0].files[0].unread.map(d => d.id)];
  };
  expect(unread({ read: true })).toEqual([0, []]);
  expect(unread({ read: false })).toEqual([1, ["b"]]);
  expect(unread({ read: true, archived: true }, "archived")).toEqual([0, ["a"]]);
});

it("keeps a file archived after a full Inbox clears its entry", () => {
  const cleared = { ...saved, deliveries: saved.deliveries.filter(d => d.id !== "g1") };
  const shown = (show: FileQuery["show"]) => fileGroups(cleared, "ours", { ...query, show }, now).groups.flatMap(g => g.files.map(f => f.title));
  expect(shown("archived")).toEqual(["Put away"]);
  expect(shown("all")).toEqual(titles());
});

it("filters by type, hob and words in any version, and reverses the days", () => {
  expect(titles({ format: "note" })).toEqual(["Morning brief"]);
  expect(titles({ format: "csv" })).toEqual(["Support report", "Old list"]);
  expect(titles({ bot: "fern" })).toEqual(["Old list"]);
  for (const search of ["KETTLE", "md-v2", "support"]) expect(titles({ search }), search).toEqual(["Support report"]);
  expect(titles({ search: "rain" })).toEqual(["Morning brief"]);
  expect(files({ sort: "oldest" }).groups.map(g => g.title)).toEqual(["Earlier", "Today"]);
  expect(titles({ sort: "oldest" })).toEqual(["Old list", "Morning brief", "Support report"]);
});

it("lists a delivery as a note when its file is not there", () => {
  const lost = { artifacts: saved.artifacts, deliveries: [sent("lost", { artifact: "nowhere" }), sent("moved", { artifact: "theirs" })] };
  const notes = fileGroups(lost, "ours", query, now).groups.flatMap(g => g.files).filter(f => f.format === "Note");
  expect(notes.map(f => f.to)).toEqual(["/inbox/lost", "/inbox/moved"]);
});

it("gives each saved file only its own deliveries", () => {
  expect(files().groups.flatMap(g => g.files).map(f => [f.title, f.unread.map(d => d.id)])).toEqual(
    [["Support report", ["r1"]], ["Morning brief", ["note/1"]], ["Old list", []]]);
});

it("finds a report to ask about only for its own hob, team and version", () => {
  const state = { artifacts: [{ id: "plan", bot: "fern", team: "ours", versions: [{ number: 1 }, { number: 2 }] }] } as Snapshot;
  expect(reportVersion(state, "ours", "fern", { id: "plan", version: 2 })?.id).toBe("plan");
  expect(reportVersion(state, undefined, "fern", { id: "plan", version: 1 })?.id).toBe("plan");
  expect(reportVersion(state, "ours", "fern", { id: "plan", version: 99 })).toBeUndefined();
  expect(reportVersion(state, "ours", "pip", { id: "plan", version: 2 })).toBeUndefined();
  expect(reportVersion(state, "theirs", "fern", { id: "plan", version: 2 })).toBeUndefined();
  expect(reportVersion({ artifacts: null }, "ours", "fern", { id: "plan", version: 2 })).toBeUndefined();
});

it("keeps each note apart, even with the same title", () => {
  const twice = { artifacts: [], deliveries: [sent("one", { title: "Reminder" }), sent("two", { title: "Reminder" })] };
  expect(fileGroups(twice, "ours", query, now).total).toBe(2);
});

it("adds the year to a date from another year", () => {
  const before = new Date(2025, 11, 23, 9).toISOString();
  expect(fileTime(before, now)).toBe(new Date(before).toLocaleDateString([], { day: "numeric", month: "long", year: "numeric" }));
  expect(fileTime(before, now)).toContain("2025");
});

it("dates a file by clock today, weekday this week, then day and month", () => {
  expect(fileTime(at(30), now)).toBe(clock(at(30)));
  expect(fileTime(at(24), now)).toBe(new Date(at(24)).toLocaleDateString([], { weekday: "long" }));
  expect(fileTime(at(23), now)).toBe(new Date(at(23)).toLocaleDateString([], { day: "numeric", month: "long" }));
});

it("keeps other teams' approvals in their team and includes actors outside every roster", () => {
  const ours = { ...bot, group_id: "ours" };
  const theirs = { id: "other", group_id: "theirs" } as Bot;
  const state = { jobs: [
    { id: "ours", team: "ours", bot: ours.id, state: "waiting", task: "linked" },
    { id: "theirs", team: "theirs", bot: theirs.id, state: "waiting", task: "foreign" },
  ], deliveries: [] } as unknown as Snapshot;
  const requests = [approval("linked"), approval("foreign", "bot:other"), approval("unrostered", "bot:outside"), approval("no-team", "bot:unassigned")];
  const roster = [ours, theirs, { id: "unassigned" } as Bot];
  const result = inboxSummary(state, "ours", [ours], requests, {}, roster);
  expect(result.requests.map(a => a.id)).toEqual(["linked", "unrostered", "no-team"]);
  expect(result.otherApprovals.map(a => a.id)).toEqual(["unrostered", "no-team"]);
  expect(result.needsYou).toBe(3);
});
