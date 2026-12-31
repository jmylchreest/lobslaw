import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { api, type TaskApproval } from "../api";
import { forgetAll, REPLY_MS, send, useDecision } from "./decisions";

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
