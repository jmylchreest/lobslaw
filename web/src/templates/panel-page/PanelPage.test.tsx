import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { PanelPage } from "./PanelPage";

it("adds the empty message below the content, and the foot note", () => {
  const html = renderToStaticMarkup(<PanelPage title="Files" empty="Nothing yet." note="Foot">controls</PanelPage>);
  expect(html).toMatch(/controls.*role="status".*Nothing yet\..*Foot/);
});

it("says nothing when there is something to show", () => {
  const html = renderToStaticMarkup(<PanelPage title="Files" empty={false}>controls</PanelPage>);
  expect(html).toContain('role="status"></div>');
});
