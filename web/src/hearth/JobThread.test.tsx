import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { JobThreadRows } from "./JobThread";
import type { JobThread } from "./jobThreads";

const thread = (fields: Partial<JobThread>): JobThread => ({ id: "scan", kind: "job", number: 142, title: "Competitor pricing scan", bot: "fern", tone: "attention", state: "needs you", needs: 1, at: 0, open: true, ...fields });
const render = (threads: JobThread[], current?: string) => renderToStaticMarkup(<MemoryRouter><JobThreadRows threads={threads} current={current} labelId="threads" /></MemoryRouter>).replaceAll(" data-discover=\"true\"", "");

it("lists each job by its bare number, coloured and named by state, with its requests counted", () => {
  const html = render([thread({}), thread({ id: "notes", number: 143, title: "Workshop notebook summary", tone: "working", state: "working", needs: 0 }), thread({ id: "brief", number: 139, title: "Workshop brief", tone: "done", state: "done", needs: 0, open: false })]);
  expect(html).toContain('<div class="hb-thread-group" role="group" aria-labelledby="threads"><div class="hb-eyebrow" id="threads">Job threads</div>');
  expect(html).toContain('<a class="hb-thread-row attention" href="/threads/scan"><span class="hb-thread-number">142</span><span class="hb-thread-title"><bdi dir="auto">Competitor pricing scan</bdi></span><span class="sr-only">, needs you, 1 request</span><span class="hb-count" aria-hidden="true">1</span></a>');
  expect(html).toContain('<a class="hb-thread-row working" href="/threads/notes"><span class="hb-thread-number">143</span><span class="hb-thread-title"><bdi dir="auto">Workshop notebook summary</bdi></span><span class="sr-only">, working</span></a>');
  expect(html).toContain('<a class="hb-thread-row done" href="/threads/brief"><span class="hb-thread-number">139</span>');
  expect(html).not.toContain("HOB-");
  expect(html).toMatch(/<a class="hb-channel-link" href="\/threads">All jobs<\/a><\/div>$/);
});

it("marks the open thread as the current page with the leading bar's class", () => {
  const html = render([thread({}), thread({ id: "notes", number: 143, tone: "working", state: "working", needs: 0 })], "notes");
  expect(html).toContain('<a class="hb-thread-row working active" aria-current="page" href="/threads/notes">');
  expect(html.match(/aria-current/g)).toHaveLength(1);
});

it("keeps a hob-written title as isolated plain text, and gives work started in chat no number", () => {
  const html = render([thread({ kind: "chat", number: undefined, title: "**Read** <b>the</b> notebook" })]);
  expect(html).toContain('<a class="hb-thread-row attention" href="/threads/scan"><span class="hb-thread-title"><bdi dir="auto">**Read** &lt;b&gt;the&lt;/b&gt; notebook</bdi></span>');
});
