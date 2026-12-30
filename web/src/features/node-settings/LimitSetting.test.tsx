import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, type SettingRow } from "../../api";
import { applyChange, idle, seen, underway, unlimited } from "./change";
import { FileSetting } from "./FileSetting";
import { LimitSetting } from "./LimitSetting";

const api = vi.hoisted(() => ({ settings: vi.fn(), setSetting: vi.fn(), clearSetting: vi.fn() }));
vi.mock("../../api", async (original) => ({ ...(await original<typeof import("../../api")>()), api }));

const tools: SettingRow = { key: "compute.limits.max_tool_calls_per_turn", tier: 1, kind: "int", set: true, value: 25, source: "file", min: 1, max: 500, default: 30, file_value: 25, zero_means: "unlimited", can_write: true };
const stored: SettingRow = { ...tools, source: "stored", value: 40, updated_by: "user:james", updated_at: "2026-12-17T10:05:00Z" };
const noop = () => {};
const reads = (revision: number, ...rows: SettingRow[]) => api.settings.mockResolvedValue({ revision, can_write: true, settings: rows });
const change = (row: SettingRow, intent: "save" | "reset", text = "", accept = vi.fn(), reload = vi.fn(async () => {})) =>
  applyChange(row, intent, text, accept, reload);

beforeEach(() => vi.resetAllMocks());

describe("a limit", () => {
  it("offers a writer a bounded number and slider, and Save only after a change", () => {
    const html = renderToStaticMarkup(<LimitSetting row={tools} save={async () => idle} onLost={noop} />);
    expect(html).toContain("Tool calls in one turn");
    expect(html).toContain('type="range"');
    expect(html).toContain('min="1"');
    expect(html).toContain('max="500"');
    expect(html).toContain("From config.toml");
    expect(html).not.toContain(">Save<");
    expect(html).not.toContain("Use file value");
  });

  it("shows who changed a stored value and offers a reset", () => {
    const html = renderToStaticMarkup(<LimitSetting row={stored} save={async () => idle} onLost={noop} />);
    expect(html).toContain("Changed by user:james on 17 Dec 2026");
    expect(html).toContain("config.toml has 25.");
    expect(html).toContain("Use file value");
  });

  it("is read only for a caller who cannot write", () => {
    const html = renderToStaticMarkup(<LimitSetting row={{ ...stored, can_write: false }} save={async () => idle} onLost={noop} />);
    expect(html).toContain("<strong>40</strong>");
    expect(html).not.toContain("<input");
    expect(html).not.toContain("<button");
  });

  it("says Unlimited, never 0, for a zero tool-call cap", () => {
    const html = renderToStaticMarkup(<LimitSetting row={{ ...tools, value: 0, file_value: 0 }} save={async () => idle} onLost={noop} />);
    expect(html).toContain("No cap now.");
    expect(html).toContain('aria-valuetext="Unlimited"');
    expect(html).toContain("config.toml has Unlimited.");
    expect(html).not.toContain('value="0"');
    expect(html).toContain('placeholder="Unlimited"');
  });
});

