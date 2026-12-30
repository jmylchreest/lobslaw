import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { PageLayout } from "./PageLayout";

it("draws one heading, then the intro, actions and content", () => {
  const html = renderToStaticMarkup(<PageLayout title="Files" intro="All of it" actions={<b>act</b>}>body</PageLayout>);
  expect(html.match(/<h1/g)).toHaveLength(1);
  expect(html).toMatch(/Files<\/h1>.*All of it.*<b>act<\/b>.*body/);
});
