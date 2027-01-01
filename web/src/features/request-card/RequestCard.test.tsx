import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { RequestActionsProvider } from "../request-actions";
import type { Job } from "../../lib/model";
import { RequestCard, type RequestCardProps } from "./RequestCard";

vi.mock("../../components/ChatSessions", () => ({ useChatSessions: () => ({ sessions: {}, send: async () => {} }) }));

const job = { id: "scan", bot: "fern", title: "Pricing scan", state: "waiting", task: "task-1" } as Job;
const card = (props: Partial<RequestCardProps> = {}) => renderToStaticMarkup(<MemoryRouter>
  <RequestActionsProvider decideSample={async () => {}} announce={() => {}} threadPath={id => `/bots/${id}`}>
    <RequestCard bot="fern" name="Fern" job={job} {...props} />
  </RequestActionsProvider>
</MemoryRouter>);

it("only ever offers review for a real request", () => {
  for (const task of ["task-1", "sample", undefined]) {
    const html = card({ job: { ...job, task } });
    expect(html, String(task)).toContain(">Review</");
    expect(html).not.toMatch(/Approve|Allow|Deny/);
  }
});

it("answers the sample workshop's request in one click", () => {
  expect(card({ job: { ...job, task: "sample" }, demo: true })).toContain(">Approve once</button>");
});

it("sends a question to the hob's conversation", () => {
  const html = card({ job: undefined, question: "Which date format?" });
  expect(html).toContain("Fern has a question");
  expect(html).toMatch(/href="\/bots\/fern"[^>]*>Answer<\/a>/);
});

it("adds Later only when asked", () => {
  expect(card()).not.toContain(">Later<");
  expect(card({ onLater: () => {} })).toContain(">Later</button>");
});

it("offers Approve and Deny for a waiting recorded invocation", () => {
  const html = card({ approval: { id: "recorded", actor: "bot:fern", revision: "3", state: "TASK_APPROVAL_STATE_WAITING", operation: { action: "tool:exposed_turn", resource: "shell_command", summary: "This turn read untrusted content.", parameters: { command: "ls /" } } } });
  expect(html).toContain(">Approve</button>");
  expect(html).toContain(">Deny</button>");
  expect(html).toContain("ls /");
  expect(html).not.toContain("tool:exposed_turn");
});
