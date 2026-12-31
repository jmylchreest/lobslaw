import { afterEach, describe, expect, it, vi } from "vitest";
import { fromBinary, fromJsonString, fromJson, toBinary, toJson } from "@bufbuild/protobuf";
import { ConsoleBotPatchSchema, ConsoleBotSchema, TaskApprovalRecordSchema } from "./gen/lobslaw/v1/lobslaw_pb";
import fixtureJSON from "./hearth/contracts.fixture.json?raw";
import * as api from "./api";
import { previewSchedule, searchWorkspace, type AgendaReason, type Cadence, type DailyAgenda, type DailyEvent, type Delivery, type Job, type JobReply, type Progress, type Routine, type SchedulePreview, type ScheduleRequest, type SearchKind, type SearchResponse, type SearchResult, type Snapshot } from "./hearth/model";

describe("generated console contracts", () => {
 it("preserves omitted, false, empty-string and empty-list patches", () => {
  const patch = fromJson(ConsoleBotPatchSchema, { id: "worker", revision: "18446744073709551615", enabled: false, description: "", tools: {} });
  const roundtrip = fromBinary(ConsoleBotPatchSchema, toBinary(ConsoleBotPatchSchema, patch));
  expect(toJson(ConsoleBotPatchSchema, roundtrip)).toEqual({ id: "worker", revision: "18446744073709551615", enabled: false, description: "", tools: {} });
  expect(roundtrip.instructions).toBeUndefined();
  expect(roundtrip.mayMessage).toBeUndefined();
 });
 it("preserves absent, empty and populated edge ceilings", () => {
  for (const raw of [
   '{"id":"reader"}',
   '{"id":"reader","messageCeilings":{}}',
   '{"id":"reader","messageCeilings":{"values":{"worker":{}}}}',
   '{"id":"reader","messageCeilings":{"values":{"worker":{"allow":["read_file","reversible"]}}}}',
   '{"id":"reader","notifyOwnerWhenExposed":false}',
   '{"id":"reader","notifyOwnerWhenExposed":true,"messageCeilings":{"values":{"worker":{"trustedHandoff":true}}}}',
  ]) {
   const patch = fromJsonString(ConsoleBotPatchSchema, raw);
   const restored = fromBinary(ConsoleBotPatchSchema, toBinary(ConsoleBotPatchSchema, patch));
   expect(toJson(ConsoleBotPatchSchema, restored)).toEqual(JSON.parse(raw));
  }
 });
 it("preserves revisions beyond JS number precision", () => {
  const bot = fromJson(ConsoleBotSchema, { revision: "9007199254740993" });
  expect(bot.revision).toBe(9007199254740993n);
  expect(toJson(ConsoleBotSchema, bot).revision).toBe("9007199254740993");
 });
 it("uses generated enum JSON values", () => {
  const task = fromJson(TaskApprovalRecordSchema, { state: "TASK_APPROVAL_STATE_WAITING", revision: "12" });
  expect(toJson(TaskApprovalRecordSchema, task).state).toBe("TASK_APPROVAL_STATE_WAITING");
  expect(() => fromJson(TaskApprovalRecordSchema, { state: "WAITING" })).toThrow();
 });
});

// The dailyAgenda section is real server output, rebuilt and compared by internal/google/calendar/contracts_test.go.
describe("daily agenda contract", () => {
 const reasons = { not_configured: true, no_calendars: true, partial: true } satisfies Record<AgendaReason, true>;
 const fields = new Set<string>(["events", "complete", "warning", "reason", "timezone"] satisfies (keyof DailyAgenda)[]);
 const eventFields = new Set<string>(["title", "start", "allDay", "calendar", "link"] satisfies (keyof DailyEvent)[]);
 const agendas = (JSON.parse(fixtureJSON) as { dailyAgenda: Record<string, Record<string, unknown>> }).dailyAgenda;

 it.each(Object.entries(agendas))("reads %s as a DailyAgenda", (_, agenda) => {
  expect(Object.keys(agenda).filter(key => !fields.has(key))).toEqual([]);
  expect(Array.isArray(agenda.events)).toBe(true);
  expect(typeof agenda.complete).toBe("boolean");
  expect(typeof agenda.timezone).toBe("string");
  if (agenda.warning !== undefined) expect(typeof agenda.warning).toBe("string");
  if (agenda.reason !== undefined) expect(Object.keys(reasons)).toContain(agenda.reason);
  for (const event of agenda.events as Record<string, unknown>[]) {
   expect(Object.keys(event).filter(key => !eventFields.has(key))).toEqual([]);
   expect([typeof event.title, typeof event.start, typeof event.allDay, typeof event.calendar]).toEqual(["string", "string", "boolean", "string"]);
  }
 });

 it("has an example for every reason", () => {
  expect(Object.values(agendas).map(agenda => agenda.reason).sort()).toEqual(Object.keys(reasons).sort());
 });
});
// Each Shape lists a Hearth type's fields, so a fixture section that passes expectShape has exactly the keys the type declares.
type Shape<T> = { [K in keyof T]-?: {} extends Pick<T, K> ? "optional" : "required" };
const fixture: Record<string, unknown> = JSON.parse(fixtureJSON);

