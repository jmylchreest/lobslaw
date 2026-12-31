import { expect, it } from "vitest";
import { isChatShortcut } from "./shortcut";

it("is ⌘J or Ctrl+J only", () => {
  const key = (fields: Partial<KeyboardEvent>) => ({ key: "j", metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...fields });
  expect([key({ metaKey: true }), key({ ctrlKey: true }), key({ ctrlKey: true, key: "J" })].map(isChatShortcut)).toEqual([true, true, true]);
  expect([key({}), key({ metaKey: true, shiftKey: true }), key({ ctrlKey: true, altKey: true }), key({ metaKey: true, key: "k" })].map(isChatShortcut)).toEqual([false, false, false, false]);
});
