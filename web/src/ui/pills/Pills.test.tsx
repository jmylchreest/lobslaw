import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Pills } from "./Pills";

it("presses the chosen pill and shows only a count above zero", () => {
  const html = renderToStaticMarkup(<Pills label="Show" value="unread" onChange={() => {}}
    options={[{ value: "all", label: "All", count: 0 }, { value: "unread", label: "Unread", count: 3 }]} />);
  expect(html).toContain('role="group" aria-label="Show"');
  expect(html).toContain('aria-pressed="false">All</button>');
  expect(html).toContain('aria-pressed="true">Unread 3</button>');
});