function expectShape<T>(value: unknown, shape: Shape<T>): asserts value is T {
 expect(value).toBeTypeOf("object");
 const keys = Object.keys(value as object);
 const known: string[] = Object.keys(shape);
 const required = Object.entries(shape).filter(([, need]) => need === "required").map(([key]) => key);
 expect(keys.filter(key => !known.includes(key))).toEqual([]);
 expect(required.filter(key => !keys.includes(key))).toEqual([]);
}
const instant = (value: string) => expect(new Date(value).toISOString().replace(".000Z", "Z")).toBe(value);

const cadences: Record<Cadence, true> = { quick: true, daily: true, weekdays: true, weekly: true, once: true, custom: true };
const routineShape: Shape<Routine> = {
 id: "required", request: "optional", title: "required", outcome: "required", bot: "required", team: "required", context: "required", formats: "required",
 cadence: "required", time: "required", timezone: "required", date: "optional", days: "optional", paused: "required",
 next: "required", last: "optional", status: "optional", completed: "optional", history: "optional",
};
const previewShape: Shape<SchedulePreview> = { ...routineShape, runs: "required" };

function expectSchedule(value: Routine) {
 expect(Object.keys(cadences)).toContain(value.cadence);
 instant(value.next);
 if (value.completed !== undefined) instant(value.completed);
 if (value.cadence === "once") expect(value.date).toMatch(/^\d{4}-\d{2}-\d{2}$/);
 else expect(value.date).toBeUndefined();
 if (value.cadence === "custom") {
  expect(value.days?.length).toBeGreaterThan(0);
  expect(value.days).toEqual([...new Set(value.days)].sort());
  for (const day of value.days!) expect(Number.isInteger(day) && day >= 0 && day <= 6).toBe(true);
 } else expect(value.days).toBeUndefined();
}

describe("Hearth schedule contracts", () => {
 afterEach(() => vi.restoreAllMocks());
 it.each(["scheduleOnce", "scheduleOnceCompleted", "scheduleCustom"])("%s matches Routine", name => {
  const schedule = fixture[name];
  expectShape<Routine>(schedule, routineShape);
  expectSchedule(schedule);
 });
 it.each([["schedulePreviewCustom", 4], ["schedulePreviewOnce", 1]] as const)("%s matches SchedulePreview with %i runs", (name, count) => {
  const preview = fixture[name];
  expectShape<SchedulePreview>(preview, previewShape);
  expectSchedule(preview);
  expect(preview.runs).toHaveLength(count);
  preview.runs.forEach(instant);
  expect(preview.runs[0]).toBe(preview.next);
 });
 it("posts the request to preview-schedule", async () => {
  const request = vi.spyOn(api, "request").mockResolvedValue(fixture.schedulePreviewCustom);
  const body: ScheduleRequest = { title: "Pricing watch", outcome: "Check competitor pricing pages", bot: "pip", team: "team-1", context: "", formats: ["md"], cadence: "custom", time: "07:00", timezone: "Europe/London", days: [1, 3, 5] };
  await previewSchedule(body);
  expect(request).toHaveBeenCalledWith("/v1/hearth/preview-schedule", { method: "POST", body: JSON.stringify(body) });
 });
 it("sends date only for once and days only for custom", () => {
  const job = { title: "t", outcome: "o", bot: "b", team: "g", context: "", formats: ["md"], time: "07:00", timezone: "Europe/London" };
  const request = (value: ScheduleRequest) => value.cadence;
  expect([
   request({ ...job, cadence: "once", date: "2026-12-24" }),
   request({ ...job, cadence: "custom", days: [1, 3] }),
   request({ ...job, cadence: "daily" }),
   // @ts-expect-error a once schedule needs a date
   request({ ...job, cadence: "once" }),
   // @ts-expect-error a custom schedule needs days
   request({ ...job, cadence: "custom" }),
   // @ts-expect-error days apply only to custom
   request({ ...job, cadence: "daily", days: [1] }),
   // @ts-expect-error a date applies only to once
   request({ ...job, cadence: "weekly", date: "2026-12-24" }),
  ]).toHaveLength(7);
 });
});

