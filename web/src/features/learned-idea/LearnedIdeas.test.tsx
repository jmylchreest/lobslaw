import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { LearnedReview } from "../../api";
import { Proposal } from "./LearnedIdeas";

const review: LearnedReview = {
  id: "skill:tidy", name: "tidy\u202e", author: "bot:pip", revision: "2", digest: "abc", active: true,
  description: "[a link](https://example.test)", body: "# old <img src=x>", files: { "gone.txt": "was here", "same.txt": "same" },
  pending: { description: "better", body: "new\u200b steps", rationale: "**why**", files: { "same.txt": "same", "new.txt": "added" } },
};
const draw = (over: Partial<LearnedReview> = {}) => renderToStaticMarkup(<Proposal review={{ ...review, ...over }} idea="Pip’s idea" busy={false} onDecide={() => {}} />);

it("keeps a hob's words as plain text, with hidden characters shown", () => {
  const html = draw();
  expect(html).not.toMatch(/<img|<a |<strong>why/);
  expect(html).toContain("&lt;img src=x&gt;");
  expect(html).toContain("tidy\\u{202e}");
  expect(html).toContain("new\\u{200b} steps");
  expect(html).not.toContain("\u202e");
  expect(html).toContain("Some characters here are hidden");
});

it("shows both versions in full, marking what changes", () => {
  const html = draw();
  for (const text of [">Now</h3>", ">Pip’s idea</h3>", "was here", "added", "removed by this change", "(new)", "(unchanged)", "**why**"]) expect(html).toContain(text);
});

it("shows one side for a new proposal", () => {
  const html = draw({ pending: undefined, active: false });
  expect(html.match(/<section/g)).toHaveLength(1);
  expect(html).toContain("It is not in use unless you keep it.");
});

it("offers neither choice until you have read it", () => {
  expect(draw().match(/<button[^>]*disabled=""/g)).toHaveLength(2);
});
