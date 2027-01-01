import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { SharePanel, type SharePanelProps } from "./SharePanel";

const props: SharePanelProps = {
  id: "share", version: 2, kept: true, demo: false, shares: { "user:amira": 2 }, link: "https://hob.test/shared/brief", account: "",
  onAccount: () => {}, action: () => {}, onSubmit: () => {}, busy: false, disabled: false, onStop: () => {}, onAnnounce: () => {}, onClose: () => {},
};

it("offers access, lists who has it and gives the link", () => {
  const html = renderToStaticMarkup(<SharePanel {...props} />);
  for (const words of ["Share version 2", "Their Hob account", "Give access", "Amira", "Stop sharing", "https://hob.test/shared/brief", "Copy link"]) expect(html).toContain(words);
});

it("asks for a kept version before sharing, and hides the link from nobody", () => {
  const html = renderToStaticMarkup(<SharePanel {...props} kept={false} shares={{}} />);
  expect(html).toContain("Keep this version to share it.");
  expect(html).not.toContain("<form");
  expect(html).not.toContain("/shared/brief");
});
