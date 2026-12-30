import { expect, it } from "vitest";
import { inboxAddress, isOldChatLink } from "./oldAddresses";

it("sends every old Inbox list address somewhere", () => {
  expect(["", "?filter=all", "?filter=unread", "?filter=needs", "?filter=archived", "?filter=nonsense"].map(inboxAddress))
    .toEqual(["/artifacts?show=unread", "/artifacts?show=unread", "/artifacts?show=unread", "/", "/artifacts?show=archived", "/artifacts?show=unread"]);
});

it("keeps other query values", () => {
  expect(inboxAddress("?filter=needs&from=push")).toBe("/?from=push");
  expect(inboxAddress("?from=push&filter=archived")).toBe("/artifacts?from=push&show=archived");
});

it("knows an old link into the main chat", () => {
  expect(["?report=a&version=1", "?work=w", "?brief=1"].every(isOldChatLink)).toBe(true);
  expect(isOldChatLink("?from=push")).toBe(false);
});
