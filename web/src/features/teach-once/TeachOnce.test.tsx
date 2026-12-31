import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { hearthApi, type Job } from "../../lib/model";
import { instructionBytes, reusableJobSteps, TeachOnce } from "./TeachOnce";

const state = vi.hoisted(() => ({
  action: undefined as (() => Promise<string>) | undefined,
  navigate: vi.fn(),
  notify: vi.fn(),
  here: true,
}));
vi.mock("react", async importOriginal => ({
  ...await importOriginal<typeof import("react")>(),
  useActionState: (action: typeof state.action) => {
    state.action = action;
    return ["", () => {}, false];
  },
}));
vi.mock("react-router-dom", async importOriginal => ({
  ...await importOriginal<typeof import("react-router-dom")>(),
  useNavigate: () => state.navigate,
}));
vi.mock("../../lib/openPage", () => ({ useOpenPage: () => () => state.here }));
vi.mock("../../components/Motion", async importOriginal => ({
  ...await importOriginal<typeof import("../../components/Motion")>(),
  useFeedback: () => state.notify,
}));

beforeEach(() => {
  vi.restoreAllMocks();
  state.navigate.mockReset();
  state.notify.mockReset();
  state.here = true;
});

const job = { id: "job/with?parts", title: "Weekly Report", outcome: "Review this week [sample approval]" } as Job;

function render() {
  const html = renderToStaticMarkup(<MemoryRouter><TeachOnce job={job} skillAvailable /></MemoryRouter>);
  return { html, action: state.action! };
}

describe("skill-draft action", () => {
  it("preserves the payload, encodes the job id and opens the learned review", async () => {
    const post = vi.spyOn(hearthApi, "post").mockResolvedValue({ reviewPath: "/learned" });
    const { action } = render();
    expect(await action()).toBe("");
    expect(post).toHaveBeenCalledExactlyOnceWith("teach-skill/job%2Fwith%3Fparts", {
      name: "weekly-report", steps: reusableJobSteps(job),
    });
    expect(state.navigate).toHaveBeenCalledExactlyOnceWith("/learned");
  });

  it("keeps save failures available for retry", async () => {
    vi.spyOn(hearthApi, "post").mockRejectedValueOnce(new Error("Node did not answer"))
      .mockResolvedValueOnce({ reviewPath: "/learned" });
    const { action } = render();
    expect(await action()).toBe("Node did not answer");
    expect(state.navigate).not.toHaveBeenCalled();
    expect(await action()).toBe("");
    expect(state.navigate).toHaveBeenCalledOnce();
  });

  it("only says so when the page has been left", async () => {
    vi.spyOn(hearthApi, "post").mockResolvedValue({ reviewPath: "/learned" });
    const { action } = render();
    state.here = false;
    expect(await action()).toBe("");
    expect(state.navigate).not.toHaveBeenCalled();
    expect(state.notify).toHaveBeenCalledExactlyOnceWith("Draft saved. Open Learned proposals to review it.");
  });

  it("preserves the existing restriction on server-provided navigation", async () => {
    vi.spyOn(hearthApi, "post").mockResolvedValue({ reviewPath: "https://untrusted.example" });
    expect(await render().action()).toBe("Draft saved. Open Learned proposals to review it.");
    expect(state.navigate).not.toHaveBeenCalled();
  });

  it("encodes ids in routine links and counts trimmed UTF-8 bytes", () => {
    expect(render().html).toContain('href="/schedules/new?from=job%2Fwith%3Fparts"');
    expect(instructionBytes("  é🦉  ")).toBe(6);
    expect(reusableJobSteps(job)).not.toContain("[sample approval]");
  });
});
