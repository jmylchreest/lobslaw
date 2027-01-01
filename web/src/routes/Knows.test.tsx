import type { ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, afterEach, expect, it, vi } from "vitest";
import { Knows } from "./BotRoom";

const hooks = vi.hoisted(() => ({ state: [] as unknown[], index: 0, reload: vi.fn() }));
vi.mock("react", async original => ({
  ...await original<typeof import("react")>(),
  useState: (initial: unknown) => {
    const index = hooks.index++;
    if (!(index in hooks.state)) hooks.state[index] = initial;
    return [hooks.state[index], (value: unknown) => { hooks.state[index] = value; }];
  },
}));
vi.mock("../components/ui", async original => ({
  ...await original<typeof import("../components/ui")>(),
  useLoad: () => ({ data: { records: [{ id: "fact", text: "I prefer tea", tags: ["user:private", "channel:bot", "preference"] }], total: 1 }, loading: false, reload: hooks.reload }),
}));
function tree() { hooks.index = 0; return Knows({ botId: "fern" }); }
function find(node: ReactElement | null, type: string, label?: string): ReactElement<Record<string, unknown>> | undefined {
  if (!node) return;
  const props = node.props as { children?: unknown };
  if (node.type === type && (label === undefined || props.children === label)) return node as ReactElement<Record<string, unknown>>;
  for (const child of [props.children].flat(Infinity)) {
    if (child && typeof child === "object" && "props" in child) {
      const found = find(child as ReactElement, type, label);
      if (found) return found;
    }
  }
}
function click(label: string) {
  const button = find(tree(), "button", label);
  expect(button, `missing ${label} button`).toBeDefined();
  (button!.props.onClick as () => void)();
}
beforeEach(() => { hooks.state = []; hooks.index = 0; hooks.reload.mockClear(); });
afterEach(() => vi.unstubAllGlobals());

it("shows plain facts and saves the owner's edit through the memory API", async () => {
  const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", fetch);
  const html = renderToStaticMarkup(tree());
  expect(html).toContain("I prefer tea");
  expect(html).not.toContain("user:private");
  expect(html).not.toContain("channel:bot");
  click("Edit");
  const input = find(tree(), "textarea")!;
  (input.props.onChange as (event: unknown) => void)({ target: { value: " I prefer coffee " } });
  const form = find(tree(), "form")!;
  (form.props.onSubmit as (event: unknown) => void)({ preventDefault: vi.fn() });
  await vi.waitFor(() => expect(hooks.reload).toHaveBeenCalledOnce());
  expect(fetch).toHaveBeenCalledWith("/v1/bots/fern/memory", expect.objectContaining({ method: "PATCH", body: JSON.stringify({ id: "fact", text: "I prefer coffee" }) }));
});
it("confirms deletion, allows keeping the fact, and sends one delete", async () => {
  const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", fetch);
  click("Delete");
  expect(fetch).not.toHaveBeenCalled();
  click("Keep");
  expect(find(tree(), "button", "Delete fact")).toBeUndefined();
  click("Delete");
  click("Delete fact");
  await vi.waitFor(() => expect(hooks.reload).toHaveBeenCalledOnce());
  expect(fetch).toHaveBeenCalledExactlyOnceWith("/v1/bots/fern/memory?id=fact", expect.objectContaining({ method: "DELETE" }));
});
it("keeps a failed edit visible and hides lower-level errors", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response('{"error":"secret /private/path"}', { status: 503 })));
  click("Edit");
  (find(tree(), "form")!.props.onSubmit as (event: unknown) => void)({ preventDefault: vi.fn() });
  await vi.waitFor(() => expect(hooks.reload).toHaveBeenCalledOnce());
  const html = renderToStaticMarkup(tree());
  expect(html).toContain("The change could not be completed");
  expect(html).not.toContain("/private/path");
  expect(find(tree(), "textarea")).toBeDefined();
});
