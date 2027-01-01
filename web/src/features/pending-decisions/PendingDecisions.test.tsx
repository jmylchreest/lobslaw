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
