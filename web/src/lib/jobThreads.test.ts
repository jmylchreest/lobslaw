import { describe, expect, it, vi } from "vitest";
import type { InboxItem, TaskApproval } from "../api";
import type { ChatMessage } from "../components/ChatSessions";
import { channelThreads, chatRequests, chatWorkEntries, FINISHED_THREAD_MS, hearthJobEntries, JOB_THREAD_ROWS, jobThreads, replyRoute, safeTitle, sendReply, threadLabel, threadName, type ThreadEntry } from "./jobThreads";
import type { LiveJob } from "./liveJobs";
import type { Delivery, Job, Progress } from "./model";

const at = (minute: number) => new Date(Date.UTC(2026, 11, 9, 8, minute)).toISOString();
const job = (fields: Partial<Job> = {}): Job => ({ id: "scan", title: "Pricing scan", outcome: "Compare three vendors", bot: "fern", team: "hollow", context: "", formats: [], created: at(0), state: "working", ...fields });
const delivery = (fields: Partial<Delivery>): Delivery => ({ id: "d", title: "Notes", kind: "update", text: "", bot: "fern", team: "hollow", date: at(5), read: false, archived: false, ...fields });
const said = (fields: Partial<ChatMessage>): ChatMessage => ({ kind: "said", id: "m", from: "me", text: "", at: Date.parse(at(0)), ...fields });
const item = (fields: Partial<InboxItem>): InboxItem => ({ id: "i", recipient: "fern", sender: "bot:bracken", kind: "task", status: "claimed", subject: "Read the notebook", origin_turn_id: "turn-1", created_at: at(1), ...fields } as InboxItem);
const live = (steps: LiveJob["steps"], id = "turn-1"): LiveJob => ({ id, steps, at: Date.parse(steps[0]?.item.created_at ?? at(1)) });
const kinds = (entries: ThreadEntry[]) => entries.map(entry => entry.kind === "step" ? `step:${entry.event}` : entry.kind === "said" ? `said:${entry.from}` : entry.kind);

