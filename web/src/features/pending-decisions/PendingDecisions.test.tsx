import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import type { PendingDecision } from "../../api";
import { PendingDecisions } from "./PendingDecisions";

it.each([
  ["commitment_create", "Set a reminder"],
  ["schedule_create", "Set up a schedule"],
])("names %s on the Requests page", (resource, label) => {
  const prompt = {
    id: "approval", turn_id: "turn", channel: "bot", session_id: "bracken",
    reason: "This turn read untrusted content.", action: "tool:exposed_turn", resource,
  } as PendingDecision;
  const html = renderToStaticMarkup(<MemoryRouter>
    <PendingDecisions prompts={[prompt]} names={new Map([["bracken", "Bracken"]])} />
  </MemoryRouter>);
  expect(html).toContain("Bracken needs your approval");
  expect(html).toContain(label);
  expect(html).not.toContain(resource);
  expect(html).not.toContain("tool:exposed_turn");
});

it("uses the same structured GitHub target and quote on Requests", () => {
  const prompt = { id: "write", turn_id: "turn", channel: "bot", session_id: "reviewer", reason: "legacy dump", action: "github:review", resource: "alice/repo#863 sha256:binding",
    preview: { label: "review", target: "alice/repo #863", body: "Please fix this.", fields: [{ label: "Review event", value: "REQUEST_CHANGES" }] },
  } as PendingDecision;
  const html = renderToStaticMarkup(<MemoryRouter><PendingDecisions prompts={[prompt]} names={new Map([["reviewer", "Code Reviewer"]])} /></MemoryRouter>);
  expect(html).toContain("Code Reviewer");
  expect(html).toContain("alice/repo #863");
  expect(html).toContain("<blockquote");
  expect(html).toContain("Please fix this.");
  expect(html).toContain("REQUEST_CHANGES");
  expect(html).not.toContain("sha256:");
  expect(html).not.toContain("legacy dump");
});
