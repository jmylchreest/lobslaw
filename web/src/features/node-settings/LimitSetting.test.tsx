import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type SettingRow } from "../../api";
import { applyChange } from "./change";
import { FileSetting } from "./FileSetting";
import { LimitSetting } from "./LimitSetting";

const api = vi.hoisted(() => ({ setSetting: vi.fn(), clearSetting: vi.fn() }));
vi.mock("../../api", async (original) => ({ ...(await original<typeof import("../../api")>()), api }));

const tools: SettingRow = { key: "compute.limits.max_tool_calls_per_turn", tier: 1, kind: "int", set: true, value: 25, source: "file", min: 1, max: 500, default: 30, file_value: 25, zero_means: "unlimited", can_write: true };
const stored: SettingRow = { ...tools, source: "stored", value: 40, updated_by: "user:james", updated_at: "2026-12-17T10:05:00Z" };
const noop = async () => {};
const form = (entries: Record<string, string>) => Object.entries(entries).reduce((f, [k, v]) => (f.set(k, v), f), new FormData());

beforeEach(() => vi.resetAllMocks());

describe("a limit", () => {
  it("offers a writer a bounded number and slider, and Save only after a change", () => {
    const html = renderToStaticMarkup(<LimitSetting row={tools} revision={4} onChanged={noop} />);
    expect(html).toContain("Tool calls in one turn");
    expect(html).toContain('type="range"');
    expect(html).toContain('min="1"');
    expect(html).toContain('max="500"');
    expect(html).toContain("From config.toml");
    expect(html).not.toContain(">Save<");
    expect(html).not.toContain("Use file value");
  });

  it("shows who changed a stored value and offers a reset", () => {
    const html = renderToStaticMarkup(<LimitSetting row={stored} revision={4} onChanged={noop} />);
    expect(html).toContain("Changed by user:james on 17 Dec 2026");
    expect(html).toContain("config.toml has 25.");
    expect(html).toContain("Use file value");
  });

  it("is read only for a caller who cannot write", () => {
    const html = renderToStaticMarkup(<LimitSetting row={{ ...stored, can_write: false }} revision={4} onChanged={noop} />);
    expect(html).toContain("<strong>40</strong>");
    expect(html).not.toContain("<input");
    expect(html).not.toContain("<button");
  });

  it("says Unlimited, never 0, for a zero tool-call cap", () => {
    const html = renderToStaticMarkup(<LimitSetting row={{ ...tools, value: 0, file_value: 0 }} revision={4} onChanged={noop} />);
    expect(html).toContain("No cap now.");
    expect(html).toContain('aria-valuetext="Unlimited"');
    expect(html).toContain("config.toml has Unlimited.");
    expect(html).not.toContain('value="0"');
    expect(html).toContain('placeholder="Unlimited"');
  });
});

describe("applyChange", () => {
  it("saves with the revision from the last read, then reloads", async () => {
    const order: string[] = [];
    api.setSetting.mockImplementation(async () => { order.push("put"); return { revision: 5 }; });
    const setNow = vi.fn((v) => order.push(`now:${v}`));
    const reload = vi.fn(async () => { order.push("reload"); });
    const out = await applyChange(tools, 4, form({ intent: "save", value: "40" }), setNow, reload);
    expect(api.setSetting).toHaveBeenCalledWith(tools.key, 40, 4);
    expect(order).toEqual(["now:40", "put", "reload"]);
    expect(out).toMatchObject({ status: "saved" });
  });

  it("reloads and explains a conflict", async () => {
    api.setSetting.mockRejectedValue(new ApiError(409, "revision changed"));
    const reload = vi.fn(async () => {});
    const out = await applyChange(tools, 4, form({ intent: "save", value: "40" }), vi.fn(), reload);
    expect(reload).toHaveBeenCalledOnce();
    expect(out).toMatchObject({ status: "error", message: expect.stringContaining("Someone else changed this first") });
  });

  it("shows a bounds message from the server and keeps what was typed", async () => {
    api.setSetting.mockRejectedValue(new ApiError(400, "settings: value out of bounds: compute.limits.max_tool_calls_per_turn must be between 1 and 500 (got 900)"));
    const reload = vi.fn(async () => {});
    const out = await applyChange(tools, 4, form({ intent: "save", value: "900" }), vi.fn(), reload);
    expect(reload).not.toHaveBeenCalled();
    expect(out).toEqual({ status: "error", message: "Compute.limits.max_tool_calls_per_turn must be between 1 and 500 (got 900)", draft: "900" });
  });

  it("adds a retry hint when the cluster is not ready", async () => {
    api.setSetting.mockRejectedValue(new ApiError(503, "settings: the cluster is not ready, retry"));
    const out = await applyChange(tools, 4, form({ intent: "save", value: "40" }), vi.fn(), vi.fn());
    expect(out).toMatchObject({ status: "error", message: "The cluster is not ready. Try again in a moment." });
  });

  it("resets to the file value with the revision", async () => {
    api.clearSetting.mockResolvedValue({ revision: 6 });
    const setNow = vi.fn();
    const reload = vi.fn(async () => {});
    const out = await applyChange(stored, 5, form({ intent: "reset" }), setNow, reload);
    expect(api.clearSetting).toHaveBeenCalledWith(stored.key, 5);
    expect(setNow).toHaveBeenCalledWith(25);
    expect(reload).toHaveBeenCalledOnce();
    expect(out).toMatchObject({ status: "saved", message: "Back to the config.toml value." });
  });

  it("treats a reset with nothing stored as already done", async () => {
    api.clearSetting.mockRejectedValue(new ApiError(404, "no stored override"));
    const reload = vi.fn(async () => {});
    const out = await applyChange(stored, 5, form({ intent: "reset" }), vi.fn(), reload);
    expect(reload).toHaveBeenCalledOnce();
    expect(out).toMatchObject({ status: "error", message: "Already using the config.toml value." });
  });

  it("refuses a blank or fractional value without calling the node", async () => {
    for (const value of ["", "2.5", "abc"]) {
      const out = await applyChange(tools, 4, form({ intent: "save", value }), vi.fn(), vi.fn());
      expect(out).toMatchObject({ status: "error", message: "Enter a whole number." });
    }
    expect(api.setSetting).not.toHaveBeenCalled();
  });
});

describe("a file setting", () => {
  const row: SettingRow = { key: "gateway.http.port", tier: 3, kind: "int", set: true, source: "file", value: 8080, toml: "[gateway.http]\nport = 8080" };

  it("gives a writer the TOML line and a copy button", () => {
    const html = renderToStaticMarkup(<ul><FileSetting row={row} writer /></ul>);
    expect(html).toContain("[gateway.http]\nport = 8080");
    expect(html).toContain("Copy TOML for gateway.http.port");
  });

  it("gives a reader only whether it is set", () => {
    const html = renderToStaticMarkup(<ul><FileSetting row={{ ...row, value: undefined, toml: undefined }} writer={false} /></ul>);
    expect(html).toContain("Set");
    expect(html).not.toContain("8080");
    expect(html).not.toContain("Copy");
  });

  it("shows a secret as hidden", () => {
    const html = renderToStaticMarkup(<ul><FileSetting row={{ ...row, key: "gateway.telegram.token", secret: true, value: undefined, toml: undefined }} writer /></ul>);
    expect(html).toContain("Hidden");
  });
});
