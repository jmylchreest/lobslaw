import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { RequestActionsProvider } from "../../hearth/requestActions";
import type { Job } from "../../hearth/model";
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
