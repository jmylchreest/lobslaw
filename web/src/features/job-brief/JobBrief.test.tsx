import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { JobBrief, type JobBriefProps } from ".";

const render = (props: Partial<JobBriefProps>) => renderToStaticMarkup(<MemoryRouter>
  <JobBrief title="You asked" facts={[{ words: "HOB-2" }, { words: "From a schedule", to: "/schedules" }]} links={[{ to: "/bots/fern", label: "Chat with Fern" }]} message="Message Fern about this job" onMessage={() => {}} {...props} />
</MemoryRouter>);

it("shows the request, where it came from and only the actions that apply", () => {
  const html = render({ request: "Check **prices**" });
  expect(html).toContain("<strong>prices</strong>");
  expect(html).toMatch(/href="\/schedules"[^>]*>From a schedule<\/a>/);
  expect(html).not.toContain("Stop this job");
  expect(html).not.toContain("Start again");
});

it("points to the main chat when the request is not to hand, and reports an error", () => {
  const html = render({ error: "No answer.", onRetry: () => {} });
  expect(html).toContain("The request is in the main chat.");
  expect(html).toContain('role="alert">No answer.</p>');
  expect(html).toContain(">Start again</button>");
});

it("keeps the request's own headings under the card's", () => {
  const html = render({ request: "# Title\n\n## Part" });
  expect(html).not.toContain("<h1");
  expect(html).toContain("<h3>Title</h3>");
  expect(html).toContain("<h4>Part</h4>");
});

it("points to the job this one was started again as", () => {
  expect(render({ again: { to: "/jobs/next", words: "Open HOB-9" } })).toMatch(/href="\/jobs\/next"/);
});