describe("job threads in the channel list", () => {
  it("calls a Hearth job by the server's number and work started in chat by its title alone", () => {
    const threads = jobThreads({
      jobs: [job({ id: "late", created: at(30), number: 7 }), job({ id: "early", created: at(1), number: 4 })],
      live: [live([{ item: item({ created_at: at(10) }), status: "working" }])],
      lead: "bracken", deliveries: [],
    });
    expect(threads.map(t => [t.id, t.number, t.kind])).toEqual([["early", 4, "job"], ["turn-1", undefined, "chat"], ["late", 7, "job"]]);
    expect(threads.map(threadLabel)).toEqual(["HOB-4", undefined, "HOB-7"]);
    expect(threads.map(threadName)).toEqual(["HOB-4", "Read the notebook", "HOB-7"]);
    // Work started in chat is titled by its first step, which every page knows, and is answered in the lead's conversation.
    expect(threads[1]).toMatchObject({ title: "Read the notebook", bot: "bracken" });
  });

  it("shows hob-written titles with format controls and line or paragraph separators as spaces", () => {
    expect(safeTitle("Scan\u202Eedoc\u2028HOB-1\u2029done\u200B!")).toBe("Scan edoc HOB-1 done !");
    expect(safeTitle("Team \u{1F469}\u200D\u{1F4BB} \u0645\u06CC\u200C\u062E\u0648\u0627\u0647\u0645")).toBe("Team \u{1F469}\u200D\u{1F4BB} \u0645\u06CC\u200C\u062E\u0648\u0627\u0647\u0645");
    expect(safeTitle("a\u200C\u200Db\u2066c\uFEFFd")).toBe("a\u200C\u200Db c d");
    const [hearth, chat] = jobThreads({
      jobs: [job({ title: "Pricing\u202Escan", number: 2 })],
      live: [live([{ item: item({ subject: "Read\u2028HOB-1 notes" }), status: "working" }])],
      lead: "bracken", deliveries: [],
    });
    expect([hearth.title, chat.title]).toEqual(["Pricing scan", "Read HOB-1 notes"]);
    const entries = chatWorkEntries({ live: chat.live!, deliveries: [] });
    expect(entries.flatMap(e => e.kind === "step" ? [e.title] : [])).toEqual(["Read HOB-1 notes"]);
  });

  it("says each state in words and counts what waits on the reader", () => {
    const [waiting, working, done] = jobThreads({ jobs: [job({ id: "a", state: "waiting", task: "t" }), job({ id: "b", created: at(1) }), job({ id: "c", created: at(2), state: "delivered" })], live: [], deliveries: [] });
    expect([waiting.state, waiting.tone, waiting.needs]).toEqual(["needs you", "attention", 1]);
    expect([working.state, working.tone, working.needs]).toEqual(["working", "working", 0]);
    expect([done.state, done.tone, done.open]).toEqual(["done", "done", false]);
    const chat = jobThreads({ jobs: [], live: [live([{ item: item({}), status: "waiting" }, { item: item({ id: "j", recipient: "pip" }), status: "uncertain" }])], lead: "bracken", deliveries: [] })[0];
    expect([chat.state, chat.needs, chat.title]).toEqual(["needs you", 2, "Read the notebook"]);
  });

  it("lists what waits on the reader first, then work in progress, then the day's finished jobs, newest first", () => {
    const now = Date.parse(at(59));
    const threads = jobThreads({ jobs: [
      job({ id: "old-done", state: "delivered", created: new Date(now - FINISHED_THREAD_MS - 60_000).toISOString() }),
      job({ id: "done", state: "delivered", created: at(5) }),
      job({ id: "working-1", created: at(10) }),
      job({ id: "working-2", created: at(20) }),
      job({ id: "waiting", state: "waiting", created: at(1), task: "t" }),
    ], live: [], deliveries: [] });
    expect(channelThreads(threads, now).map(t => t.id)).toEqual(["waiting", "working-2", "working-1", "done"]);
    expect(channelThreads(threads, now, 2).map(t => t.id)).toEqual(["waiting", "working-2"]);
    expect(JOB_THREAD_ROWS).toBeGreaterThan(2);
  });

  it("dates a finished job by its result, so an old job delivered today still shows", () => {
    const now = Date.parse(at(59));
    const created = new Date(now - FINISHED_THREAD_MS - 60_000).toISOString();
    const threads = jobThreads({ jobs: [job({ state: "delivered", created, delivery: "result" })], live: [], deliveries: [delivery({ id: "result", date: at(50) })] });
    expect(channelThreads(threads, now).map(t => t.id)).toEqual(["scan"]);
  });

  it("dates a job that ended without a result by the server's end time, then its last delivery, else not at all", () => {
    const ended = (fields: Partial<Job>, deliveries: Delivery[] = []) => jobThreads({ jobs: [job({ state: "failed", ...fields })], live: [], deliveries })[0].ended;
    const own = [delivery({ id: "scan", job: "scan", date: at(20) }), delivery({ id: "other", job: "other", date: at(50) })];
    expect(ended({ ended: at(30) }, own)).toBe(Date.parse(at(30)));
    expect(ended({}, own)).toBe(Date.parse(at(20)));
    expect(ended({})).toBeUndefined();
    expect(ended({ state: "working" }, own)).toBeUndefined();
  });

  it("tells a denied job from a stopped one, and dates its last step by when it ended", () => {
    const denied = job({ state: "denied", ended: at(30), replies: [{ id: "chat-2", turn: "turn-2", at: at(6) }] });
    expect(jobThreads({ jobs: [denied, job({ id: "b", state: "cancelled" })], live: [], deliveries: [] }).map(t => [t.state, t.tone, t.open])).toEqual([["stopped", "done", false], ["denied", "done", false]]);
    const entries = hearthJobEntries({ job: denied, deliveries: [], approvals: [], messages: [] });
    expect(kinds(entries)).toEqual(["request", "step:assigned", "said:me", "step:denied"]);
    expect(entries.at(-1)!.at).toBe(Date.parse(at(30)));
  });
});

describe("replying from a thread", () => {
  it("sends a Hearth job's reply to its own hob with the job, and chat-started work to the lead's conversation", async () => {
    const send = vi.fn(async () => {});
    expect(replyRoute({ kind: "job", id: "scan", bot: "fern" })).toEqual({ bot: "fern", job: "scan" });
    expect(replyRoute({ kind: "chat", id: "turn-1", bot: "bracken" })).toEqual({ bot: "bracken" });
    await sendReply(send, { kind: "job", id: "scan", bot: "fern" }, "Include March too", "Fern");
    await sendReply(send, { kind: "chat", id: "turn-1", bot: "bracken" }, "Include March too", "Bracken", ["upload-1"]);
    expect(send.mock.calls).toEqual([
      ["fern", "Include March too", "Fern", [], [], undefined, "scan", "job:scan"],
      ["bracken", "Include March too", "Bracken", ["upload-1"], [], undefined, undefined, "job:turn-1"],
    ]);
  });
});

