import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { Watch } from "./Watch";
import { blankWatch, sectionFilled, watchRequest, type WatchMemory } from "../../hearth/watchFields";

const watchForm = { memory: { draft: blankWatch } as WatchMemory, sending: false, setSending: vi.fn(), round: 0, clear: vi.fn() };

vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: { demo: false, hosts: ["status.example"] },
    bots: [{ id: "bracken", display_name: "Bracken", enabled: true }, { id: "fern", display_name: "Fern", enabled: true }],
    mutate: vi.fn(), setMessage: vi.fn(), watchForm,
  }),
}));

const render = (address: string) => renderToStaticMarkup(<MemoryRouter initialEntries={[address]}><Watch /></MemoryRouter>);

it("fills the hob from the address and never a saved credential", () => {
  const html = render("/schedules/monitor?bot=fern");
  expect(html).toContain('<option value="fern" selected="">Fern</option>');
  expect(html).toContain("Allowed API hosts: status.example");
  expect(html).toMatch(/<input[^>]*type="password"[^>]*autoComplete="off"[^>]*value=""/i);
  expect(render("/schedules/monitor?bot=gone")).toContain('<option value="bracken" selected="">');
});

it("opens the closed section only when it holds something", () => {
  expect(sectionFilled(blankWatch)).toBe(false);
  expect(sectionFilled({ ...blankWatch, url: "x", name: "y" })).toBe(false);
  for (const change of [{ fix: true }, { key: "k" }, { protocol: "form" }, { investigation: "look" }]) expect(sectionFilled({ ...blankWatch, ...change })).toBe(true);
});

it("sends the minutes as a number, however they were typed", () => {
  expect(watchRequest({ ...blankWatch, interval: "30" }).interval).toBe(30);
});

it("brings back the draft and says the key has to be typed again", () => {
  watchForm.memory = { draft: { ...blankWatch, name: "Status page", protocol: "form" }, secret: true };
  const html = render("/schedules/monitor");
  expect(html).toContain('value="Status page"');
  expect(html).toContain("The key isn&#x27;t kept when you leave this page.");
  watchForm.memory = { draft: blankWatch };
  expect(render("/schedules/monitor")).not.toContain("kept when you leave");
});
