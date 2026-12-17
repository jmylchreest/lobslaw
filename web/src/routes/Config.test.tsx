import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { SnapshotCard } from "./Config";

const base = { target: "storage:local", interval: "1h0m0s", keep_last: 24, recipients: 1, active: true };

describe("snapshot export card", () => {
  it("warns that no export runs when there are no recipients", () => {
    const html = renderToStaticMarkup(<SnapshotCard snapshot={{ ...base, recipients: 0, active: false }} />);
    expect(html).toContain("No export runs");
    expect(html).toContain("none since start");
  });

  it("shows a successful and a failed last run", () => {
    const ok = renderToStaticMarkup(<SnapshotCard snapshot={{ ...base, last: { at: "2026-12-17T10:00:00Z", ok: true, generation_id: "gen-1", generations_kept: 3 } }} />);
    expect(ok).not.toContain("No export runs");
    expect(ok).toContain("gen-1");
    const failed = renderToStaticMarkup(<SnapshotCard snapshot={{ ...base, last: { at: "2026-12-17T10:00:00Z", ok: false, error: "write generation: disk full" } }} />);
    expect(failed).toContain("disk full");
  });
});
