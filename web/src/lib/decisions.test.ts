import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { api, type TaskApproval } from "../api";
import { forgetAll, outdated, REPLY_MS, send, useDecision } from "./decisions";

const task = { id: "task", actor: "bot:pip", revision: "1", state: "TASK_APPROVAL_STATE_WAITING" } as TaskApproval;
const taken = { ...task, revision: "2", state: "TASK_APPROVAL_STATE_READY" } as TaskApproval;
const phase = () => renderToStaticMarkup(createElement(() => useDecision(task.id)?.phase));

afterEach(() => { forgetAll(); vi.useRealTimers(); vi.restoreAllMocks(); });

it("keeps a reply that arrives after it was given up as lost", async () => {
  vi.useFakeTimers();
  let read!: (answer: { record: TaskApproval }) => void;
  vi.spyOn(api, "taskApproval").mockReturnValue(new Promise(resolve => { read = resolve; }));
  let reply!: (answer: { record: TaskApproval }) => void;
  void send(task, "once", () => new Promise(resolve => { reply = resolve; }));
  await vi.advanceTimersByTimeAsync(REPLY_MS);
  expect(phase()).toBe("lost");
  reply({ record: taken });
  await vi.advanceTimersByTimeAsync(0);
  read?.({ record: task });
  await vi.advanceTimersByTimeAsync(0);
  expect(phase()).toBe("accepted");
});

it("drops an accepted answer once a different operation has come, however that one ended", () => {
  const asked = { ...task, operation: { action: "tool:web_fetch", resource: "https://example.com" } } as TaskApproval;
  const record = { ...asked, revision: "2", state: "TASK_APPROVAL_STATE_READY" } as TaskApproval;
  const decision = { offer: "once", asked, phase: "accepted", record } as const;
  const later = (state: string, fields: Partial<TaskApproval> = {}) => outdated(decision, { ...asked, revision: "6", state: `TASK_APPROVAL_STATE_${state}`, ...fields } as TaskApproval);
  for (const state of ["RUNNING", "EXPIRED", "COMPLETED"]) {
    expect(later(state, { operation: { action: "tool:shell", resource: "rm" } })).toBe(true);
    expect(later(state)).toBe(false);
    expect(later(state, { operation: undefined })).toBe(false);
  }
  expect(later("WAITING")).toBe(true);
  expect(outdated(decision, record)).toBe(false);
});
