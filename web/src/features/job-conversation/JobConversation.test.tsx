import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { jobThreads } from "../../hearth/jobThreads";
import type { Job } from "../../hearth/model";
import { JobConversation } from ".";

const session = vi.hoisted(() => ({ value: { messages: [] as object[], busy: false, turnId: undefined as string | undefined, ask: undefined as object | undefined } }));
vi.mock("../../components/ChatSessions", () => ({ useBotChat: () => ({ session: session.value, send: vi.fn(), stop: vi.fn(), history: vi.fn(), showsReplies: () => undefined }) }));
vi.mock("../../components/Composer", () => ({ Composer: ({ label, busyHint }: { label: string; busyHint?: string }) => <textarea aria-label={label} title={busyHint} /> }));

const job = { id: "scan", number: 2, title: "Scan", outcome: "Compare them", bot: "fern", team: "hollow", context: "", formats: [], created: "2026-12-30T09:00:00Z", state: "working" } as Job;
const render = () => renderToStaticMarkup(<MemoryRouter><JobConversation thread={jobThreads({ jobs: [job], live: [], deliveries: [] })[0]} name="Fern" you="James"
  botName={id => id} deliveries={[]} approvals={[]} /></MemoryRouter>);

it("opens with the request and a reply box for this job", () => {
  session.value = { messages: [], busy: false, turnId: undefined, ask: undefined };
  const html = render();
  expect(html).toContain('aria-label="HOB-2 thread"');
  expect(html).toContain('<p class="txt hb-thread-text">Compare them</p>');
  expect(html).toContain('aria-label="Message Fern about this job"');
  // What happened is on the record, not in the talk.
  expect(html).not.toContain("took this job");
});

it("shows a reply arriving, and says when the hob is busy elsewhere", () => {
  session.value = { messages: [{ kind: "said", id: "message-c1", from: "me", text: "Which?", at: 2, job: "scan" }], busy: true, turnId: "c1", ask: undefined };
  expect(render()).toContain('aria-busy="true"');
  session.value = { messages: [], busy: true, turnId: "other", ask: undefined };
  expect(render()).toContain("Fern is busy. You can reply when it finishes.");
});
