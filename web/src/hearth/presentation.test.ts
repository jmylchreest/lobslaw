import { expect, it } from "vitest";
import type { Bot, InboxItem, TaskApproval } from "../api";
import type { Job, Snapshot } from "./model";
import { hobRole, hobStatus, inboxSummary } from "./presentation";

const bot = { id: "bracken", enabled: true, is_coordinator: true, description: "Briefs & triage" } as Bot;
const approval = (id: string, actor = "bot:bracken", state = "TASK_APPROVAL_STATE_WAITING"): TaskApproval => ({ id, actor, state, revision: "1" } as TaskApproval);

it("separates unread deliveries from decisions, scopes them and deduplicates linked approvals", () => {
  const state = { jobs: [
    { id: "job", bot: bot.id, team: "ours", state: "waiting", task: "linked" },
    { id: "elsewhere", team: "theirs", state: "waiting" },
  ] as Job[], deliveries: [
    { id: "one", team: "ours", read: false }, { id: "two", team: "ours", read: false },
    { id: "read", team: "ours", read: true }, { id: "archive", team: "ours", archived: true },
    { id: "foreign", team: "theirs", read: false },
  ].map(d => ({ title: `Update ${d.id}`, kind: "update", text: "", bot: bot.id, date: "", read: false, archived: false, ...d })) } as Snapshot;
  const result = inboxSummary(state, "ours", [bot], [approval("linked"), approval("separate"), approval("foreign", "bot:other"), approval("done", "bot:bracken", "TASK_APPROVAL_STATE_APPROVED")], { bracken: { ask: {} }, other: { ask: {} } });
  expect(result.unread).toBe(2);
  expect(result.needsYou).toBe(3);
  expect(result.otherApprovals.map(a => a.id)).toEqual(["separate"]);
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

it("counts repeated unread deliveries once, as the Inbox shows them", () => {
  const delivery = (id: string, read: boolean) => ({ id, title: "Workshop brief", kind: "result", artifact: "report", text: "", bot: bot.id, team: "ours", date: `2026-12-06T0${id}:00:00Z`, read, archived: false });
  const state = { jobs: [], deliveries: [delivery("1", false), delivery("2", false), delivery("3", true)] } as unknown as Snapshot;
  expect(inboxSummary(state, "ours", [bot], [], {}).unread).toBe(1);
});