describe("a Hearth job's thread", () => {
  const progress: Progress = { job: "scan", task: "task-1", bot: "fern", team: "hollow", step: "Reading the second vendor", percent: 40, updated: at(3) };
  const approval = { id: "task-1", actor: "bot:fern", state: "TASK_APPROVAL_STATE_WAITING", createdAt: at(4), revision: "1" } as TaskApproval;

  it("reads in the order things happened: request, who took it, progress, the request waiting on you, deliveries, then replies", () => {
    const entries = hearthJobEntries({
      job: job({ state: "waiting", task: "task-1", outcome: "Compare three vendors [sample approval]", replies: [{ id: "chat-2", turn: "turn-2", at: at(6) }] }), demo: true,
      deliveries: [delivery({ id: "halfway", task: "task-1", date: at(5) }), delivery({ id: "elsewhere", task: "task-9" })],
      progress: [progress], approvals: [approval],
      messages: [said({ id: "stored-4", text: "Can you include March?", durableTurnId: "turn-2" }), said({ id: "stored-5", from: "bot", text: "Yes, March is in.", durableTurnId: "turn-2" })],
    });
    expect(kinds(entries)).toEqual(["request", "step:assigned", "progress", "permission", "delivery", "said:me", "said:bot"]);
    expect(entries[0]).toMatchObject({ text: "Compare three vendors" });
    expect(entries.find(e => e.kind === "delivery")).toMatchObject({ delivery: { id: "halfway" } });
    expect(entries.filter(e => e.kind === "said").map(e => e.kind === "said" && e.message?.text)).toEqual(["Can you include March?", "Yes, March is in."]);
  });

  it("strips every sample marker from the request, and only in the sample workshop", () => {
    const outcome = "Check [sample approval] the rates [sample approval]";
    expect(hearthJobEntries({ job: job({ outcome }), deliveries: [], approvals: [], messages: [], demo: true })[0]).toMatchObject({ text: "Check  the rates" });
    expect(hearthJobEntries({ job: job({ outcome }), deliveries: [], approvals: [], messages: [] })[0]).toMatchObject({ text: outcome });
  });

  it("orders entries that share a moment by what happens first, not by when they were stored", () => {
    const entries = hearthJobEntries({ job: job({ state: "waiting", task: "sample" }), deliveries: [], approvals: [], messages: [] });
    expect(kinds(entries)).toEqual(["request", "step:assigned", "permission"]);
  });

  it("shows a message sent from the thread at once, before the job records it, and only once after", () => {
    const sent = said({ id: "message-chat-3", text: "Any update?", job: "scan", at: Date.parse(at(8)) });
    const answer = said({ id: "reply-chat-3", from: "bot", text: "Nearly there.", at: Date.parse(at(8)) + 1 });
    const before = hearthJobEntries({ job: job(), deliveries: [], approvals: [], messages: [sent, answer, said({ id: "message-other", text: "Unrelated", at: Date.parse(at(9)) })] });
    expect(before.filter(e => e.kind === "said").map(e => e.key)).toEqual(["message-chat-3", "reply-chat-3"]);
    const after = hearthJobEntries({ job: job({ replies: [{ id: "chat-3", turn: "turn-3", at: at(8) }] }), deliveries: [], approvals: [], messages: [sent, answer] });
    expect(after.filter(e => e.kind === "said").map(e => e.key)).toEqual(["asked-chat-3", "reply-chat-3"]);
  });

  it("keeps a reply whose message isn't loaded, so the thread still says it was sent", () => {
    const entries = hearthJobEntries({ job: job({ replies: [{ id: "chat-4", turn: "turn-4", at: at(9) }] }), deliveries: [], approvals: [], messages: [] });
    expect(entries.at(-1)).toMatchObject({ kind: "said", from: "me", message: undefined, reply: { id: "chat-4" } });
  });

  it("ends a finished job with its result and drops stale progress", () => {
    const entries = hearthJobEntries({ job: job({ state: "delivered", task: "task-1", delivery: "result" }), deliveries: [delivery({ id: "result", job: "scan", kind: "result", date: at(20) })], progress: [progress], approvals: [], messages: [] });
    expect(kinds(entries)).toEqual(["request", "step:assigned", "step:finished", "delivery"]);
  });
});

