import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { expect, it, vi } from "vitest";
import { Watch } from "./Watch";

vi.mock("../../frame/DeskProvider", () => ({
  useDesk: () => ({
    state: { demo: false, hosts: ["status.example"] },
    bots: [{ id: "bracken", display_name: "Bracken", enabled: true }, { id: "fern", display_name: "Fern", enabled: true }],
    mutate: vi.fn(), setMessage: vi.fn(),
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
