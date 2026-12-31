import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { jobThreads } from "../../hearth/jobThreads";
import type { Job } from "../../hearth/model";
import { JobConversation } from ".";

const session = vi.hoisted(() => ({ value: { messages: [], busy: false } as { messages: object[]; busy: boolean; turnId?: string; ask?: object; asides?: object; error?: Error } }));
vi.mock("../../components/ChatSessions", () => ({ isUnconfirmed: (error: Error | null) => !!error?.message.startsWith("Couldn't confirm"), useBotChat: () => ({ session: session.value, send: vi.fn(), stop: vi.fn(), history: vi.fn(), showsReplies: () => undefined }) }));
vi.mock("../../components/Composer", () => ({ Composer: ({ label, busyHint, context }: { label: string; busyHint?: string; context?: import("react").ReactNode }) => <>{context}<textarea aria-label={label} title={busyHint} /></> }));

const job = { id: "scan", number: 2, title: "Scan", outcome: "Compare them", bot: "fern", team: "hollow", context: "", formats: [], created: "2026-12-30T09:00:00Z", state: "working" } as Job;
const render = (props: object = {}, fields: Partial<Job> = {}) => renderToStaticMarkup(<MemoryRouter><JobConversation thread={jobThreads({ jobs: [{ ...job, ...fields }], live: [], deliveries: [] })[0]} name="Fern" you="James"
  botName={id => id} deliveries={[]} approvals={[]} {...props} /></MemoryRouter>);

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

it("does not say you asked for a scheduled job", () => {
  session.value = { ...session.value, messages: [], busy: false, turnId: undefined };
  const html = render({ startedBy: "Schedule" });
  expect(html).toContain("started this");
  expect(html).not.toContain("James");
});

it("shows kept words with why they were refused", () => {
  session.value = { ...session.value, busy: false, asides: { "job:scan": { text: "About it", refused: "Too long." } } };
  expect(render()).toContain('role="alert">Not sent. Too long.</span>');
  session.value = { ...session.value, asides: undefined };
});

it("shows why a reply to this job failed", () => {
  session.value = { ...session.value, messages: [{ kind: "said", id: "message-c1", from: "me", text: "Which?", at: 2, job: "scan" }], turnId: "c1", error: new Error("The reply was interrupted.") };
  expect(render()).toContain("The reply was interrupted.");
  session.value = { ...session.value, turnId: "other" };
  expect(render()).not.toContain("The reply was interrupted.");
});

it("doesn't put a main chat send in doubt in the hob's mouth", () => {
  session.value = { ...session.value, messages: [{ kind: "said", id: "message-c1", from: "me", text: "Which?", at: 2, job: "scan" }], turnId: "c1", error: new Error("Couldn't confirm this was sent.") };
  expect(render()).not.toContain("confirm this was sent");
});

it("offers no chat link for a hob this workshop cannot open", () => {
  session.value = { ...session.value, messages: [], turnId: undefined, error: undefined };
  const html = render({ reachable: false }, { replies: [{ id: "c1", turn: "t1", at: "2026-12-30T10:00:00Z" }] });
  expect(html).toContain("your chat with Fern");
  expect(html).not.toContain('href="/bots/fern"');
});