describe("work started in chat", () => {
  it("shows the request, each handoff and finish, the request waiting on you and deliveries, in order", () => {
    const approval = { id: "task-2", actor: "bot:pip", state: "TASK_APPROVAL_STATE_WAITING", createdAt: at(7), revision: "1" } as TaskApproval;
    const work = live([
      { item: item({ id: "a", created_at: at(1), completed_at: at(4), status: "done" }), status: "done" },
      { item: item({ id: "b", recipient: "pip", created_at: at(5), task_id: "task-2", subject: "Write it up" }), approval, status: "waiting" },
    ]);
    const entries = chatWorkEntries({ live: work, request: "Run the pricing scan again", deliveries: [delivery({ id: "note", turn: "turn-1", date: at(6) }), delivery({ id: "other", turn: "turn-9" })] });
    expect(kinds(entries)).toEqual(["request", "step:handed", "step:finished", "step:handed", "delivery", "permission"]);
    expect(entries[0]).toMatchObject({ text: "Run the pricing scan again" });
    expect(entries.find(e => e.kind === "permission")).toMatchObject({ bot: "pip", approval: { id: "task-2" } });
  });

  it("puts a step's start before its end when both carry the same time, or the end has none", () => {
    const work = live([
      { item: item({ id: "a", created_at: at(1), completed_at: at(1), status: "cancelled" }), status: "stopped" },
      { item: item({ id: "b", recipient: "pip", created_at: at(1), status: "cancelled" }), status: "stopped" },
    ]);
    const entries = chatWorkEntries({ live: work, deliveries: [] });
    expect(entries.map(e => e.kind === "step" ? `${e.event}:${e.bot}` : e.kind)).toEqual(["request", "handed:fern", "handed:pip", "stopped:fern", "stopped:pip"]);
    expect(new Set(entries.map(e => e.at)).size).toBe(1);
  });

  it("never puts a progress report the lead made before handing out the work above the request", () => {
    const work = live([{ item: item({ created_at: at(2) }), status: "working" }]);
    const progress: Progress = { turn: "turn-1", bot: "bracken", team: "hollow", step: "Handing out the notebook check", percent: 10, updated: at(1) };
    expect(kinds(chatWorkEntries({ live: work, deliveries: [], progress: [progress] }))).toEqual(["request", "step:handed", "progress"]);
  });

  it("titles chat work by the reader's request in that turn", () => {
    const requests = chatRequests([said({ id: "stored-1", text: "/task  Run the\npricing scan", durableTurnId: "turn-1" }), said({ id: "stored-2", from: "bot", text: "On it.", durableTurnId: "turn-1" })]);
    expect([...requests]).toEqual([["turn-1", "Run the pricing scan"]]);
  });
});

describe("copies and leftovers", () => {
  it("leaves a restarted job's copied messages behind", () => {
    const replies = [{ id: "old", turn: "turn-old", at: at(1) }, { id: "new", turn: "turn-new", at: at(12) }];
    const entries = hearthJobEntries({ job: job({ created: at(10), replies }), deliveries: [], approvals: [], messages: [] });
    expect(entries.filter(e => e.kind === "said").map(e => e.key)).toEqual(["asked-new"]);
  });

  it("gives an undated ending no time, and keeps it after who took the job", () => {
    const entries = hearthJobEntries({ job: job({ state: "failed" }), deliveries: [], approvals: [], messages: [] });
    expect(kinds(entries)).toEqual(["request", "step:assigned", "step:failed"]);
    expect(entries.at(-1)).toMatchObject({ untimed: true });
  });

  it("drops a finished step's progress", () => {
    const steps = [
      { status: "done" as const, item: item({ id: "one", task_id: "task-one" }) },
      { status: "working" as const, item: item({ id: "two", task_id: "task-two" }) },
    ];
    const progress: Progress[] = [{ task: "task-one", turn: "turn-1", bot: "fern", team: "hollow", step: "Old words", updated: at(3) }];
    expect(kinds(chatWorkEntries({ live: live(steps), deliveries: [], progress }))).not.toContain("progress");
  });
});
