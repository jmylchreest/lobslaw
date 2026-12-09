import { describe, expect, it } from "vitest";
import fixtureJSON from "./hearth/contracts.fixture.json?raw";
import type { AgendaReason, DailyAgenda, DailyEvent } from "./hearth/model";
import { fromBinary, fromJsonString, fromJson, toBinary, toJson } from "@bufbuild/protobuf";
import { ConsoleBotPatchSchema, ConsoleBotSchema, TaskApprovalRecordSchema } from "./gen/lobslaw/v1/lobslaw_pb";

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