describe("applyChange", () => {
  it("saves with a freshly read revision, shows what was written, then reloads", async () => {
    const order: string[] = [];
    reads(9, tools);
    api.setSetting.mockImplementation(async () => { order.push("put"); return { revision: 10 }; });
    const accept = vi.fn(() => order.push("accept"));
    const out = await change(tools, "save", "40", accept, vi.fn(async () => { order.push("reload"); }));
    expect(api.setSetting).toHaveBeenCalledWith(tools.key, 40, 9, expect.any(AbortSignal));
    expect(accept).toHaveBeenCalledWith({ key: tools.key, value: 40, source: "stored" });
    expect(order).toEqual(["put", "accept", "reload"]);
    expect(out).toMatchObject({ status: "saved" });
  });

  it("sends two limits one after the other, each with the latest revision", async () => {
    const tail = { ...tools, key: "compute.context.tail_tokens", value: 4000, min: 1, max: 1_000_000 };
    let revision = 7;
    api.settings.mockImplementation(async () => ({ revision, can_write: true, settings: [{ ...tools, value: 26 }, tail] }));
    api.setSetting.mockImplementation(async (_key, _value, sent) => {
      await Promise.resolve();
      if (sent !== revision) throw new ApiError(409, "changed");
      revision++;
    });
    const both = await Promise.all([change({ ...tools, value: 26 }, "save", "40"), change(tail, "save", "5000")]);
    expect(both.map(out => out.status)).toEqual(["saved", "saved"]);
    expect(api.setSetting.mock.calls.map(call => call[2])).toEqual([7, 8]);
  });

  it("tries again when only another limit moved the revision", async () => {
    reads(7, { ...tools, value: 27 });
    api.setSetting.mockRejectedValueOnce(new ApiError(409, "changed")).mockResolvedValue({});
    expect(await change({ ...tools, value: 27 }, "save", "40")).toMatchObject({ status: "saved" });
    expect(api.setSetting).toHaveBeenCalledTimes(2);
  });

  it("writes nothing over someone else's change to the same limit", async () => {
    reads(8, { ...tools, value: 99, source: "stored" });
    const reload = vi.fn(async () => {});
    const out = await change(tools, "save", "41", vi.fn(), reload);
    expect(api.setSetting).not.toHaveBeenCalled();
    expect(reload).toHaveBeenCalledOnce();
    expect(out).toMatchObject({ status: "error", message: expect.stringContaining("Someone else changed this first") });
  });

  it("takes a lost answer as saved when the value is there", async () => {
    const row = { ...tools, value: 31 };
    let now: SettingRow = row;
    api.settings.mockImplementation(async () => ({ revision: 3, can_write: true, settings: [now] }));
    api.setSetting.mockImplementation(async (_key, value) => { now = { ...row, value, source: "stored" }; throw new TypeError("Failed to fetch"); });
    expect(await change(row, "save", "40")).toMatchObject({ status: "saved" });
  });

  it("does not blame anyone for our own write found on a second try", async () => {
    const row = { ...tools, value: 32 };
    let down = false, now: SettingRow = row;
    api.settings.mockImplementation(async () => { if (down) throw new TypeError("Failed to fetch"); return { revision: 3, can_write: true, settings: [now] }; });
    api.setSetting.mockImplementationOnce(async (_key, value) => { now = { ...row, value, source: "stored" }; down = true; throw new TypeError("Failed to fetch"); });
    expect(await change(row, "save", "40")).toMatchObject({ status: "error", message: "Could not reach this node. Try again in a moment." });
    down = false;
    expect(await change(row, "save", "45")).toMatchObject({ status: "saved" });
  });

  it("warns again once someone else's value has been seen", async () => {
    const row = { ...tools, value: 33 };
    reads(3, row);
    await change(row, "save", "50");
    const theirs: SettingRow = { ...row, value: 60, source: "stored" };
    seen([theirs]);
    reads(5, { ...theirs, value: 50 });
    expect(await change(theirs, "save", "70")).toMatchObject({ status: "error", message: expect.stringContaining("Someone else changed this first") });
  });

  it("knows when a write is on its way", async () => {
    const row = { ...tools, value: 34 };
    reads(3, row);
    const saving = change(row, "save", "40");
    expect(underway()).toBeDefined();
    await saving;
    await Promise.resolve();
    expect(underway()).toBeUndefined();
  });

  it("says the range in plain words without calling the node", async () => {
    for (const value of ["900", "0"]) {
      expect(await change(tools, "save", value)).toMatchObject({ status: "error", invalid: true, draft: value, message: "Enter a whole number from 1 to 500." });
    }
    for (const value of ["", "2.5", "abc"]) expect(await change(tools, "save", value)).toMatchObject({ status: "error", invalid: true });
    expect(api.setSetting).not.toHaveBeenCalled();
  });

  it("takes a blank as no limit only where the limit allows zero", async () => {
    const row = { ...tools, value: 28, min: 0 };
    reads(4, row);
    await change(row, "save", "");
    expect(api.setSetting).toHaveBeenCalledWith(row.key, 0, 4, expect.any(AbortSignal));
    expect(unlimited(tools)).toBe(false);
    expect(unlimited({ ...tools, value: 0 })).toBe(true);
  });

  it("keeps the server's refusal free of config keys", async () => {
    const row = { ...tools, value: 29 };
    reads(4, row);
    api.setSetting.mockRejectedValue(new ApiError(400, "settings: value out of bounds: compute.context.tail_tokens must exceed compute.context.compact_max_summary_tokens (600)"));
    expect(await change(row, "save", "40")).toEqual({ status: "error", message: "Must exceed the summary budget (600)", draft: "40", invalid: true });
  });

  it("adds a retry hint when the cluster is not ready", async () => {
    api.settings.mockRejectedValue(new ApiError(503, "settings: the cluster is not ready, retry"));
    expect(await change(tools, "save", "40")).toMatchObject({ status: "error", message: "The cluster is not ready. Try again in a moment." });
  });

  it("resets to the file value with the revision", async () => {
    reads(5, stored);
    const accept = vi.fn();
    const out = await change(stored, "reset", "", accept);
    expect(api.clearSetting).toHaveBeenCalledWith(stored.key, 5, expect.any(AbortSignal));
    expect(accept).toHaveBeenCalledWith({ key: stored.key, value: 25, source: "file" });
    expect(out).toMatchObject({ status: "saved", message: "Back to the config.toml value." });
  });

  it("treats a reset with nothing stored as already done", async () => {
    reads(5, tools);
    expect(await change(stored, "reset")).toMatchObject({ status: "error", message: "Already using the config.toml value." });
    expect(api.clearSetting).not.toHaveBeenCalled();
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