const searchKinds: Record<SearchKind, true> = { artifact: true, delivery: true, job: true, schedule: true };
const searchShape: Shape<SearchResponse> = { query: "required", results: "required", truncated: "required" };
const resultShape: Shape<SearchResult> = { type: "required", id: "required", title: "required", snippet: "required", link: "required", bot: "required", date: "required" };

describe("Hearth search contracts", () => {
 afterEach(() => vi.restoreAllMocks());
 it("search matches SearchResponse", () => {
  const search = fixture.search;
  expectShape<SearchResponse>(search, searchShape);
  expect(search.truncated).toBeTypeOf("boolean");
  for (const result of search.results) {
   expectShape<SearchResult>(result, resultShape);
   expect(Object.keys(searchKinds)).toContain(result.type);
   expect(result.link.startsWith("/")).toBe(true);
   expect([...result.snippet].length).toBeLessThanOrEqual(160);
   instant(result.date);
  }
 });
 it("queries the owner's workspace with an encoded q", async () => {
  const request = vi.spyOn(api, "request").mockResolvedValue({ query: "a&b", results: [], truncated: false });
  const signal = new AbortController().signal;
  await searchWorkspace("a&b c", signal);
  expect(request).toHaveBeenCalledWith("/v1/hearth/search?q=a%26b+c", { signal });
 });
});

const jobShape: Shape<Job> = {
 id: "required", title: "required", outcome: "required", bot: "required", team: "required", context: "required", formats: "required",
 created: "required", ended: "optional", state: "required", task: "optional", error: "optional", origin: "optional", delivery: "optional", artifact: "optional", replies: "optional", number: "optional", request: "optional",
};
const replyShape: Shape<JobReply> = { id: "required", turn: "required", at: "required" };
const deliveryShape: Shape<Delivery> = {
 id: "required", title: "required", kind: "required", text: "required", bot: "required", team: "required", date: "required",
 artifact: "optional", version: "optional", job: "optional", turn: "optional", task: "optional", read: "required", archived: "required",
};

describe("Hearth job reply contracts", () => {
 afterEach(() => vi.restoreAllMocks());
 it("jobWithReplies matches Job, each reply a JobReply", () => {
  const job = fixture.jobWithReplies;
  expectShape<Job>(job, jobShape);
  for (const reply of job.replies!) {
   expectShape<JobReply>(reply, replyShape);
   instant(reply.at);
  }
 });
 it("jobWithNumber matches Job and carries a positive whole number", () => {
  const job = fixture.jobWithNumber;
  expectShape<Job>(job, jobShape);
  expect(Number.isInteger(job.number) && job.number! > 0).toBe(true);
 });
 it("deliveryWithTask matches Delivery and names its task", () => {
  const delivery = fixture.deliveryWithTask;
  expectShape<Delivery>(delivery, deliveryShape);
  expect(delivery.task).toBeTruthy();
 });
 it("posts a reply about a job as jobReplyRequest", async () => {
  const sent = fixture.jobReplyRequest as { id: string; bot: string; message: string; job: string };
  const request = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(null, { status: 204 }));
  await api.api.createChatTurn(sent.id, sent.bot, sent.message, undefined, [], undefined, sent.job);
  const [path, init] = request.mock.calls[0] as [string, RequestInit];
  expect(path).toBe("/v1/chat-turns");
  expect(JSON.parse(init.body as string)).toEqual({ ...sent, upload_ids: [] });
 });
});

const progressShape: Shape<Progress> = {
 task: "optional", turn: "optional", job: "optional", bot: "required", team: "required", step: "required", percent: "optional", updated: "required",
};
// The snapshot carries the server's clock so "updated Ns ago" never uses the browser's.
const snapshotProgress: Pick<Shape<Snapshot>, "progress" | "now"> = { progress: "optional", now: "required" };

describe("Hearth progress contracts", () => {
 it.each([["progressJob", "task"], ["progressTurn", "turn"]] as const)("%s matches Progress keyed by %s", (name, key) => {
  const progress = fixture[name];
  expectShape<Progress>(progress, progressShape);
  expect(progress[key]).toBeTruthy();
  expect(progress[key === "task" ? "turn" : "task"]).toBeUndefined();
  if (progress.job !== undefined) expect(progress.task).toBeTruthy();
  expect(progress.step.length).toBeGreaterThan(0);
  if (progress.percent !== undefined) expect(Number.isInteger(progress.percent) && progress.percent >= 0 && progress.percent <= 100).toBe(true);
  instant(progress.updated);
 });
 it("requires the server clock on the snapshot", () => {
  expect(snapshotProgress).toEqual({ progress: "optional", now: "required" });
 });
});
