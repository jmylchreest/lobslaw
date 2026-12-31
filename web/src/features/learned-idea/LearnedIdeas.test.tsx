import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { LearnedReview } from "../../api";
import type { Answer } from "../../lib/learnedAnswers";
import { Proposal } from "./LearnedIdeas";

const review: LearnedReview = {
  id: "skill:tidy", name: "tidy\u202e", author: "bot:pip", revision: "2", digest: "abc", active: true,
  description: "[a link](https://example.test)", body: "# old <img src=x>", files: { "gone.txt": "was here", "same.txt": "same" },
  pending: { description: "better", body: "new\u200b steps", rationale: "**why**", files: { "same.txt": "same", "new.txt": "added" } },
};
review.origin = "review";
const draw = (over: Partial<LearnedReview> = {}, answer?: Answer) => renderToStaticMarkup(<Proposal review={{ ...review, ...over }} hob="Pip" answer={answer} onDecide={() => {}} />);

it("keeps a hob's words as plain text, with hidden characters shown", () => {
  const html = draw();
  // The only link is the console's own, to the first change.
  expect(html).not.toMatch(/<img|<a (?!class="hb-learned-jump")|<strong>why/);
  expect(html).toContain("&lt;img src=x&gt;");
  expect(html).toContain("tidy\\u{202e}");
  expect(html).toContain("new\\u{200b} steps");
  expect(html).not.toContain("\u202e");
  expect(html).toContain("Some characters here are hidden");
});

it("shows both versions in full, marking what changes", () => {
  const html = draw();
  for (const text of [">Now</h3>", ">The change</h3>", "was here", "added", "removed by this change", "(new)", "(unchanged)", "**why**"]) expect(html).toContain(text);
});

it("shows one side for a new proposal", () => {
  const html = draw({ pending: undefined, active: false });
  expect(html.match(/<section/g)).toHaveLength(1);
  expect(html).toContain("It is not in use unless you keep it.");
});

it("names the source in the console's words, and what it does not know", () => {
  expect(draw({ origin: "job", pending: undefined })).toContain("You saved this from a job.");
  const unknown = draw({ origin: undefined, pending: undefined });
  expect(unknown).toContain("Hob doesn’t know where this came from.");
  expect(draw()).toContain("This changes something already learned.");
  expect(draw()).not.toMatch(/suggested this|You saved/);
});

it("puts the server's warnings first, and never calls the rest clean", () => {
  const quiet = draw();
  expect(quiet).not.toContain("Before you choose");
  expect(quiet).toContain("<dt>Outside content</dt><dd>Not known</dd>");
  expect(draw({ outsideContent: true })).toContain("This drew on outside content");
  expect(draw({ outsideContent: true, warnings: ["Names another host."] })).toContain("Names another host.");
});

it("says when the current version is not in use", () => {
  expect(draw({ active: false })).toContain("Current version, not in use");
});

it("counts changed lines, and survives a file named like a built-in", () => {
  const body = Array.from({ length: 300 }, (_, i) => `step ${i}`).join("\n");
  expect(draw({ body, pending: { body: body.replace("step 150", "other") } })).toContain("1 of 300 lines changed");
  expect(draw({ files: { constructor: "x" }, pending: { body: "b", files: {} } })).toContain("removed by this change");
});

it("offers neither choice until you have read it", () => {
  expect(draw().match(/<button[^>]*disabled=""/g)).toHaveLength(2);
});

it("counts the warnings beside the buttons, with a link to them", () => {
  const end = (over: Partial<LearnedReview>) => draw(over).split("hb-learned-choose")[1];
  expect(end({ warnings: ["One.", "Two."], outsideContent: true })).toContain("Read the 3 warnings before you choose");
  expect(end({ outsideContent: true })).toContain("Read the warning before you choose");
  expect(end({})).not.toContain("before you choose");
});

it("offers only the same answer again while one is unconfirmed", () => {
  const answer: Answer = { review, approve: true, phase: "lost", tries: 1, at: 1 };
  const html = draw({}, answer);
  expect(html).toContain("Send “Good idea, keep it” again");
  expect(html).not.toContain("No thanks");
  expect(draw({}, { ...answer, phase: "sending" })).toContain("Sending “Good idea, keep it”…");
  const checked = draw({}, { ...answer, checked: true });
  expect(checked).toContain("No thanks");
  expect(checked).toContain("It is still waiting. If your first answer arrives late, whichever is taken first counts.");
});
